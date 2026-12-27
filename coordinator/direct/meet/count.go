package meet

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// Counter charges what is used by its amount. program-gateway has one for AI.
//
// The rule (docs/contracts/direct-v1.md, section 7): a call costs the smaller of the two amounts that both ends have
// signed. What only one end has signed costs nothing, whoever it is. So a home alone cannot charge a customer for
// anything; and a home that is not paid serves on for a few calls only.
type Counter interface {
	// Budget keeps credit of the customer for one connection until ctx ends, and says for how many units. So many
	// may be open there at a time. An error: there is no connection now.
	Budget(ctx context.Context, run Run) (uint64, error)
	// Charge takes a call. The same id again is the same call and charges nothing. ErrNoCredit: the customer cannot
	// pay it, and there is no use in asking again.
	Charge(ctx context.Context, run Run, id string, units uint64) error
}

// ErrNoCredit says that a customer cannot pay.
var ErrNoCredit = errors.New("meet: the customer has no credit")

const (
	// waitFor is how long the word of one end waits for that of the other. Both say the last ones again on each new
	// link, so a word that comes later still counts.
	waitFor = 10 * time.Minute
	// mostWaiting is how many words of one end wait on one connection: as many as there are requests at once.
	mostWaiting = 128
	// callsKept is how many calls of one connection are remembered. An end says its last 64 again.
	callsKept = 1024
	// bookKept is how long the book of a connection is kept when nobody is there. A call that is said again later has
	// the same id, and Charge knows it.
	bookKept = time.Hour
	// again is how long a call that could not be charged waits for the next try, up to mostAgain.
	again     = 10 * time.Second
	mostAgain = 10 * time.Minute
)

// callID names a call of one connection for good.
func callID(connection string, call uint64) string {
	sum := sha256.Sum256(binary.BigEndian.AppendUint64([]byte(connection), call))
	return hex.EncodeToString(sum[:16])
}

func connectionID(customer, home []byte) string {
	c, h := sha256.Sum256(customer), sha256.Sum256(home)
	return string(append(c[:], h[:]...))
}

// has says whether the book of a connection is there: then it is not a new one.
func (b *books) has(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.all[id] != nil
}

// books has what was said about the calls of each connection. They outlive the links, for these may break in between.
type books struct {
	mu  sync.Mutex
	all map[string]*book
}

// open returns the book of a connection, and what to do when its link has ended.
func (b *books) open(id string) (*book, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := b.all[id]
	if k == nil {
		if b.all == nil {
			b.all = map[string]*book{}
		}
		k = &book{id: id, calls: map[uint64]*call{}}
		b.all[id] = k
	}
	k.links++
	return k, sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		k.links--
		time.AfterFunc(bookKept, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if k.links == 0 && b.all[id] == k {
				delete(b.all, id)
			}
		})
	})
}

type book struct {
	id    string
	links int // of books.mu

	mu      sync.Mutex
	calls   map[uint64]*call
	order   []uint64 // their numbers, the oldest first
	waiting [2]int
}

// call is what the two ends have said about one. It is over with both words, and forgotten much later.
type call struct {
	said  [2]uint64 // 0: nothing
	waits bool      // one word is there, and the other one is not late yet
	odd   bool      // the two have not said the same: that is counted once
}

func (c *call) isOver() bool { return c.said[customersEnd] > 0 && c.said[homesEnd] > 0 }

// said is what a word has changed.
type said struct {
	taken  bool   // it is in the book, now or since before
	charge uint64 // both words are there now: that is what it costs
	odd    bool   // the two differ, and nobody has said so yet
	owed   int    // one more call, or one less, waits for the word of the customer's end
}

// hear takes the word of one end. The first one about a call counts. late is called when the customer's end has said
// nothing to the word of a home, with odd as above.
func (b *book) hear(from int, s direct.Statement, late func(odd bool)) said {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.calls[s.Call]
	if c == nil {
		if b.waiting[from] >= mostWaiting {
			return said{} // it is said again
		}
		c = &call{}
		b.calls[s.Call] = c
		b.order = append(b.order, s.Call)
		b.forget()
	}
	if c.said[from] > 0 {
		odd := c.said[from] != s.Units && !c.odd
		c.odd = c.odd || odd
		return said{taken: c.said[from] == s.Units, odd: odd}
	}
	c.said[from] = s.Units
	if !c.isOver() {
		c.waits = true
		b.waiting[from]++
		time.AfterFunc(waitFor, func() {
			if isLate, odd := b.isLate(from, s.Call, c); isLate {
				late(odd)
			}
		})
		if from == homesEnd {
			return said{taken: true, owed: 1}
		}
		return said{taken: true}
	}
	now := said{taken: true, charge: min(c.said[customersEnd], c.said[homesEnd])}
	if c.waits {
		c.waits = false
		b.waiting[1-from]--
		if from == customersEnd {
			now.owed = -1
		}
	}
	now.odd = c.said[customersEnd] != c.said[homesEnd] && !c.odd
	c.odd = c.odd || now.odd
	return now
}

// isLate is asked when a word has waited for long. True: it is that of a home. odd: nobody has said so yet.
func (b *book) isLate(from int, number uint64, c *call) (isLate, odd bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !c.waits || b.calls[number] != c {
		return false, false
	}
	c.waits = false
	b.waiting[from]--
	if from == customersEnd {
		// The home has not claimed it. Its number may still be used.
		delete(b.calls, number)
		b.order = slices.DeleteFunc(b.order, func(n uint64) bool { return n == number })
		return false, false
	}
	odd = !c.odd
	c.odd = true
	return true, odd
}

// forget drops the oldest calls, but none that waits.
func (b *book) forget() {
	if len(b.order) <= callsKept+2*mostWaiting {
		return
	}
	over := len(b.order) - callsKept
	b.order = slices.DeleteFunc(b.order, func(n uint64) bool {
		if over == 0 || b.calls[n].waits {
			return false
		}
		over--
		delete(b.calls, n)
		return true
	})
}

// trust remembers who has not said the same. One of the two is wrong, and we do not know which. Two who have it with
// many calls count no more together for a day, and who is apart from three others counts with nobody: the calls go
// through our service, which then counts itself. It is in the memory of this process, for it is only about how often
// somebody may try.
type trust struct {
	mu   sync.Mutex
	with map[string]map[string]*odds
	owed map[[2]string]int // calls of a home that wait for the word of a customer's end, over all connections of the two
}

// owes counts calls that wait, and says how many there are.
func (t *trust) owes(who, provider string, more int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.owed == nil {
		t.owed = map[[2]string]int{}
	}
	two := [2]string{who, provider}
	now := t.owed[two] + more
	if t.owed[two] = now; now <= 0 {
		delete(t.owed, two)
	}
	return now
}

type odds struct {
	calls int
	last  time.Time
}

const (
	// oddCalls is how many calls two ends may see differently in a day: a break, or somebody who hangs up in the last
	// moment.
	oddCalls  = 8
	oddFor    = 24 * time.Hour
	oddOthers = 3
)

func (t *trust) odd(who, provider string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.with == nil {
		t.with = map[string]map[string]*odds{}
	}
	for _, pair := range [][2]string{{"c" + who, provider}, {"p" + provider, who}} {
		if t.with[pair[0]] == nil {
			t.with[pair[0]] = map[string]*odds{}
		}
		o := t.with[pair[0]][pair[1]]
		if o == nil {
			o = &odds{}
			t.with[pair[0]][pair[1]] = o
		}
		o.calls, o.last = o.calls+1, time.Now()
	}
}

// has says whether these two may count together.
func (t *trust) has(who, provider string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, one := range []string{"c" + who, "p" + provider} {
		apart := 0
		for other, o := range t.with[one] {
			switch {
			case time.Since(o.last) > oddFor:
				delete(t.with[one], other)
			case o.calls >= oddCalls:
				apart++
			}
		}
		if len(t.with[one]) == 0 {
			delete(t.with, one)
		}
		if apart >= oddOthers {
			return false
		}
	}
	o := t.with["c"+who][provider]
	return o == nil || o.calls < oddCalls
}

// counted is the book of a connection that is charged by its amount.
type counted struct {
	*book
	cert   []byte // the home's
	budget uint64
}

// count takes the word of one end about a call.
func (h *home) count(from int, m direct.Message) {
	h.mu.Lock()
	k := h.counted
	h.mu.Unlock()
	if k == nil {
		return
	}
	by := k.cert
	if from == customersEnd {
		by = h.customer.cert
	}
	s, ok := direct.Signed(by, h.customer.cert, k.cert, m)
	if !ok {
		return
	}
	id := callID(k.id, s.Call)
	owes := func(more int) { h.customer.service.trust.owes(h.customer.to.Who, h.run.ProviderID, more) }
	now := k.hear(from, s, func(odd bool) {
		owes(-1)
		if odd {
			h.odd(id, "the customer's end says nothing")
		}
	})
	owes(now.owed)
	if from == customersEnd && now.taken {
		h.sayHome(m) // the home serves on when it sees that its calls are signed
	}
	if now.odd {
		h.odd(id, "the two have counted differently")
	}
	if now.charge > 0 {
		// No honest home lets a call begin that needs more than this.
		go h.charge(id, min(now.charge, k.budget), again)
	}
}

func (h *home) odd(id, why string) {
	service := h.customer.service
	service.trust.odd(h.customer.to.Who, h.run.ProviderID)
	service.Log.Warn("two ends do not say the same about a call", slog.String("why", why),
		slog.String("run", h.run.ID), slog.String("call", id))
}

// charge charges a call. The links of both may be gone by now.
func (h *home) charge(id string, units uint64, wait time.Duration) {
	ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	err := h.customer.to.Counter.Charge(ctx, h.run, id, units)
	switch log := h.customer.service.Log.With(slog.String("run", h.run.ID), slog.String("call", id)); {
	case err == nil:
	case errors.Is(err, ErrNoCredit):
		log.Warn("a call is not paid: the customer has no credit")
		h.sayHome(direct.Message{Kind: direct.Budget}) // nothing more on this connection
	default:
		log.Error("a call is not charged yet", slog.String("error", err.Error()))
		time.AfterFunc(wait, func() { h.charge(id, units, min(2*wait, mostAgain)) })
	}
}
