// Package limit counts what comes from one caller, so that one does not take the place of the others.
package limit

import (
	"sync"
	"time"
)

// How much one caller, and all whose address we do not know together, may do in ten minutes.
const (
	OfOne     = 20
	OfUnknown = 400
)

// Callers counts for ten minutes and then begins again. The zero value is ready. A caller is what
// shared/server.Caller gives, "" for all whose address we do not know. Each pod counts for itself.
type Callers struct {
	mu    sync.Mutex
	until time.Time
	count map[string]int
}

// Allow counts one more, unless this caller has had all of his.
func (c *Callers) Allow(who string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.full(who) {
		return false
	}
	c.count[who]++
	return true
}

// Full says whether this caller has had all of his.
func (c *Callers) Full(who string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.full(who)
}

func (c *Callers) full(who string) bool {
	if now := time.Now(); !now.Before(c.until) {
		c.until, c.count = now.Add(10*time.Minute), map[string]int{}
	}
	if who == "" {
		return c.count[who] >= OfUnknown
	}
	return c.count[who] >= OfOne
}
