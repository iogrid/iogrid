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

// calls are those that one of the two ends has signed and the other has not yet. They are kept apart from the
// links, for these may break in between.
type calls struct {
	mu   sync.Mutex
	open map[string]half
}

type half struct {
	from int
	said direct.Statement
	late *time.Timer
}

// waitFor is how long one half waits for the other. Both ends say the last ones again on each new link. Who has
// said nothing by then has not seen the end of the call, and the word of the other counts: to sign nothing
// must not be a way to pay nothing.
const waitFor = 2 * time.Minute

// mostOpen is how many halves wait at most.
const mostOpen = 100_000

// callID names a call of one connection for good.
func callID(customer, home []byte, call uint64) string {
	h := sha256.New()
	c, o := sha256.Sum256(customer), sha256.Sum256(home)
	h.Write(c[:])
	h.Write(o[:])
	h.Write(binary.BigEndian.AppendUint64(nil, call))
	return hex.EncodeToString(h.Sum(nil))
}

// add calls settle with both statements as soon as there are two, or when the second one is late.
func (c *calls) add(id string, from int, said direct.Statement, settle func(both [2]direct.Statement)) {
	c.mu.Lock()
	first, there := c.open[id]
	if there && first.from == from { // said again
		c.mu.Unlock()
		return
	}
	if there && first.late.Stop() {
		delete(c.open, id)
		c.mu.Unlock()
		var both [2]direct.Statement
		both[from], both[first.from] = said, first.said
		settle(both)
		return
	}
	defer c.mu.Unlock()
	if len(c.open) >= mostOpen {
		return // it is said again
	}
	if c.open == nil {
		c.open = map[string]half{}
	}
	c.open[id] = half{from: from, said: said, late: time.AfterFunc(waitFor, func() {
		c.mu.Lock()
		delete(c.open, id)
		c.mu.Unlock()
		both := [2]direct.Statement{{Broken: true}, {Broken: true}}
		both[from] = said
		settle(both)
	})}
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

// trust remembers who has counted differently. One of the two is wrong, and we do not know which. These two
// count no more together for a day, and who has it with three others counts with nobody: his calls go through
// our service, which then counts itself.
type trust struct {
	mu   sync.Mutex
	with map[string]map[string]time.Time
}

const (
	strikesFor = 24 * time.Hour
	strikes    = 3
)

func (t *trust) strike(who, provider string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.with == nil {
		t.with = map[string]map[string]time.Time{}
	}
	for _, pair := range [][2]string{{"c" + who, provider}, {"p" + provider, who}} {
		if t.with[pair[0]] == nil {
			t.with[pair[0]] = map[string]time.Time{}
		}
		t.with[pair[0]][pair[1]] = time.Now()
	}
}

func (t *trust) has(who, provider string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, one := range []string{"c" + who, "p" + provider} {
		for other, at := range t.with[one] {
			if time.Since(at) > strikesFor {
				delete(t.with[one], other)
			}
		}
		if len(t.with[one]) == 0 {
			delete(t.with, one)
		}
		if len(t.with[one]) >= strikes {
			return false
		}
	}
	_, wrong := t.with["c"+who][provider]
	return !wrong
}

// count takes the word of one end about a call.
func (h *home) count(from int, m direct.Message) {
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
	h.customer.service.calls.add(id, from, said, func(both [2]direct.Statement) { h.settle(counter, id, both) })
}

// settle charges a call. The links of both may be gone by now.
func (h *home) settle(counter Counter, id string, both [2]direct.Statement) {
	ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	service := h.customer.service
	units, ok := agreed(both[customersEnd], both[homesEnd])
	if !ok {
		counter.Disagree(ctx, h.run, id, both[customersEnd].Units, both[homesEnd].Units)
		service.trust.strike(h.customer.to.Who, h.run.ProviderID)
		h.sayHome(direct.Message{Kind: direct.Budget}) // no more on this connection
		service.Log.Warn("two ends have counted a call differently", slog.String("run", h.run.ID),
			slog.Uint64("customer", both[customersEnd].Units), slog.Uint64("home", both[homesEnd].Units))
		return
	}
	if units == 0 {
		return
	}
	if err := counter.Charge(ctx, h.run, id, units); err != nil {
		// Again after waitFor, with the same id.
		service.calls.add(id, homesEnd, direct.Statement{Units: units}, func([2]direct.Statement) {
			h.settle(counter, id, [2]direct.Statement{{Units: units}, {Units: units}})
		})
		service.Log.Error("a call is not charged yet", slog.String("run", h.run.ID), slog.String("error", err.Error()))
	}
}
