package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/phones"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Phones in the browser that stay (ADR 0008). They are there where demos are, and one that is open is a demo.
// Their settings:
//
//	BUILD_GATEWAY_SECRETS_KEY        see main.go; the keys of their viewers are made from it. Without it there are none.
//	BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES
//	                                 the workspaces that may have an iPhone, with commas; default the one of
//	                                 BUILD_GATEWAY_STATIC_WORKSPACE, which is our own (#865). Android is open to all.
//	BUILD_GATEWAY_DEMO_DEVICE_URL    see demos.go: a browser sends an app to the same host.
//	BUILD_GATEWAY_DEMO_PAGE_URL      see demos.go: its website is the only one whose pages may do that.
func buildPhones(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, svc *builds.Service, demo *demos.Service, callers *workload.Receiver) func(chi.Router) {
	h := phones.HTTP{Token: strings.TrimSpace(os.Getenv(svcauth.EnvVar)), Callers: callers}
	// The host that the machines of demos connect to is this service for everybody outside: wss is https there.
	h.Base = "http" + strings.TrimRight(strings.TrimPrefix(os.Getenv("BUILD_GATEWAY_DEMO_DEVICE_URL"), "ws"), "/")
	if u, err := url.Parse(os.Getenv("BUILD_GATEWAY_DEMO_PAGE_URL")); err == nil && u.Host != "" {
		h.Origins = []string{u.Scheme + "://" + u.Host}
	}
	secret := os.Getenv("BUILD_GATEWAY_SECRETS_KEY")
	if pool == nil || demo == nil || secret == "" {
		return h.Mount // which says that there are none
	}
	iphones, err := workspaces(os.Getenv("BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES"), os.Getenv("BUILD_GATEWAY_STATIC_WORKSPACE"))
	if err != nil {
		refuse(logger, "BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES: "+err.Error())
	}
	s, err := phones.New(phones.Options{Pool: pool, Demos: demo, Builds: svc, Secret: secret, IPhones: iphones, Logger: logger})
	if err != nil {
		refuse(logger, err.Error())
	}
	if err := s.EnsureSchema(ctx); err != nil {
		refuse(logger, err.Error())
	}
	go s.Run(ctx)
	logger.InfoContext(ctx, "phones in the browser that stay", "iphone_workspaces", len(iphones))
	h.Service = s
	return h.Mount
}

// workspaces reads a list of ids; without one it is our own. gateway-bff names a workspace in small letters.
func workspaces(list, ours string) ([]string, error) {
	if strings.TrimSpace(list) == "" {
		return []string{strings.ToLower(ours)}, nil
	}
	var all []string
	for w := range strings.SplitSeq(list, ",") {
		if w = strings.TrimSpace(w); w == "" {
			continue
		}
		id, err := uuid.Parse(w)
		if err != nil {
			return nil, fmt.Errorf("%q is not the id of a workspace", w)
		}
		all = append(all, id.String())
	}
	return all, nil
}
