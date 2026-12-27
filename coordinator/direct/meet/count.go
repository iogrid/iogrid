package meet

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// Counter charges what is used by its amount. program-gateway has one for AI.
type Counter interface {
	// Budget is how many units may be used on one connection in all.
	Budget(ctx context.Context, run Run) (uint64, error)
	// Charge takes a call that both ends have signed. The same id again is the same call and charges nothing.
	Charge(ctx context.Context, run Run, id string, units uint64) error
	// Disagree hears of a call for which the two ends have signed different amounts. Nothing is charged.
	Disagree(ctx context.Context, run Run, id string, customer, home uint64)
}

// Calls are the calls that one of the two ends has signed and the other has not yet. They are kept apart from
// the links, for these may break in between. One for the whole service.
type Calls struct {
	mu   sync.Mutex
	open map[string]half
}

type half struct {
	from int
	said direct.Statement
	at   time.Time
}

// keepFor is how long one half waits for the other: both ends say the last ones again on each new link.
const keepFor = 10 * time.Minute

// mostOpen is how many halves wait at most.
const mostOpen = 100_000

var calls = &Calls{open: map[string]half{}}

// callID names a call of one connection for good.
func callID(customer, home []byte, call uint64) string {
	h := sha256.New()
	c, o := sha256.Sum256(customer), sha256.Sum256(home)
	h.Write(c[:])
	h.Write(o[:])
	h.Write(binary.BigEndian.AppendUint64(nil, call))
	return hex.EncodeToString(h.Sum(nil))
}

// add returns both statements as soon as there are two.
func (c *Calls) add(id string, from int, said direct.Statement) (both [2]direct.Statement, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	other, there := c.open[id]
	if !there || other.from == from {
		if len(c.open) >= mostOpen {
			for id, h := range c.open {
				if now.Sub(h.at) > keepFor {
					delete(c.open, id)
				}
			}
		}
		if there || len(c.open) < mostOpen {
			c.open[id] = half{from: from, said: said, at: now}
		}
		return both, false
	}
	delete(c.open, id)
	both[from], both[other.from] = said, other.said
	return both, true
}

// agreed is what a call costs, by what both have said. Who has seen its end knows it; if one of them has not,
// the word of the other counts.
func agreed(customer, home direct.Statement) (units uint64, ok bool) {
	switch {
	case customer.Broken && home.Broken:
		return 0, true
	case customer.Broken:
		return home.Units, true
	case home.Broken:
		return customer.Units, true
	}
	return customer.Units, customer.Units == home.Units
}

// count takes the word of one end about a call.
func (h *home) count(ctx context.Context, from int, m direct.Message) {
	counter := h.customer.to.Counter
	h.mu.Lock()
	cert := h.cert
	h.mu.Unlock()
	if counter == nil || cert == nil {
		return
	}
	by := cert
	if from == customersEnd {
		by = h.customer.cert
	}
	said, ok := direct.Signed(by, h.customer.cert, cert, m)
	if !ok {
		return
	}
	if from == customersEnd {
		h.sayHome(m) // the home serves on when it sees that its calls are signed
	}
	id := callID(h.customer.cert, cert, m.Call)
	both, ok := calls.add(id, from, said)
	if !ok {
		return
	}
	units, ok := agreed(both[customersEnd], both[homesEnd])
	if !ok {
		counter.Disagree(ctx, h.run, id, both[customersEnd].Units, both[homesEnd].Units)
		h.sayHome(direct.Message{Kind: direct.Budget}) // no more on this connection
		h.customer.service.Log.Warn("two ends have counted a call differently", slog.String("run", h.run.ID),
			slog.Uint64("customer", both[customersEnd].Units), slog.Uint64("home", both[homesEnd].Units))
		return
	}
	if units == 0 {
		return
	}
	if err := counter.Charge(ctx, h.run, id, units); err != nil {
		calls.add(id, customersEnd, both[customersEnd]) // the home says it again on the next link
		h.customer.service.Log.Error("a call is not charged yet", slog.String("run", h.run.ID), slog.String("error", err.Error()))
	}
}
