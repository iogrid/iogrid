package server

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// A number costs nothing and has a free share, so without a limit one program could make as many as it likes. Each network
// has a store of new numbers that fills up again evenly: a token bucket, kept as the one time when it is full again. The
// thousands who share one address of a phone company come over some hours, and whoever finds the store empty waits for
// minutes and not for tomorrow. Who already has a number is never counted, and a month that is paid has a store of its own.
const (
	// NewFromOneNetwork is how many new numbers one network can bring at once, if the setting does not say it.
	NewFromOneNetwork = 200
	// fromUnknown is how many networks those count for, together, whose network nobody can tell.
	fromUnknown = 25
	// fromOneMonth is how many the code of a month can bring at once. It is no more than its places need, for whoever
	// shares their internet has a month that nobody has paid.
	fromOneMonth = 2 * store.MonthPlaces
	// fullAgain is how long an empty store needs until it is full, however much goes into it: with 200 that is two a minute.
	fullAgain = 100 * time.Minute
	// forgetEvery is when it looks which networks it can forget. None is kept for longer than the two together.
	forgetEvery = 10 * time.Minute
)

const tooManyNew = "too many phones and computers have connected for the first time from your network just now: please try again in a few minutes, or from another network"

// errTooManyNew is an answer of 503 and not of 429, which the apps read as: your free share is used up.
var errTooManyNew = errors.New(tooManyNew)

// CodeTooManyNew is what a program knows that answer by.
const CodeTooManyNew = "too_many_new"

// newNumbers counts them. It is in memory alone: nobody writes down where a number came from.
type newNumbers struct {
	most int // at once, from one network

	mu   sync.Mutex
	full map[string]time.Time // when the store of a network is full again
}

// ofAMonth stands in front of the name of a month, which is counted beside the networks.
const ofAMonth = "month "

// each is how long the store of a network needs for one more.
func (n *newNumbers) each(network string) time.Duration {
	most := n.most
	switch {
	case network == "":
		most *= fromUnknown
	case strings.HasPrefix(network, ofAMonth):
		most = fromOneMonth
	}
	return fullAgain / time.Duration(most)
}

func (n *newNumbers) oneMore(network string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	full := n.full[network]
	if full.Before(now) {
		full = now
	}
	if full = full.Add(n.each(network)); full.Sub(now) > fullAgain {
		return false
	}
	if len(n.full) == 0 {
		n.full = map[string]time.Time{}
		time.AfterFunc(forgetEvery, n.forget)
	}
	n.full[network] = full
	return true
}

// giveBack is for a number that there is not after all.
func (n *newNumbers) giveBack(network string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if full, ok := n.full[network]; ok {
		n.full[network] = full.Add(-n.each(network))
	}
}

// forget forgets the networks whose store is full, and comes again while there are others.
func (n *newNumbers) forget() {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(n.full, func(_ string, full time.Time) bool { return !full.After(now) })
	if len(n.full) > 0 {
		time.AfterFunc(forgetEvery, n.forget)
	}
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
