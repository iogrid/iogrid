// demo-gateway passes the picture of an iPhone app from the machine that runs it to the
// browser of a visitor, and his touches back (ADR 0006, docs/contracts/demo-v1). It stores
// nothing and has no database: build-gateway decides who may connect and when a demo ends.
//
//	LISTEN_ADDR             the sockets for the outside, /healthz, /readyz, /metrics (:8080)
//	DEMO_GATEWAY_PODS_ADDR  for the other pods of this service (:8081)
//	POD_IP                  the address of this pod, where the others reach it
//	BUILD_GATEWAY_URL       http://build-gateway:8080
//	DEMO_GATEWAY_TOKEN      shared with build-gateway, and between the pods
//	DEMO_GATEWAY_ORIGINS    https://iogrid.org, and others after a comma: the pages that may connect
//	DEMO_GATEWAY_SOCKETS    that have shown a key, at a time (400)
//	DEMO_GATEWAY_STRANGERS  visitors who have not shown a key yet (100)
//	DEMO_GATEWAY_STOP_MINUTES  how long a stop may take (5). It gives the demos away at once, and
//	                        waits only for those that nobody else can have yet, because
//	                        build-gateway does not answer, or whose device cannot come back; the
//	                        pod's terminationGracePeriodSeconds has to be a minute more than
//	                        this and the preStop hook
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/relay"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

const serviceName = "demo-gateway"

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	if err := run(context.Background(), logger); err != nil {
		logger.Error("demo-gateway stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	stopTraces, err := otel.Setup(ctx, serviceName, "0.0.1")
	if err != nil {
		return err
	}
	defer func() { _ = stopTraces(context.WithoutCancel(ctx)) }()

	hub, stopFor, err := build(logger)
	if err != nil {
		return err
	}
	pods := &http.Server{Addr: cmp.Or(os.Getenv("DEMO_GATEWAY_PODS_ADDR"), ":8081"), Handler: hub.Internal(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	listener, err := net.Listen("tcp", pods.Addr)
	if err != nil {
		return err
	}
	go func() {
		if err := pods.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			logger.Error("the listener for the other pods ended", slog.String("error", err.Error()))
			os.Exit(1)
		}
	}()

	// It returns after the signal to stop, when no new socket can come from outside. Those
	// that are there are not its business any more.
	err = sharedserver.Run(ctx, sharedserver.Options{ServiceName: serviceName, Logger: logger, LongLivedStreams: true, BodyWithin: 5 * time.Second, Mount: func(r chi.Router) { hub.Public(r) }})
	limit, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopFor)
	defer cancel()
	hub.Stop(limit)
	_ = pods.Close()
	return err
}

func build(logger *slog.Logger) (*relay.Hub, time.Duration, error) {
	token := strings.TrimSpace(os.Getenv("DEMO_GATEWAY_TOKEN"))
	if token == "" {
		return nil, 0, errors.New("DEMO_GATEWAY_TOKEN is not set")
	}
	gateway, err := control.New(cmp.Or(os.Getenv("BUILD_GATEWAY_URL"), "http://build-gateway:8080"), token)
	if err != nil {
		return nil, 0, err
	}
	ip := net.ParseIP(os.Getenv("POD_IP"))
	if ip == nil {
		return nil, 0, errors.New("POD_IP is not the address of this pod")
	}
	_, port, err := net.SplitHostPort(cmp.Or(os.Getenv("DEMO_GATEWAY_PODS_ADDR"), ":8081"))
	if err != nil {
		return nil, 0, fmt.Errorf("DEMO_GATEWAY_PODS_ADDR: %w", err)
	}
	var origins []string
	for o := range strings.SplitSeq(cmp.Or(os.Getenv("DEMO_GATEWAY_ORIGINS"), "https://iogrid.org"), ",") {
		o = strings.TrimSpace(o)
		if u, err := url.Parse(o); err != nil || u.Host == "" || u.Scheme+"://"+u.Host != o {
			return nil, 0, fmt.Errorf("DEMO_GATEWAY_ORIGINS: %q is not of the form https://host", o)
		}
		origins = append(origins, o)
	}
	var sockets, strangers, minutes int
	if err := errors.Join(
		number("DEMO_GATEWAY_SOCKETS", 400, &sockets), number("DEMO_GATEWAY_STRANGERS", 100, &strangers),
		number("DEMO_GATEWAY_STOP_MINUTES", 5, &minutes),
	); err != nil {
		return nil, 0, err
	}
	hub, err := relay.New(relay.Options{
		Control: gateway, Self: net.JoinHostPort(ip.String(), port), Token: token, Origins: origins, Logger: logger,
		Sockets: sockets, Strangers: strangers, Registerer: prometheus.DefaultRegisterer,
	})
	return hub, time.Duration(minutes) * time.Minute, err
}

func number(name string, standard int, into *int) error {
	*into = standard
	s := os.Getenv(name)
	if s == "" {
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return fmt.Errorf("%s=%q is not a number above 0", name, s)
	}
	*into = n
	return nil
}
