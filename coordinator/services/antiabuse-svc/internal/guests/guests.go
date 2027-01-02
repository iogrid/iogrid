// Package guests makes the list of hosts that nobody reaches through the home of somebody else. The computer in that home
// asks nobody when a guest wants to go somewhere: it has the whole list.
//
// Every source counts. A home that is open on half of what we know is worse than one that is closed for a day, so without
// one of them there is no list at all.
package guests

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
	"github.com/iogrid/iogrid/coordinator/shared/badhosts"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Path is where vpn-svc asks for it.
const Path = "/v1/bad-hosts"

// Feed is a list of bad addresses on the internet, or of bad names.
type Feed interface {
	Name() string
	// Hosts are what it closes, and none before it has come.
	Hosts() filters.Hosts
	// LastSync is when its makers wrote what it has now.
	LastSync() time.Time
}

// Lists are what the list is made of.
type Lists struct {
	Sources []Feed
	// Closed are the domains that the operator has closed, with everything below them.
	Closed []string

	mu sync.Mutex
	// made is the last one, and of says from when each source was then. Somebody asks every minute, and it takes half a
	// second to make.
	made badhosts.List
	of   []time.Time
}

// list is that list. The error says what is missing.
func (l *Lists) list(now time.Time) (badhosts.List, error) {
	if len(l.Sources) == 0 {
		return badhosts.List{}, errors.New("there is no source")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	written := make([]time.Time, len(l.Sources))
	for i, s := range l.Sources {
		written[i] = s.LastSync()
	}
	if !slices.EqualFunc(written, l.of, time.Time.Equal) {
		var hosts []string
		for _, s := range l.Sources {
			its := s.Hosts()
			if len(its) == 0 {
				return badhosts.List{}, fmt.Errorf("%s has not come", s.Name())
			}
			hosts = append(hosts, its...)
		}
		l.made, l.of = badhosts.New(hosts, slices.Clone(l.Closed)), written
	}
	all := l.made
	// As old as the oldest: a new one says nothing about the others.
	all.AgeSecs = int64(max(0, now.Sub(slices.MinFunc(written, time.Time.Compare))).Seconds())
	return all, nil
}

// Handle answers the list. 503 while a source is missing: a computer then lets in no guest. vpn-svc keeps the last one that
// it has, and lets it grow old.
func (l *Lists) Handle(w http.ResponseWriter, r *http.Request) {
	list, err := l.list(time.Now())
	if err != nil {
		slog.Warn("there is no list of bad hosts for the guests in a home", slog.String("error", err.Error()))
		svcauth.Error(w, http.StatusServiceUnavailable, "unavailable", "a list of bad addresses is missing")
		return
	}
	list.Write(w, r)
}
