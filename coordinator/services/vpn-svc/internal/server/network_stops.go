package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// An administrator can stop the new free numbers of a network that takes more than its share. Only a number that nobody
// knows yet asks: who has one goes on, and so does whoever brings a month that is paid, or an account.

// NetworkStops are the networks that are stopped.
type NetworkStops interface {
	Has(ctx context.Context, network string) (bool, error)
	All(ctx context.Context) ([]store.NetworkStop, error)
	Stop(ctx context.Context, network, why string, lasts time.Duration) error
	Lift(ctx context.Context, network string) error
}

// errNetworkStopped is an answer of 403: an app that does not know its code says that ioGrid does not answer, and with 429
// it would say that the free share is used up.
var errNetworkStopped = errors.New(networkStopped)

const networkStopped = "no new free share is open from your network: a number from before goes on, and a paid month works here"

// CodeNetworkStopped is what the apps know that answer by.
const CodeNetworkStopped = "network_stopped"

// stopLasts is for how long a network can be stopped.
var stopLasts = map[string]time.Duration{"day": 24 * time.Hour, "week": 7 * 24 * time.Hour, "until_lifted": 0}

// whyStopped are the reasons. They are fixed words, so nobody writes down whose address it is.
var whyStopped = []string{"many_new", "misuse", "trial"}

// networkOf is the name under which the new numbers of an address are counted, or "" when it is none on the internet. A
// network of IPv6 can also be named as the console shows it.
func networkOf(address string) string {
	address = strings.TrimSpace(address)
	if p, err := netip.ParsePrefix(address); err == nil {
		if network := server.Caller(p.Addr().String()); network == p.String() {
			return network
		}
		return ""
	}
	return server.Caller(address)
}

// MountNetworkStop lets an administrator stop a network and lift it. Its address is in the body alone, for others write
// down the path. Which are stopped stands beside those that have brought many: see MountUsedUp.
//
//	PUT /v1/vpn/operator/network-stops {"network", "stopped": true, "for": "day"|"week"|"until_lifted", "why": "many_new"|"misuse"|"trial"}
//	PUT /v1/vpn/operator/network-stops {"network", "stopped": false}
//	-> 200 {"stopped"}
func MountNetworkStop(h chi.Router, stops NetworkStops) {
	h.Put("/v1/vpn/operator/network-stops", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Network string `json:"network"`
			Stopped *bool  `json:"stopped"`
			For     string `json:"for"`
			Why     string `json:"why"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || in.Stopped == nil {
			respondError(w, http.StatusBadRequest, `"network" and "stopped" (true or false) are needed`)
			return
		}
		network := networkOf(in.Network)
		if network == "" {
			respondError(w, http.StatusBadRequest, "this is no address on the internet: one of IPv4, or one of IPv6, which stands for its whole /64")
			return
		}
		lasts, known := stopLasts[in.For]
		var err error
		switch {
		case !*in.Stopped:
			err = stops.Lift(r.Context(), network)
		case !known || !slices.Contains(whyStopped, in.Why):
			respondError(w, http.StatusBadRequest, `to stop a network, "for" (day, week or until_lifted) and "why" (`+strings.Join(whyStopped, ", ")+`) are needed`)
			return
		default:
			err = stops.Stop(r.Context(), network, in.Why, lasts)
		}
		if err != nil {
			respondFault(w, r, err)
			return
		}
		say(w, map[string]any{"stopped": *in.Stopped})
	})
}
