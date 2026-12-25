package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/homeaddr"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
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
//
// An address that is not public is told as it is, whoever stands under it: the
// edge has not seen the home then. The daemon knows that no home has such an
// address, and asks public STUN servers.
//
// Everybody may ask, and each count of owners reads the table of providers. So
// there is one at a time for an address, and it counts for [countHolds].
type AddressHandler struct {
	store store.Store
	known homeaddr.Known

	mu     sync.Mutex
	counts map[string]*ownerCount
}

const (
	countHolds = 10 * time.Second
	countsKept = 10_000 // addresses; then all are counted anew
)

// ownerCount is how many owners stood under an address at a time.
type ownerCount struct {
	turn   chan struct{} // holds one: whoever counts them, or reads the count
	at     time.Time
	owners int
}

// NewAddressHandler returns the handler. known are the carrier NATs that the
// operator has named.
func NewAddressHandler(s store.Store, known homeaddr.Known) *AddressHandler {
	return &AddressHandler{store: s, known: known, counts: map[string]*ownerCount{}}
}

func (h *AddressHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	address := server.ClientIP(r.Header, r.RemoteAddr)
	one, err := h.ofOneHome(r, address)
	if err != nil {
		writeFailure(w, r, http.StatusServiceUnavailable, fmt.Errorf("tell a home its address: %w", err))
		return
	}
	if !one {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "the address of this home cannot be told now",
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"address": address})
}

func (h *AddressHandler) ofOneHome(r *http.Request, address string) (bool, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return false, nil
	}
	if publicnet.Special(ip.Unmap()) || h.known.Contains(address) {
		return true, nil
	}
	owners, err := h.owners(r.Context(), address)
	return owners < homeaddr.Shared, err
}

// owners returns how many owners' providers stand under address.
func (h *AddressHandler) owners(ctx context.Context, address string) (int, error) {
	h.mu.Lock()
	count := h.counts[address]
	if count == nil {
		if len(h.counts) >= countsKept {
			clear(h.counts)
		}
		count = &ownerCount{turn: make(chan struct{}, 1)}
		h.counts[address] = count
	}
	h.mu.Unlock()

	select {
	case count.turn <- struct{}{}:
		defer func() { <-count.turn }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	if now := time.Now(); now.Sub(count.at) >= countHolds {
		owners, err := h.store.CountOwnersAt(ctx, address, now.Add(-homeaddr.HeardWithin))
		if err != nil {
			return 0, err
		}
		count.owners, count.at = owners, now
	}
	return count.owners, nil
}
