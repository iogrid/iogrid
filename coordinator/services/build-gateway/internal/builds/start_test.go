package builds_test

import (
	"errors"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
)

// A phone costs from its first picture until somebody ends it. The machine that starts before it and stops after it is
// free, for the customer, and so for the owner of the Mac: they count the same minutes.

// opened is a phone whose machine has just begun, and that shows its first picture after start.
func (e *restartEnv) opened(t *testing.T, start time.Duration) (id string, there time.Time) {
	t.Helper()
	e.owned(macOwner)
	id = e.phoneOf(t, buyer)
	there = e.stored(t, id).StartedAt.Add(start)
	e.shown = func() (from, until *time.Time) {
		if e.clock.Now().Before(there) {
			return nil, nil
		}
		return &there, nil
	}
	return id, there
}

// passes lets d pass to the second, asking every five seconds as the round of the demos does.
func (e *restartEnv) passes(t *testing.T, id string, d time.Duration) {
	t.Helper()
	for ; d > 0; d -= 5 * time.Second {
		if q, err := e.gateway().Renew(bg, e.stored(t, id)); err != nil || q.Over {
			t.Fatalf("%+v, %v", q, err)
		}
		e.clock.Advance(min(d, 5*time.Second))
	}
}

// closes is what happens when somebody ends the phone: its machine takes seconds to stop.
func (e *restartEnv) closes(t *testing.T, id string, stops time.Duration) {
	t.Helper()
	at := e.clock.Now()
	before := e.shown
	e.shown = func() (from, until *time.Time) { from, _ = before(); return from, &at }
	e.clock.Advance(stops)
	e.report(t, id, builds.StatusCancelled, 0)
}

// The two phones of a customer who counted himself: one ended 99 seconds after he had opened it, and he saw it for 38 of them.
func TestStart_IsFree(t *testing.T) {
	for name, c := range map[string]struct {
		start, sees, stops time.Duration
		paid               int
	}{
		"99 seconds, 38 of them seen": {61 * time.Second, 38 * time.Second, 0, 1},
		"an iPhone starts longer":     {113 * time.Second, 38 * time.Second, 0, 1},
		"the machine stops slowly":    {61 * time.Second, 59 * time.Second, 25 * time.Second, 1},
		"a begun minute":              {61 * time.Second, 61 * time.Second, 0, 2},
		"a start of ten minutes":      {10 * time.Minute, 25 * time.Minute, 0, 25},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 100*credittest.Price)
			id, _ := e.opened(t, c.start)
			e.passes(t, id, c.start-time.Second)
			if got := e.balance(t); got.Used != 0 || e.credit.Hold(id).ReservedMinutes != 10 {
				t.Errorf("while it starts: %+v, %+v", got, e.credit.Hold(id))
			}
			e.passes(t, id, time.Second+c.sees)
			if got := e.balance(t); got.Used != credittest.Price*credit.Amount(c.paid) {
				t.Errorf("before the end: %+v, want %d minutes", got, c.paid)
			}
			e.closes(t, id, c.stops)
			e.wantCharged(t, id, c.paid)
			if h := e.credit.Hold(id); h.EarnedBy(macOwner) != c.paid {
				t.Errorf("the customer pays %d minutes, and the owner of the Mac earns with %+v", c.paid, h.Earned)
			}
			if got := e.balance(t); got.Balance != credittest.Price*credit.Amount(100-c.paid) || got.Reserved != 0 {
				t.Errorf("after it: %+v", got)
			}
		})
	}
}

// Whoever ends a phone before he has seen it pays nothing, and neither does one whose phone never comes. Nobody is told of minutes.
func TestStart_NeverThere(t *testing.T) {
	for name, last := range map[string]builds.Status{"he ended it": builds.StatusCancelled, "its machine failed": builds.StatusFailed} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 10*credittest.Price) // just enough for what is held
			id, _ := e.opened(t, time.Hour)
			if _, q := e.goesOn(t, id, 14*time.Minute); q != (builds.Quota{}) {
				t.Errorf("before it is there: %+v", q)
			}
			if h := e.credit.Hold(id); h.ReservedMinutes != 10 || h.EarnedMinutes != 0 {
				t.Errorf("a slice for a phone that is not there: %+v", h)
			}
			e.report(t, id, last, 0)
			e.wantCharged(t, id, 0)
			e.left(t, 10*credittest.Price)
			if b := e.stored(t, id); b.Hold.End != builds.EndFree || b.SettleDue != nil {
				t.Errorf("%+v, due %v", b.Hold, b.SettleDue)
			}
		})
	}
}

// What is held before the phone is there lasts for its minutes: none of them is lost to the start.
func TestStart_TheCreditLastsFromThePicture(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 12*credittest.Price)
	id, there := e.opened(t, 3*time.Minute)
	first, last := e.goesOn(t, id, time.Hour)
	if want := there.Add(12 * time.Minute); first.Until == nil || !first.Until.Equal(want) || !last.Over || last.NoAnswer {
		t.Errorf("first %+v, at the end %+v, want the end at %s", first, last, want)
	}
	if ran := e.clock.Now().Sub(there); ran < 12*time.Minute || ran > 12*time.Minute+5*time.Second {
		t.Errorf("twelve minutes are paid, and he had it for %s", ran)
	}
	e.closes(t, id, 10*time.Second)
	e.wantCharged(t, id, 12)
	e.left(t, 0)
}

// The time that is paid is counted once. The answer to the first call is lost, and by then the row of the phone is gone or says
// something else: the second call says the same as the first.
func TestStart_IsSaidOnce(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id, _ := e.opened(t, time.Minute)
	e.goesOn(t, id, 9*time.Minute)
	e.credit.Lose(func(step, _ string, done bool) error {
		if step == credittest.Close && done {
			return errors.New("connection reset")
		}
		return nil
	})
	e.closes(t, id, 20*time.Second)
	e.credit.Lose(nil)
	e.shown = func() (from, until *time.Time) { return nil, nil }
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	e.wantCharged(t, id, 8)
	if a := e.credit.Alarms(); len(a) != 0 {
		t.Errorf("alarms: %v", a)
	}
}

// A pod of the release before counted this one from the begin of its machine, and stored only the time without a line. Its
// number is said again.
func TestStart_CountedByAnOlderPod(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id, _ := e.opened(t, 2*time.Minute)
	e.passes(t, id, 9*time.Minute)
	knows, begun := e.shown, e.stored(t, id).StartedAt
	e.shown = func() (from, until *time.Time) { return begun, nil } // as that pod counts
	e.credit.Away(true)
	e.report(t, id, builds.StatusCancelled, 0)
	e.shown = knows
	if _, err := e.store.Update(bg, id, func(b *builds.Build) error {
		b.Hold.CountsFrom, b.Hold.CountsUntil = nil, nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.credit.Away(false)
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	e.wantCharged(t, id, 9)
}

// A phone is open while the release of before gives way to this one. The slices of the older pod counted its start, and what
// they have charged stays charged, for the owner of the Mac too. Nothing comes on top, and nobody is woken up.
func TestStart_SlicesOfAnOlderPod(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id, _ := e.opened(t, 4*time.Minute)
	knows, begun := e.shown, e.stored(t, id).StartedAt
	e.shown = func() (from, until *time.Time) { return begun, nil } // as that pod counts
	e.passes(t, id, 5*time.Minute+10*time.Second)
	charged := e.credit.Hold(id).EarnedMinutes
	if charged != 5 {
		t.Fatalf("the older pod has charged %d minutes", charged)
	}
	e.shown = knows
	e.passes(t, id, 30*time.Second)
	if got := e.balance(t); got.Used != credittest.Price*credit.Amount(charged) {
		t.Errorf("in its second minute, with %d charged: %+v", charged, got)
	}
	e.closes(t, id, 0)
	h := e.credit.Hold(id)
	if h.Open || h.ChargedMinutes != charged || h.EarnedBy(macOwner) != charged || len(e.credit.Alarms()) != 0 || e.stored(t, id).SettleDue != nil {
		t.Errorf("%+v, alarms %v, want %d minutes", h, e.credit.Alarms(), charged)
	}
}

// A build works from the first second of its machine, and pays from there.
func TestStart_NotOfABuild(t *testing.T) {
	e := newRestartEnv(t)
	e.shown = func() (from, until *time.Time) { t.Error("asked about a build"); return nil, nil }
	b := e.finished(t)
	e.wantCharged(t, b.ID, 7)
}
