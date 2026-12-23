package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/grid"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

func target(rpcURL, mint string) config.SolanaTarget {
	return (&config.Config{
		SolanaRPCURL:        rpcURL,
		SolanaHotWalletPath: "/k.json",
		GRIDTokenMint:       mint,
	}).SolanaTarget()
}

func TestCheckReader(t *testing.T) {
	const validator = "http://solana-validator.iogrid.svc.cluster.local:8899"
	own := target(validator, "MintA")
	dbDown := errors.New("connection refused")

	cases := []struct {
		name    string
		reader  config.SolanaTarget
		err     error
		wantErr string // empty = the worker may start
	}{
		{name: "same endpoint and mint", reader: target(validator, "MintA")},
		// The split reported in #820: worker on the in-cluster validator,
		// balance API on public devnet.
		{name: "other endpoint", reader: target("https://api.devnet.solana.com", "MintA"), wantErr: "api.devnet.solana.com"},
		{name: "other mint", reader: target(validator, "MintB"), wantErr: "MintB"},
		{name: "billing-svc in stub mode", reader: config.SolanaTarget{}, wantErr: "stub mode"},
		{name: "nothing recorded", err: store.ErrNotFound, wantErr: "start billing-svc"},
		{name: "lookup failed", err: dbDown, wantErr: dbDown.Error()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkReader(context.Background(), own,
				func(context.Context) (config.SolanaTarget, error) { return c.reader, c.err })
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("want start, got %v", err)
			case c.wantErr != "" && err == nil:
				t.Fatal("want the worker to refuse, it would have started")
			case c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr):
				t.Fatalf("error %q does not mention %q", err, c.wantErr)
			}
		})
	}
}

// The process exits when runUntilStopped returns, so it must wait for a payout
// in flight, whether the loop or /admin/settle-now started it.
func TestRunUntilStopped_WaitsForPayoutInFlight(t *testing.T) {
	idle := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	for _, from := range []string{"loop", "settle-now"} {
		t.Run(from, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := ln.Addr().String()
			_ = ln.Close()

			started := make(chan struct{})
			var finished atomic.Bool
			payout := func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				time.Sleep(200 * time.Millisecond) // still waiting for the confirmation
				finished.Store(true)
				return ctx.Err()
			}
			loop, handler := payout, idle
			if from == "settle-now" {
				loop, handler = idle, payout
			}
			srv := &http.Server{Addr: addr, Handler: http.HandlerFunc(
				func(_ http.ResponseWriter, r *http.Request) { _ = handler(r.Context()) })}

			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			done := make(chan struct{})
			go func() {
				defer close(done)
				runUntilStopped(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), loop, srv)
			}()
			if from == "settle-now" {
				go func() {
					for i := 0; i < 100; i++ { // until the server listens
						if resp, err := http.Post("http://"+addr, "", nil); err == nil {
							_ = resp.Body.Close()
							return
						}
						time.Sleep(20 * time.Millisecond)
					}
				}()
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("the payout did not start")
			}
			stop()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("did not stop")
			}
			if !finished.Load() {
				t.Fatal("returned while the payout was still in flight")
			}
		})
	}
}

// Kubernetes kills the pod when the grace period ends, whatever is in flight.
func TestGracePeriodCoversDrain(t *testing.T) {
	const manifest = "../../../../../infra/k8s/base/billing-svc/settlement-worker-deployment.yaml"
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ +terminationGracePeriodSeconds: (\d+)$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("terminationGracePeriodSeconds is not set; the default is 30 s")
	}
	secs, _ := strconv.Atoi(string(m[1]))
	if got := time.Duration(secs) * time.Second; got <= grid.DrainTimeout {
		t.Fatalf("grace period %s must be longer than grid.DrainTimeout %s", got, grid.DrainTimeout)
	}
}
