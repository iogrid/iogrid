package directly

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct/meet"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

const (
	// openUnits is how much may be open on one connection at a time: some of the longest answers.
	openUnits = 100
	// holdFor is how long the ledger keeps the credit for that. It gives back what nobody has ended for 30 minutes, so
	// a pod that dies holds nobody's credit for long.
	holdFor = 20 * time.Minute
	// ledgerWithin is what the ledger has for one answer.
	ledgerWithin = 10 * time.Second
	// inTurn is how often a word that must arrive is said again.
	inTurn = time.Second
)

// counter charges the questions that go to models directly, in the ledger of the door for AI: one call there for one
// call here, with the id that meet has made for it. So the same call is charged once, whoever says it again and in
// whichever pod.
//
// The credit for what is open is held by a call of its own, which ends with 0 units and costs nothing.
type counter struct {
	ledger ai.Ledger
	who    auth.Identity
	log    *slog.Logger
	owners sync.Map // run → who owns its computer
	holds  sync.Map // run → *hold
}

func (c *counter) call(run meet.Run, id string, units int) ai.Charge {
	owner, _ := c.owners.Load(run.ID)
	of, _ := owner.(string)
	return ai.Charge{
		Call: id, Workspace: c.who.WorkspaceID, Key: c.who.KeyName, OrderedBy: c.who.UserID,
		Run: run.ID, Provider: run.ProviderID, Owner: of, Units: units,
	}
}

// Budget implements meet.Counter.
func (c *counter) Budget(ctx context.Context, run meet.Run) (uint64, error) {
	h := &hold{c: c, run: run}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.takeUpTo(ctx, openUnits); err != nil {
		return 0, final(err)
	}
	c.holds.Store(run.ID, h)
	go h.keep(ctx)
	return uint64(h.units), nil //nolint:gosec // it is above 0
}

// Charge implements meet.Counter.
func (c *counter) Charge(ctx context.Context, run meet.Run, id string, units uint64) error {
	call := c.call(run, id, int(min(units, openUnits))) //nolint:gosec // it is small
	free, err := c.ledger.Begin(ctx, call)
	if h, ok := c.holds.Load(run.ID); ok && isShort(err) {
		free, err = h.(*hold).with(ctx, call)
	}
	no := (*credit.Refusal)(nil)
	switch {
	case errors.As(err, &no) && no.Code == credit.OtherContent:
		// Another pod has begun it with the units that it had heard. Those count.
	case err != nil:
		return final(err)
	case free:
		return nil // it is the customer's own computer
	}
	return c.ledger.End(ctx, id, c.who.WorkspaceID, call.Units)
}

// hold is credit that is kept for one connection.
type hold struct {
	c     *counter
	run   meet.Run
	mu    sync.Mutex
	call  string // "": there is none
	units int
	free  bool
}

// takeUpTo holds less if the credit is not enough for all, or if something else holds the rest of it.
func (h *hold) takeUpTo(ctx context.Context, units int) error {
	for {
		err := h.take(ctx, units)
		no, less := (*credit.Refusal)(nil), 0
		switch {
		case !errors.As(err, &no):
			return err
		case no.Code == credit.Insufficient && no.Needed > 0:
			less = int(no.Available * credit.Amount(units) / no.Needed)
		case no.Code == credit.TryLater:
			less = units / 2
		}
		if units = min(less, units-1); units < 1 {
			return err
		}
	}
}

func (h *hold) take(ctx context.Context, units int) error {
	id := newID()
	free, err := h.c.ledger.Begin(ctx, h.c.call(h.run, id, units))
	if err != nil {
		if !isRefusal(err) {
			go h.c.give(id) // it may have heard us
		}
		return err
	}
	h.units, h.free = units, free
	if !free {
		h.call = id
	}
	return nil
}

func (h *hold) end() {
	if h.call != "" {
		h.c.give(h.call)
		h.call = ""
	}
}

// give ends a call that brought nothing. If the ledger does not hear it, it gives the credit back by itself later.
func (c *counter) give(id string) {
	ctx, done := context.WithTimeout(context.Background(), ledgerWithin)
	defer done()
	for {
		err := c.ledger.End(ctx, id, c.who.WorkspaceID, 0)
		if err == nil || isRefusal(err) {
			return
		}
		select {
		case <-ctx.Done():
			c.log.Warn("credit that was held for a direct connection comes back later", slog.String("call", id), slog.String("error", err.Error()))
			return
		case <-time.After(inTurn):
		}
	}
}

// keep renews it until its connection to us ends.
func (h *hold) keep(ctx context.Context) {
	every := time.NewTicker(holdFor)
	defer every.Stop()
	for {
		select {
		case <-ctx.Done():
			h.mu.Lock()
			h.end()
			h.mu.Unlock()
			h.c.holds.CompareAndDelete(h.run.ID, h)
			return
		case <-every.C:
			h.mu.Lock()
			if !h.free {
				h.again()
			}
			h.mu.Unlock()
		}
	}
}

// again takes the hold anew. For a moment there is none: else the customer would need twice the credit.
func (h *hold) again() {
	h.end()
	ctx, done := context.WithTimeout(context.Background(), ledgerWithin)
	defer done()
	if err := h.takeUpTo(ctx, openUnits); err != nil {
		// The home serves on. Each call is charged by itself, and the first one that cannot be paid ends it.
		h.c.log.Warn("no credit is held for a direct connection", slog.String("run", h.run.ID), slog.String("error", err.Error()))
	}
}

// with begins a call whose credit is in the hold.
func (h *hold) with(ctx context.Context, call ai.Charge) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.end()
	free, err := h.c.ledger.Begin(ctx, call)
	h.again()
	return free, err
}

func isRefusal(err error) bool {
	no := (*credit.Refusal)(nil)
	return errors.As(err, &no)
}

// isShort says that there is not enough credit at the moment, with what is held.
func isShort(err error) bool {
	no := (*credit.Refusal)(nil)
	return errors.As(err, &no) && (no.Code == credit.Insufficient || no.Code == credit.TryLater)
}

// final makes of a refusal that stays one what meet knows.
func final(err error) error {
	no := (*credit.Refusal)(nil)
	if !errors.As(err, &no) {
		return err
	}
	switch no.Code {
	case credit.Insufficient, credit.Frozen, credit.KeyRevoked:
		return errors.Join(meet.ErrNoCredit, err)
	}
	return err
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // it never returns an error
	return hex.EncodeToString(b)
}
