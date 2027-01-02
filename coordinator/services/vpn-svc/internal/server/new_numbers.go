package server

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// A number costs nothing and has a free share, so without a limit one program could make as many as it likes. Each network
// has a store of new numbers that fills up again evenly: a token bucket, kept as the one time when it is full again. The
// store is large, for many people share one address of a phone company, and it fills slowly, for what one address can take
// for free in a day must stay small beside what all our exits carry. Who already has a number is never counted, and a month
// that is paid has a store of its own.
const (
	// NewFromOneNetwork is how many new numbers one network can bring at once, if the setting does not say it.
	NewFromOneNetwork = 200
	// NewInAnHour is how many more it can bring in each hour after that, if the setting does not say it.
	NewInAnHour = 10
	// fromUnknown is how many networks those count for, together, whose network nobody can tell.
	fromUnknown = 25
	// fromOneMonth is how many the code of a month can bring at once. It is no more than its places need, for whoever
	// shares their internet has a month that nobody has paid. They come back in the time that the store of a network needs.
	fromOneMonth = 2 * store.MonthPlaces
	// keptFor is how long a network is kept after its last new number: one that brings a few each day is seen as well.
	keptFor = 24 * time.Hour
	// forgetEvery is when it looks which networks it can forget.
	forgetEvery = 10 * time.Minute
)

const tooManyNew = "too many phones and computers have connected for the first time from your network just now: please try again in a few minutes, or from another network"

// errTooManyNew is an answer of 503 and not of 429, which the apps read as: your free share is used up.
var errTooManyNew = errors.New(tooManyNew)

// CodeTooManyNew is what a program knows that answer by.
const CodeTooManyNew = "too_many_new"

// newNumbers counts them. It is in memory alone: nobody writes down where a number came from.
type newNumbers struct {
	atOnce, inAnHour int // from one network

	mu sync.Mutex
	by map[string]*broughtBy
}

// broughtBy is what is kept of one network.
type broughtBy struct {
	full        time.Time // when its store is full again
	since, last time.Time // its first and its last new number
	came, away  int       // its new numbers, and how many were turned away
}

// ofAMonth stands in front of the name of a month, which is counted beside the networks.
const ofAMonth = "month "

// holds is how many new numbers are in the store of a network when it is full.
func (n *newNumbers) holds(network string) int {
	switch {
	case network == "":
		return n.atOnce * fromUnknown
	case strings.HasPrefix(network, ofAMonth):
		return fromOneMonth
	}
	return n.atOnce
}

// fullAgain is how long an empty store needs until it is full, whatever goes into it.
func (n *newNumbers) fullAgain() time.Duration {
	return time.Duration(n.atOnce) * time.Hour / time.Duration(n.inAnHour)
}

// each is how long the store of a network needs for one more.
func (n *newNumbers) each(network string) time.Duration {
	return n.fullAgain() / time.Duration(n.holds(network))
}

func (n *newNumbers) oneMore(network string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	by := n.by[network]
	if by == nil {
		by = &broughtBy{since: now}
	}
	full := by.full
	if full.Before(now) {
		full = now
	}
	if full = full.Add(n.each(network)); full.Sub(now) > n.fullAgain() {
		by.away++
		return false
	}
	if len(n.by) == 0 {
		n.by = map[string]*broughtBy{}
		time.AfterFunc(forgetEvery, n.forget)
	}
	by.full, by.last = full, now
	by.came++
	n.by[network] = by
	return true
}

// giveBack is for a number that there is not after all.
func (n *newNumbers) giveBack(network string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if by := n.by[network]; by != nil {
		by.full = by.full.Add(-n.each(network))
		by.came--
	}
}

// forget forgets the networks whose store is full and that have brought nobody for a day, and comes again while there are others.
func (n *newNumbers) forget() {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(n.by, func(_ string, by *broughtBy) bool {
		return !by.full.After(now) && now.Sub(by.last) >= keptFor
	})
	if len(n.by) > 0 {
		time.AfterFunc(forgetEvery, n.forget)
	}
}

// UsedUp is a network that has brought as many new numbers as a store holds since we know it. That it took its time does not
// help it: a program that stays just below the limit is never turned away, and is here all the same.
type UsedUp struct {
	// Of is "network", "unknown" for all those together whose network nobody can tell, or "month" for the code of one.
	Of string `json:"of"`
	// Network is its address, or its first half with IPv6. The code of a month is not named.
	Network    string    `json:"network,omitempty"`
	Came       int       `json:"came"`
	TurnedAway int       `json:"turned_away"`
	Since      time.Time `json:"since"`
	Last       time.Time `json:"last"`
}

// UsedUp are those networks, the one with the most on top.
func (v *ConsumerRegisteringValidator) UsedUp() []UsedUp {
	n := &v.numbers
	n.mu.Lock()
	defer n.mu.Unlock()
	all := []UsedUp{}
	for network, by := range n.by {
		if by.came < n.holds(network) {
			continue
		}
		u := UsedUp{Of: "network", Network: network, Came: by.came, TurnedAway: by.away, Since: by.since.UTC(), Last: by.last.UTC()}
		switch {
		case network == "":
			u.Of = "unknown"
		case strings.HasPrefix(network, ofAMonth):
			u.Of, u.Network = "month", ""
		}
		all = append(all, u)
	}
	slices.SortFunc(all, func(a, b UsedUp) int {
		return cmp.Or(cmp.Compare(b.Came, a.Came), cmp.Compare(a.Network, b.Network), a.Since.Compare(b.Since))
	})
	return all
}

// MountUsedUp shows them to an administrator, and beside them which networks are stopped. The guard keeps everything below
// operator/ for the services of ours.
func MountUsedUp(h chi.Router, usedUp func() []UsedUp, stops NetworkStops) {
	h.Get("/v1/vpn/operator/used-up", func(w http.ResponseWriter, r *http.Request) {
		all, stopped := usedUp(), []store.NetworkStop{}
		if stops != nil {
			var err error
			if stopped, err = stops.All(r.Context()); err != nil {
				respondFault(w, r, err)
				return
			}
		}
		say(w, map[string]any{"networks": all[:min(len(all), mostRows)], "more": len(all) > mostRows, "stops": stopped})
	})
}

type comesFromKey struct{}

// comesFrom is what a new number counts for: its network, "" when nobody can tell it, or the month that it shows, once
// month says that somebody has paid it. Only a new number asks.
type comesFrom struct {
	network string
	month   func(context.Context) (name string, isPaid bool)
}

func (c comesFrom) counts(ctx context.Context) string {
	if c.month != nil {
		if name, isPaid := c.month(ctx); isPaid {
			return ofAMonth + name
		}
	}
	return c.network
}

// from is the context of r for Validate: it has the network that the key comes from.
func from(r *http.Request) context.Context { return fromWith(r, nil) }

// fromWith is from for somebody who shows the code of a month.
func fromWith(r *http.Request, month func(context.Context) (string, bool)) context.Context {
	return context.WithValue(r.Context(), comesFromKey{}, comesFrom{server.Caller(server.ClientIP(r.Header, r.RemoteAddr)), month})
}
