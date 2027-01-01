package server

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// How many numbers can connect for the first time in one day (UTC). A house and a school stay far below it, and so does a
// provider of mobile phones that has one address for thousands of them. Who already has a number is never counted.
const (
	newFromOneNetwork = 200
	newFromUnknown    = 5000 // all whose network nobody can tell, together
)

const tooManyNew = "too many phones and computers have connected for the first time from your network today: please try again tomorrow, or from another network"

// errTooManyNew is an answer of 503 and not of 429, which the apps read as: your free share is used up.
var errTooManyNew = errors.New(tooManyNew)

// CodeTooManyNew is what a program knows that answer by.
const CodeTooManyNew = "too_many_new"

// newToday counts them by network. A number costs nothing and has a free share, so without it one program could make as many
// as it likes. It is in memory alone: nobody writes down where a number came from.
type newToday struct {
	mu   sync.Mutex
	day  time.Time
	from map[string]int
}

func (n *newToday) oneMore(network string, now time.Time) bool {
	most := newFromOneNetwork
	if network == "" {
		most = newFromUnknown
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if day := now.UTC().Truncate(24 * time.Hour); !day.Equal(n.day) {
		n.day, n.from = day, map[string]int{}
	}
	if n.from[network] >= most {
		return false
	}
	n.from[network]++
	return true
}

type networkKey struct{}

// from is the context of r for Validate: it has the network that the key comes from. A new number without one counts for all
// whose network nobody can tell.
func from(r *http.Request) context.Context {
	return context.WithValue(r.Context(), networkKey{}, server.Caller(server.ClientIP(r.Header, r.RemoteAddr)))
}
