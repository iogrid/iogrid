// Package server holds the HTTP route definitions for the providers-svc microservice.
//
// Provider registration, capability inventory, scheduling state, transparency dashboard backend.
//
// The Connect-Go handlers from the three pb services (ProviderRegistration,
// Scheduling, Dashboard) are mounted under their canonical
// `/iogrid.providers.v1.<svc>/` paths. The `/v1/` JSON envelope kept from
// the scaffolding stays in place for the gateway-bff service-discovery
// probe.
package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/ca"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/geoip"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/homeaddr"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// Deps bundles the injected dependencies so tests can swap them out.
type Deps struct {
	Store store.Store
	CA    *ca.CA
	// GeoIP resolves observed source IPs into country/region for the
	// providers row. main wires either the .mmdb-backed reader or a
	// NoopLookuper; tests inject geoip.StubLookuper. May be nil — the
	// handler constructors substitute NoopLookuper in that case.
	GeoIP geoip.Lookuper
	// CarrierNAT are the addresses that many homes may stand under.
	CarrierNAT homeaddr.Known
	// Released answers whether there is a signed package of a version.
	Released Released
	Log      *slog.Logger
	// Now is the clock for what a program with an old key does; nil: time.Now.
	Now func() time.Time
}

// LargerBodies are the services that count each message themselves: see limit in Mount.
var LargerBodies = map[string]int64{
	"POST /" + providersv1connect.ProviderRegistrationServiceName + "/*": sharedserver.OwnSize,
	"POST /" + providersv1connect.SchedulingServiceName + "/*":           sharedserver.OwnSize,
	"POST /" + providersv1connect.DashboardServiceName + "/*":            sharedserver.OwnSize,
}

// Mount attaches the providers-svc routes onto the shared chi router. Called by main()
// after /healthz, /readyz, /metrics are already wired up by the shared
// bootstrap.
func Mount(deps Deps) func(chi.Router) {
	return func(r chi.Router) {
		r.Route("/v1", func(r chi.Router) {
			r.Get("/", indexHandler)
		})

		reg := handlers.NewRegistrationHandler(deps.Store, deps.CA, deps.GeoIP, deps.Log)
		sched := handlers.NewSchedulingHandler(deps.Store, deps.GeoIP, deps.Log)
		dash := handlers.NewDashboardHandler(deps.Store, deps.Log)

		// REST shim — the Rust daemon's iogrid-transport identity flow
		// POSTs to /api/v1/providers/pair with the lean
		// PairingRequest JSON shape. The shim translates that to the
		// canonical Connect PairDaemon RPC in-process so we keep a
		// single source of truth (the RegistrationHandler) for both
		// surfaces. See handlers/rest_pair.go for the wire shapes.
		r.Route("/api/v1/providers", func(r chi.Router) {
			r.Post("/pair", reg.PairDaemonREST)
			r.Method(http.MethodGet, "/address", handlers.NewAddressHandler(deps.Store, deps.CarrierNAT))
			// #746: the daemon POSTs its live capability snapshot here on
			// startup so the providers row (supported_types,
			// ios_build_enabled, host_macos_version) stays fresh after the
			// one-shot pairing handshake — otherwise a Mac that gains
			// iOS-build capability post-pairing under-reports in the admin
			// dashboard. Translates to UpdateCapabilityInventory in-process.
			r.Post("/{id}/capabilities", reg.CapabilityReportREST)
		})

		// Connect-Go handlers return (path, http.Handler) — the path is the
		// "/iogrid.providers.v1.<Service>/" prefix.
		// Any paired machine may call some of them, and a message is held in memory.
		limit, faults := connect.WithReadMaxBytes(4<<20), connect.WithInterceptors(fault.Interceptor())
		for _, mount := range []func() (string, http.Handler){
			func() (string, http.Handler) {
				return providersv1connect.NewProviderRegistrationServiceHandler(reg, limit, faults)
			},
			func() (string, http.Handler) {
				return providersv1connect.NewSchedulingServiceHandler(sched, limit, faults)
			},
			func() (string, http.Handler) {
				return providersv1connect.NewDashboardServiceHandler(dash, limit, faults)
			},
		} {
			path, h := mount()
			r.Mount(path, sharedserver.EndlessBody(h, providersv1connect.SchedulingServiceStreamHeartbeatsProcedure))
		}
	}
}

// indexHandler returns a stable JSON envelope identifying the service. Used
// by smoke tests and the gateway-bff service discovery probe.
func indexHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"service": "providers-svc",
		"status":  "ok",
	})
}
