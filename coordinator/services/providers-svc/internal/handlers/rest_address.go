package handlers

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/homeaddr"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// AddressHandler tells the caller the public address it is seen under. A daemon
// asks for that of its home: customers must not reach the home by it, and the
// daemon offers proxy and VPN only while it knows it. Asking us keeps the
// question away from other parties. Mounted at `GET /api/v1/providers/address`.
//
// The answer must be the address of the home, not of a proxy on the way: one
// more proxy in front of the edge, for example a CDN, is counted in
// TRUSTED_PROXY_HOPS (infra/k8s/traefik/README.md). An address that homes of
// [homeaddr.Shared] owners or more stand under is not told, unless the operator
// has named it as a carrier's NAT; the alerter says so in the log.
type AddressHandler struct {
	store store.Store
	known homeaddr.Known
	log   *slog.Logger
}

// NewAddressHandler returns the handler. known are the carrier NATs that the
// operator has named; log may be nil.
func NewAddressHandler(s store.Store, known homeaddr.Known, log *slog.Logger) *AddressHandler {
	if log == nil {
		log = slog.Default()
	}
	return &AddressHandler{store: s, known: known, log: log}
}

func (h *AddressHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	address := server.ClientIP(r.Header, r.RemoteAddr)
	if !h.ofOneHome(r, address) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "the address of this home cannot be told now",
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"address": address})
}

func (h *AddressHandler) ofOneHome(r *http.Request, address string) bool {
	if _, err := netip.ParseAddr(address); err != nil {
		return false
	}
	if h.known.Contains(address) {
		return true
	}
	owners, err := h.store.CountOwnersAt(r.Context(), address, time.Now().Add(-homeaddr.HeardWithin))
	if err != nil {
		h.log.Warn("telling a home its address failed", slog.String("error", err.Error()))
		return false
	}
	return owners < homeaddr.Shared
}
