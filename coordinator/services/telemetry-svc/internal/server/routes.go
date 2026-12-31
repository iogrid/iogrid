// Package server holds the HTTP route definitions for the telemetry-svc microservice.
//
// telemetry-svc itself is the control surface — the otelcol gateway runs
// in a separate container in the same Pod (see infra/k8s/base/telemetry-svc).
// This service:
//
//   - Renders the otelcol gateway config from env + template
//   - Loads + validates the SLO catalogue from ./slo
//   - Serves /status (public status page feed) + /v1/slos (admin listing)
//   - Exposes /admin/reload to regenerate the collector config on the
//     fly (e.g. after a ConfigMap update lands but the otelcol watcher
//     hasn't fired). /admin takes the service token only.
//   - Forgets the addresses of a person who deletes the account:
//     POST /internal/v1/people/forget, for gateway-bff, with the service token
package server

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/collector"
	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/incidents"
	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/slo"
	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/status"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Deps carries the long-lived objects the handlers need. main() builds
// one of these at boot and passes it to MountFunc.
type Deps struct {
	Cfg          config.Config
	Cat          *slo.Catalogue
	Store        incidents.Store
	ServiceToken string // empty: /admin refuses every call
}

// MountFunc returns a chi.Mount-compatible callback closed over Deps.
// Kept separate from a top-level Mount() so main() can wire dependencies
// without globals.
//
// A nil Deps.Store is replaced with an in-memory fallback so tests and
// the local-dev binary keep working without a Postgres backend wired up.
func MountFunc(d Deps) func(chi.Router) {
	if d.Store == nil {
		d.Store = incidents.NewInMemory()
	}
	return func(r chi.Router) {
		// Public status page feed (legacy, kept for the existing
		// status.iogrid.org JSON contract). Mounted at /status as well
		// as nested under the /status/* tree for completeness.
		r.Get("/status", status.Handler(d.Cat, d.Cfg))

		// New /status/* tree powering the redesigned page.
		r.Route("/status/", func(r chi.Router) {
			// Public reads.
			r.Get("/posture", status.PostureHandler(d.Cat, d.Store, d.Cfg))
			r.Get("/uptime", status.UptimeHandler(d.Store))
			// Subscribe is publicly POSTable (with per-IP rate-limit).
			r.Post("/subscribe", status.SubscribeHandler(d.Store))

			// Admin mutations.
			r.Group(func(r chi.Router) {
				r.Use(status.AdminAuth(d.Cfg.AdminToken))
				r.Post("/incidents", status.CreateIncidentHandler(d.Store))
				r.Post("/incidents/{id}/updates", status.AppendIncidentUpdateHandler(d.Store))
			})
		})

		// Service-discovery probe used by gateway-bff.
		r.Route("/v1", func(r chi.Router) {
			r.Get("/", indexHandler)
			r.Get("/slos", slosHandler(d.Cat))
		})

		r.With(serviceOnly(d.ServiceToken)).Post("/internal/v1/people/forget", forget(d.Store))
		if keeper, ok := d.Store.(kept.Keeper); ok {
			r.With(serviceOnly(d.ServiceToken)).Post(kept.Path, keeper.Kept())
		}

		r.Route("/admin", func(r chi.Router) {
			r.Use(serviceOnly(d.ServiceToken))
			r.Post("/reload", reloadHandler(d.Cfg))
			r.Get("/collector-config", collectorConfigHandler(d.Cfg))
		})
	}
}

// serviceOnly refuses every caller without the service token.
func serviceOnly(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !svcauth.Allowed(r, token) {
				svcauth.Refuse(w, token)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// forget deletes what this service has under the addresses of a person who deletes the account:
//
//	POST /internal/v1/people/forget {"mails":["…"]} -> 204
//
// It can be repeated, and an address that nobody has written down is none the worse.
func forget(store incidents.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Mails []string `json:"mails"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || len(in.Mails) == 0 {
			svcauth.Error(w, http.StatusBadRequest, "bad_request", `the body is {"mails":["…"]}`)
			return
		}
		if err := store.Forget(r.Context(), in.Mails); err != nil {
			fault.Text(w, r, http.StatusServiceUnavailable, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// indexHandler returns a stable JSON envelope identifying the service.
func indexHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"service": "telemetry-svc",
		"status":  "ready",
	})
}

// slosHandler returns the parsed SLO catalogue as JSON for inspection.
// Admin-only UI in the management plane consumes this.
func slosHandler(cat *slo.Catalogue) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if cat == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"slos": []any{}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"slos": cat.SLOs})
	}
}

// reloadHandler regenerates the collector config and writes it to disk.
// The otelcol container picks up the file change and hot-reloads its
// pipelines. Returns 204 on success; 5xx on render error.
func reloadHandler(cfg config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := collector.WriteAtomic(cfg); err != nil {
			fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("collector reload: %w", err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// collectorConfigHandler returns the rendered collector YAML so an
// operator can inspect the live config without exec-ing into the Pod. It
// shows that a store has a login, not which: the login is in the file only.
func collectorConfigHandler(cfg config.Config) http.HandlerFunc {
	for _, login := range []*string{&cfg.MimirBasicAuth, &cfg.LokiBasicAuth} {
		if *login != "" {
			*login = "masked"
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := collector.Build(cfg)
		if err != nil {
			fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("render: %w", err))
			return
		}
		w.Header().Set("Content-Type", "text/yaml")
		_, _ = w.Write(out)
	}
}

// Mount keeps the legacy stub signature so the shared server's Options
// continues to compile with the existing main.go boot sequence. Real
// wiring goes through MountFunc(Deps).
//
// Deprecated: prefer MountFunc. Removed once main.go is migrated.
func Mount(r chi.Router) {
	r.Route("/v1", func(r chi.Router) {
		r.Get("/", indexHandler)
	})
}
