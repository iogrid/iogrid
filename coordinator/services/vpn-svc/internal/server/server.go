package server

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// Mount registers all VPN service routes on the chi router.
//
// Mount itself checks no caller; the service runs MountGuarded (guard.go).
// validator may be nil in tests — every POST /v1/vpn/sessions is then accepted
// unauthenticated. Production passes a BillingValidator pointed at billing-svc.
//
// escrow may be nil — without it the $GRID payment authorization layer
// (#596) is disabled and POST /v1/vpn/sessions/{id}/heartbeat / .../settle
// return 503. When non-nil, the request-session handler also accepts an
// optional payment_authorization field per the EPIC #581 LOCKED MODEL.
//
// homes may be nil: then homes are no places of the VPN, and nobody hears of them. ownHome: somebody can go out through
// their own computer at home. balances may be nil: then no signed-in device gets in.
func Mount(h chi.Router, st store.Store, logger *slog.Logger, validator APIKeyValidator, balances Balances, escrow *EscrowDeps, homes *Homes, ownHome bool) error {
	bell := newBell()
	h.Route("/v1/vpn", func(r chi.Router) {
		// Session endpoints
		r.Post("/sessions", NewRequestSession(st, logger).WithValidator(validator).WithEscrow(escrow).Handle)
		r.Get("/sessions/{sessionID}", NewGetSession(st, balances, logger).Handle)
		r.Put("/sessions/{sessionID}/confirm", NewConfirmCandidate(st, logger).Handle)
		r.Post("/sessions/{sessionID}/refresh", NewRefreshSession(st, logger).Handle)
		r.Post("/sessions/{sessionID}/terminate", NewTerminateSession(st, logger).Handle)

		// $GRID payment escrow (#596 / Track 5) — disabled when escrow nil
		r.Post("/sessions/{sessionID}/heartbeat", NewHeartbeat(escrow).Handle)
		r.Post("/sessions/{sessionID}/settle", NewSettleSession(escrow).Handle)

		// Track 3 (#588 / #605): mobile PacketTunnelProvider session
		// bring-up. Distinct from the legacy POST /sessions handler
		// (ICE-candidate daemon flow) — kept separate while we
		// migrate. The mobile handler returns the complete WG peer
		// config in one round-trip so PacketTunnelProvider can call
		// WireGuardAdapter.start without follow-up calls.
		r.Post("/sessions/mobile", NewRequestMobileSession(st, logger).withBell(bell).WithValidator(validator).withBalances(balances).Handle)

		// Provider lifecycle:
		// - POST /providers/{id}/register — daemon's first call on startup,
		//   inserts the row that later health/candidate calls will UPDATE.
		// - candidate registration / retrieval
		r.Post("/providers/{providerID}/register", NewRegisterProvider(st, logger).Handle)
		r.Post("/providers/{providerID}/candidates", NewRegisterCandidates(st, logger).Handle)
		r.Get("/providers/{providerID}/candidates", NewGetCandidates(st, logger).Handle)

		// Provider health probes + graceful shutdown (VPN-7, #511).
		// `/health` is the periodic heartbeat (every 15 s from the
		// daemon); `/offline` is the one-shot SIGTERM notification
		// the daemon emits during graceful shutdown so customer
		// SDKs can failover before the staleness window expires.
		r.Post("/providers/{providerID}/health", NewUpdateHealth(st, logger).Handle)
		r.Post("/providers/{providerID}/offline", NewMarkOffline(st, logger).Handle)

		// Regional failover
		r.Post("/sessions/{sessionID}/failover", NewTriggerFailover(st, logger).withBell(bell).Handle)

		// Regional provider listing — for debugging + the VPN-18 smoke
		// test. Returns providers grouped by region with health status
		// + session_count. Outside callers get only the count (guard.go).
		r.Get("/regions/{region}/providers", NewListProvidersInRegion(st, logger).Handle)

		// Region picker for customer CLI / web UI (#545).
		r.Get("/regions", NewListRegions(st, homes, ownHome, logger).Handle)

		// Customer's own sessions — used by /customer/vpn web page (#541).
		// The customer's own API key, or the service token: gateway-bff
		// scopes by the signed-in user before forwarding.
		r.Get("/customers/{customerID}/sessions", NewListSessionsByCustomer(st, logger).Handle)

		// Cascade-terminate every active session owned by the customer
		// (#549). gateway-bff calls this from /logout AFTER the local
		// API key is revoked so a compromised key can't outlive the
		// logout. Returns {"terminated": <count>}.
		r.Post("/customers/{customerID}/sessions/terminate-all", NewTerminateAllForCustomer(st, logger).Handle)

		// WG peer binding (#536) — provider daemon side. Daemon polls
		// /providers/{id}/assigned-sessions every 5s; for each new
		// session it allocates a peer slot and POSTs back its WG
		// public key via /sessions/{id}/bind-provider. Customer SDK
		// reads the same key via GET /sessions/{id} once bound.
		r.Get("/providers/{providerID}/assigned-sessions", NewListAssignedSessions(st, logger).withBell(bell).Handle)
		// #788: restart-recovery poll. Returns ALL live bound sessions for
		// this provider (no already-keyed / 15-min exclusion that
		// /assigned-sessions applies) so a daemon that lost its in-memory
		// boringtun peer map on restart can re-upsert every previously-bound
		// customer and stop stranding them ("did not decapsulate").
		r.Get("/providers/{providerID}/bound-sessions", NewListBoundSessions(st, logger).Handle)
		r.Post("/sessions/{sessionID}/bind-provider", NewBindProvider(st, logger).withBell(bell).Handle)
		r.Post("/sessions/{sessionID}/bind-customer-wg-key", NewBindCustomerWgKey(st, logger).Handle)
	})

	logger.Info("vpn service routes mounted",
		slog.Bool("escrow_enabled", escrow != nil && escrow.Svc != nil))
	return nil
}

// codes are the words of a status for the SDKs, as in the refusals of guard.go.
var codes = map[int]string{
	http.StatusBadRequest:         "invalid_argument",
	http.StatusUnauthorized:       "unauthenticated",
	http.StatusNotFound:           "not_found",
	http.StatusConflict:           "failed_precondition",
	http.StatusServiceUnavailable: fault.Unavailable,
}

// respondError answers with words of ours. For an error there is respondFault.
func respondError(w http.ResponseWriter, status int, message string) {
	svcauth.Error(w, status, cmp.Or(codes[status], fault.Internal), message)
}

// respondNoProvider says that nobody's computer is there to connect to. The phone tells its owner
// to pick another place then, and only then: every other 503 is about us.
func respondNoProvider(w http.ResponseWriter, message string) {
	svcauth.Error(w, http.StatusServiceUnavailable, "no_provider", message)
}

// badKind answers a kind that there is not.
const badKind = `kind is "home" or "datacenter", or is left out`

// noneThere says that no computer is there, and of which kind when somebody asked for one: he never gets the other one
// without a word.
func noneThere(kind, anyKind string) string {
	switch kind {
	case uplink.Home:
		return "no computer in a home is there right now: choose another place, or leave out the kind"
	case uplink.DataCenter:
		return "no computer in a data center is there right now: choose another place, or leave out the kind"
	}
	return anyKind
}

// respondFault answers r when err came of it, which is no fault of the caller. Package fault
// says what he hears of it. A customer whose VPN is stopped reads that, and why.
func respondFault(w http.ResponseWriter, r *http.Request, err error) {
	if stop, ok := isStopped(err); ok {
		respondStopped(w, r, stop)
		return
	}
	if errors.Is(err, errTooManyNew) {
		svcauth.Error(w, http.StatusServiceUnavailable, CodeTooManyNew, tooManyNew)
		return
	}
	if errors.Is(err, errNetworkStopped) {
		svcauth.Error(w, http.StatusForbidden, CodeNetworkStopped, networkStopped)
		return
	}
	a := fault.New(r, err, fault.TryAgain)
	respondError(w, a.Status, a.Message)
}

// respondStoreError does the same for an error of the store, which can also say that what the
// caller has named is not there.
func respondStoreError(w http.ResponseWriter, r *http.Request, missing string, err error) {
	if errors.Is(err, store.ErrNotFound) {
		respondError(w, http.StatusNotFound, missing)
		return
	}
	respondFault(w, r, err)
}
