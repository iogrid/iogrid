package builds_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// phone orders a phone without a time limit and lets it run on mac-1.
func (e *restartEnv) phone(t *testing.T) string {
	t.Helper()
	req := minutesOf(validSubmit(), builds.NoTimeLimit)
	req.APIKey, req.DemoID = "key-1", "demo-1"
	b := e.submitted(t, req)
	e.report(t, b.ID, builds.StatusRunning, 0)
	return b.ID
}

// goesOn lets the phone run for d, asking every five seconds as the round of the demos does.
// It returns the answers from the first one that is not "go on" on, and stops at Over.
func (e *restartEnv) goesOn(t *testing.T, id string, d time.Duration) (first, last builds.Quota) {
	t.Helper()
	for end := e.clock.Now().Add(d); e.clock.Now().Before(end); e.clock.Advance(5 * time.Second) {
		q, err := e.gateway().Renew(bg, e.stored(t, id))
		if err != nil {
			t.Fatal(err)
		}
		if first == (builds.Quota{}) {
			first = q
		}
		if last = q; q.Over {
			break
		}
	}
	return first, last
}

func (e *restartEnv) left(t *testing.T, want credit.Amount) {
	t.Helper()
	if got := e.credit.Available("ws-1"); got != want {
		t.Fatalf("%s are left, want %s", got, want)
	}
}

func (e *restartEnv) ranFor(t *testing.T, id string) time.Duration {
	t.Helper()
	return e.clock.Now().Sub(*e.stored(t, id).StartedAt)
}

// A phone that runs for three days is one hold and one charge; the credit that is left goes down
// while it runs, never more than a slice ahead of what was used.
func TestQuota_ThreeDays(t *testing.T) {
	e := newRestartEnv(t)
	const have = 5000 * credit.Grid
	e.credit.Grant("ws-1", have)
	id := e.phone(t)
	e.left(t, have-10*credittest.Price)
	for before := e.credit.Available("ws-1"); e.ranFor(t, id) < 72*time.Hour; {
		if q, _ := e.goesOn(t, id, time.Hour); q != (builds.Quota{}) {
			t.Fatalf("after %s: %+v", e.ranFor(t, id), q)
		}
		used := credit.Amount(e.ranFor(t, id)/time.Minute) * credittest.Price
		now := e.credit.Available("ws-1")
		if ahead := have - used - now; now >= before || ahead < 0 || ahead > 11*credittest.Price {
			t.Fatalf("after %s %s are left, %s ahead", e.ranFor(t, id), now, ahead)
		}
		before = now
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 72*60)
	e.left(t, have-72*60*credittest.Price)
	if n := e.credit.Calls(credittest.Extend); n < 500 || n > 900 {
		t.Errorf("%d slices in three days", n)
	}
}

// The balance is used up: whoever watches hears it minutes before, and the phone ends when its
// last paid minute is over.
func TestQuota_UsedUp(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 23*credittest.Price)
	id := e.phone(t)
	started := *e.stored(t, id).StartedAt
	first, last := e.goesOn(t, id, time.Hour)
	if want := started.Add(23 * time.Minute); first.Until == nil || !first.Until.Equal(want) || first.Over {
		t.Fatalf("the warning: %+v, want the end at %s", first, want)
	}
	if ran := e.ranFor(t, id); !last.Over || last.NoAnswer || ran != 23*time.Minute {
		t.Fatalf("after %s: %+v", ran, last)
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 23)
	e.left(t, 0)
}

// The machine needs some seconds to end it. The minute that they begin is not charged, and the
// usage page does not count it either.
func TestQuota_UsedUpEndsLater(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 23*credittest.Price)
	id := e.phone(t)
	if _, last := e.goesOn(t, id, time.Hour); !last.Over {
		t.Fatalf("after %s: %+v", e.ranFor(t, id), last)
	}
	e.clock.Advance(20 * time.Second)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 23)
	e.left(t, 0)
}

// How long before the end it is known: with a price of half a GRID and any balance above a slice.
func TestQuota_WarnedInTime(t *testing.T) {
	for minutes := 12; minutes <= 31; minutes++ {
		e := newRestartEnv(t)
		e.credit.Grant("ws-1", credit.Amount(minutes)*credittest.Price)
		id := e.phone(t)
		for {
			q, err := e.gateway().Renew(bg, e.stored(t, id))
			if err != nil || q.Over {
				t.Fatalf("%d minutes: %+v, %v without a warning", minutes, q, err)
			}
			if q.Until != nil {
				if ahead := q.Until.Sub(e.clock.Now()); ahead < 4*time.Minute || ahead > 6*time.Minute {
					t.Errorf("%d minutes: known %s ahead", minutes, ahead)
				}
				break
			}
			e.clock.Advance(5 * time.Second)
		}
	}
}

// Credit that arrives after the warning takes the warning back.
func TestQuota_PaidInTheMeantime(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 12*credittest.Price)
	id := e.phone(t)
	if q, _ := e.goesOn(t, id, 11*time.Minute); q.Until == nil {
		t.Fatalf("no warning: %+v", q)
	}
	e.credit.Grant("ws-1", 100*credittest.Price)
	if _, q := e.goesOn(t, id, time.Hour); q != (builds.Quota{}) {
		t.Fatalf("with credit again: %+v", q)
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 71)
}

// billing-svc is away for a while, or for most of a day: nobody notices, and every minute is paid.
func TestQuota_AwayForAWhile(t *testing.T) {
	for _, away := range []time.Duration{20 * time.Minute, 20 * time.Hour} {
		t.Run(away.String(), func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 2000*credittest.Price)
			id := e.phone(t)
			e.goesOn(t, id, 7*time.Minute)
			e.credit.Away(true)
			if first, last := e.goesOn(t, id, away); first != (builds.Quota{}) || last != (builds.Quota{}) {
				t.Fatalf("while billing-svc is away: %+v, then %+v", first, last)
			}
			e.credit.Away(false)
			if _, q := e.goesOn(t, id, 33*time.Minute); q != (builds.Quota{}) {
				t.Fatalf("back again: %+v", q)
			}
			e.report(t, id, builds.StatusSucceeded, 0)
			minutes := 40 + int(away/time.Minute)
			e.wantCharged(t, id, minutes)
			e.left(t, credit.Amount(2000-minutes)*credittest.Price)
		})
	}
}

// It stays away: the phone ends a day after its last paid minute, our fault and not the
// customer's, and what it ran is charged when billing-svc is back.
func TestQuota_AwayForGood(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 5000*credittest.Price)
	id := e.phone(t)
	e.credit.Away(true)
	first, last := e.goesOn(t, id, 30*time.Hour)
	if ran := e.ranFor(t, id); !last.Over || !last.NoAnswer || first != last || ran != 24*time.Hour+10*time.Minute {
		t.Fatalf("after %s: %+v, first %+v", ran, last, first)
	}
	e.report(t, id, builds.StatusCancelled, 0)
	if h := e.credit.Hold(id); !h.Open {
		t.Fatalf("closed while billing-svc is away: %+v", h)
	}
	e.credit.Away(false)
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	e.wantCharged(t, id, 24*60+10)
}

// The question or its answer is lost, or the pod dies between the answer and our store: a slice
// is still taken once.
func TestQuota_LostOnTheWay(t *testing.T) {
	lost := errors.New("connection reset")
	for name, answer := range map[string]bool{"the question": false, "the answer": true} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			const have = 1000 * credittest.Price
			e.credit.Grant("ws-1", have)
			id := e.phone(t)
			n := 0
			e.credit.Lose(func(step, _ string, done bool) error {
				if step != credittest.Extend || done != answer {
					return nil
				}
				if n++; n%3 != 0 { // two of three
					return lost
				}
				return nil
			})
			for e.ranFor(t, id) < 5*time.Hour {
				if q, _ := e.goesOn(t, id, time.Hour); q != (builds.Quota{}) {
					t.Fatalf("after %s: %+v", e.ranFor(t, id), q)
				}
				used := credit.Amount(e.ranFor(t, id)/time.Minute) * credittest.Price
				if ahead := have - used - e.credit.Available("ws-1"); ahead < 0 || ahead > 11*credittest.Price {
					t.Fatalf("%s ahead of what was used", ahead)
				}
			}
			e.report(t, id, builds.StatusSucceeded, 0)
			e.clock.Advance(2 * time.Minute)
			e.reconcile(t, id)
			e.wantCharged(t, id, 300)
		})
	}
}

// The answer to the slice before the end was lost, and the phone ran on without one: the last
// slice covers what it ran.
func TestQuota_LastSlice(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	id := e.phone(t)
	e.credit.Lose(func(step, _ string, done bool) error {
		if step == credittest.Extend && done {
			return errors.New("connection reset")
		}
		return nil
	})
	e.goesOn(t, id, 24*time.Minute)
	if b := e.stored(t, id); b.Hold.ReservedMinutes != 10 || e.credit.Hold(id).ReservedMinutes < 11 {
		t.Fatalf("we know of %d minutes, billing-svc of %d", b.Hold.ReservedMinutes, e.credit.Hold(id).ReservedMinutes)
	}
	e.credit.Lose(nil)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 24)
}

// A frozen workspace and a withdrawn key end a phone, and what it ran is charged.
func TestQuota_FrozenOrWithdrawn(t *testing.T) {
	for name, stop := range map[string]func(*restartEnv){
		"frozen":            func(e *restartEnv) { e.credit.Freeze("ws-1", true) },
		"the key withdrawn": func(e *restartEnv) { e.credit.Revoke("key-1") },
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 1000*credittest.Price)
			id := e.phone(t)
			e.goesOn(t, id, 20*time.Minute)
			stop(e)
			_, q := e.goesOn(t, id, time.Hour)
			if ran := e.ranFor(t, id); !q.Over || q.NoAnswer || ran > 31*time.Minute {
				t.Fatalf("after %s: %+v", ran, q)
			}
			minutes := int((e.ranFor(t, id) + time.Minute - 1) / time.Minute)
			e.report(t, id, builds.StatusCancelled, 0)
			e.wantCharged(t, id, minutes)
		})
	}
}

// What has no credit to renew: a phone from before, a build with a time limit, a phone that does
// not run yet or has ended.
func TestQuota_NothingToRenew(t *testing.T) {
	e := newRestartEnv(t)
	id := e.phone(t)
	e.clock.Advance(100 * time.Hour)
	run := e.stored(t, id)
	for name, change := range map[string]func(*builds.Build){
		"ordered before there was credit": func(b *builds.Build) { b.Hold = nil },
		"the hold is closed":              func(b *builds.Build) { b.Hold.Open = false },
		"a build":                         func(b *builds.Build) { b.TimeoutSecs = 3600 },
		"has not started":                 func(b *builds.Build) { b.StartedAt = nil },
		"has ended":                       func(b *builds.Build) { b.Status = builds.StatusSucceeded },
	} {
		b := *run
		h := *run.Hold
		b.Hold = &h
		change(&b)
		if q, err := e.gateway().Renew(bg, &b); err != nil || q != (builds.Quota{}) {
			t.Errorf("%s: %+v, %v", name, q, err)
		}
	}
	if n := e.credit.Calls(credittest.Extend); n != 0 {
		t.Errorf("%d questions", n)
	}
}

// Two pods ask at once during a release: one slice, not two.
func TestQuota_TwoPods(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	id := e.phone(t)
	e.clock.Advance(6 * time.Minute)
	b := e.stored(t, id)
	other := *b
	h := *b.Hold
	other.Hold = &h
	for _, b := range []*builds.Build{b, &other} {
		if q, err := e.gateway().Renew(bg, b); err != nil || q != (builds.Quota{}) {
			t.Fatalf("%+v, %v", q, err)
		}
	}
	if h := e.credit.Hold(id); h.Slice != 1 || h.ReservedMinutes != 16 || e.stored(t, id).Hold.Slice != 1 {
		t.Fatalf("billing-svc has %+v", h)
	}
	e.left(t, (1000-16)*credittest.Price)
}

// We are stopped in the middle of the question: that is no word about billing-svc.
func TestQuota_StoppedWhileItAsks(t *testing.T) {
	e := newRestartEnv(t)
	id := e.phone(t)
	e.clock.Advance(6 * time.Minute)
	ctx, stop := context.WithCancel(bg)
	e.credit.Lose(func(step, _ string, _ bool) error {
		if step == credittest.Extend {
			stop()
			return context.Canceled
		}
		return nil
	})
	if _, err := e.gateway().Renew(ctx, e.stored(t, id)); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if h := e.stored(t, id).Hold; h.NoAnswerSince != nil {
		t.Fatalf("stored %+v", h)
	}
}

// The close says whose Mac it was and who ordered. When the owner is not known yet the customer is
// charged all the same, and the same close is sent again once he is.
func TestCredit_WhomTheChargeNames(t *testing.T) {
	const owner, person = "6b0c2f3e-5a57-4b52-9b1c-0f6a1f7f0a01", "0d9a4a1e-8a3b-4f0f-9d3b-2f1f6a7c0b02"
	known := true
	e := newRestartEnv(t)
	e.owner = func(_ context.Context, mac string) (string, error) {
		if mac != "mac-1" || !known {
			return "", errors.New("providers-svc is away")
		}
		return owner, nil
	}
	run := func() string {
		b, err := e.gateway().Submit(bg, "ws-1", person, "free", validSubmit())
		if err != nil {
			t.Fatal(err)
		}
		e.report(t, b.ID, builds.StatusRunning, 0)
		e.clock.Advance(6*time.Minute + time.Second)
		e.report(t, b.ID, builds.StatusSucceeded, 0)
		return b.ID
	}
	id := run()
	e.wantCharged(t, id, 7)
	if h := e.credit.Hold(id); h.OwnerID != owner || h.OrderedBy != person {
		t.Fatalf("the charge names %q and %q", h.OwnerID, h.OrderedBy)
	}

	known = false
	id = run()
	e.clock.Advance(11 * time.Minute)
	e.reconcile(t, id)
	if h := e.credit.Hold(id); h.Open || h.ChargedMinutes != 7 || h.OwnerID != "" || h.OrderedBy != person {
		t.Fatalf("without the owner: %+v", h)
	}
	known = true
	for range 3 {
		e.clock.Advance(11 * time.Minute)
		e.reconcile(t, id)
	}
	e.wantCharged(t, id, 7)
	if h := e.credit.Hold(id); h.OwnerID != owner {
		t.Fatalf("once he is known: %+v", h)
	}
	if a := e.credit.Alarms(); slices.ContainsFunc(a, func(a string) bool { return a != "" }) {
		t.Errorf("alarms: %q", a)
	}
}

// Who builds on his own Mac pays nothing, and nobody earns from it. When it is not known in time
// whose Mac it is, he is charged like everybody else.
func TestCredit_OnHisOwnMac(t *testing.T) {
	const person = "0d9a4a1e-8a3b-4f0f-9d3b-2f1f6a7c0b02"
	e := newRestartEnv(t)
	known := true
	e.owner = func(context.Context, string) (string, error) {
		if !known {
			return "", errors.New("providers-svc is away")
		}
		return strings.ToUpper(person), nil
	}
	e.credit.Grant("ws-1", 100*credit.Grid)
	run := func() string {
		b, err := e.gateway().Submit(bg, "ws-1", person, "free", validSubmit())
		if err != nil {
			t.Fatal(err)
		}
		e.report(t, b.ID, builds.StatusRunning, 0)
		e.clock.Advance(6*time.Minute + time.Second)
		e.report(t, b.ID, builds.StatusSucceeded, 0)
		e.reconcile(t, b.ID)
		return b.ID
	}
	id := run()
	h := e.credit.Hold(id)
	if left := e.credit.Available("ws-1"); left != 100*credit.Grid || h.Open || h.Charged != 0 || h.ProviderID != "" {
		t.Errorf("%s are left after a build on his own Mac, billing-svc has %+v", left, h)
	}
	if counted := e.meter.Events(); len(counted) != 1 || counted[0].BillableMinutes != 7 {
		t.Errorf("his minutes are still counted, though not paid: %+v", counted)
	}
	known = false
	id = run()
	for range 3 {
		e.clock.Advance(11 * time.Minute)
		e.reconcile(t, id)
		known = true
	}
	e.wantCharged(t, id, 7)
}

// The program of its Mac is stopped, by an update or a restart: workloads-svc has the order in the
// queue again. No other Mac can go on with a phone, so it ends, and what it ran is paid, once.
func TestQuota_ItsMacStops(t *testing.T) {
	e := newRestartEnv(t)
	const have = 5000 * credit.Grid
	e.credit.Grant("ws-1", have)
	id := e.phone(t)
	e.goesOn(t, id, 72*time.Hour)
	e.disp.SetState(id, workloadclient.State{Status: "queued", GivenBack: 1})
	for range 3 {
		if b := e.reconcile(t, id); b.Status != builds.StatusCancelled || b.ProviderID != "mac-1" {
			t.Fatalf("the order is %s on %q", b.Status, b.ProviderID)
		}
		e.clock.Advance(2 * time.Minute)
	}
	e.wantCharged(t, id, 72*60)
	e.left(t, have-72*60*credittest.Price)
	if n := len(e.disp.Cancels()); n != 1 {
		t.Errorf("workloads-svc was told %d times that nobody needs it", n)
	}
}

// The phone ends while its slices get no answer, but the close would: it is not closed for less than
// the phone ran, it waits for the answer about the last minutes.
func TestQuota_NoAnswerAboutTheLastMinutes(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	id := e.phone(t)
	e.credit.Lose(func(step, _ string, _ bool) error {
		if step == credittest.Extend {
			return errors.New("connection refused")
		}
		return nil
	})
	e.goesOn(t, id, 14*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	if h := e.credit.Hold(id); !h.Open {
		t.Fatalf("closed with %d of 14 minutes", h.ChargedMinutes)
	}
	e.credit.Lose(nil)
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	e.wantCharged(t, id, 14)
}

// lineAway is a phone without a line from the first to the second time after its start.
func (e *restartEnv) lineAway(from, to time.Duration) {
	e.away = func(start, now time.Time) (time.Duration, error) {
		return max(0, min(to, now.Sub(start))-from), nil
	}
}

// Eighteen minutes without a line: no slice is taken for them, the credit that is left lasts so much longer,
// and at the end neither the charge nor the customer's usage has them.
func TestQuota_NothingForTheTimeWithoutALine(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 23*credittest.Price)
	id := e.phone(t)
	started := *e.stored(t, id).StartedAt
	e.lineAway(8*time.Minute+500*time.Millisecond, 26*time.Minute)
	e.goesOn(t, id, 9*time.Minute)
	atFirst := e.credit.Hold(id).Reserved
	if _, last := e.goesOn(t, id, 16*time.Minute); last.Over || last.Until != nil || last.Away != 17*time.Minute-5*time.Second {
		t.Fatalf("in the time without a line: %+v", last)
	}
	if h := e.credit.Hold(id); h.Reserved != atFirst {
		t.Errorf("a slice for the time without a line: %s, before it %s", h.Reserved, atFirst)
	}
	// What an owner reads as his balance has it neither.
	if b, err := e.gateway().Balance(bg, "ws-1"); err != nil || b.Used != 8*credittest.Price {
		t.Errorf("used: %+v, %v", b, err)
	}
	_, last := e.goesOn(t, id, 3*time.Hour)
	if want := started.Add((23 + 18) * time.Minute); !last.Over || last.NoAnswer || !last.Until.Equal(want) || last.Away != 18*time.Minute {
		t.Fatalf("the end: %+v, want it at %s", last, want)
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 23)
	e.left(t, 0)
}

// Without a line for good, while its Mac is well: an app can silence our program in its machine. Twenty minutes and a
// twentieth are free. Then it is charged again, and goes on for as long as somebody pays.
func TestQuota_WithoutALineForGood(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 170*credittest.Price)
	id := e.phone(t)
	started := *e.stored(t, id).StartedAt
	e.lineAway(3*time.Minute, 1000*time.Hour)
	if first, _ := e.goesOn(t, id, 3*time.Hour); first.Over || first.Until != nil {
		t.Fatalf("there is credit, and it is told to end: %+v", first)
	}
	if b, err := e.gateway().Balance(bg, "ws-1"); err != nil || b.Used != 151*credittest.Price { // 180 less 20 less 9
		t.Errorf("after three hours used: %s, %v", b.Used, err)
	}
	_, last := e.goesOn(t, id, 3*time.Hour)
	if want := started.Add(200 * time.Minute); !last.Over || last.NoAnswer || !last.Until.Equal(want) { // 200 less 20 less 10
		t.Fatalf("170 minutes are paid, and the end is %+v, want it at %s", last, want)
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 170)
	e.left(t, 0)
}

// The limit is for all the gaps together, and grows with the time that the phone runs.
func TestQuota_HowMuchIsFree(t *testing.T) {
	for _, c := range []struct{ ran, away, free time.Duration }{
		{30 * time.Minute, 20 * time.Minute, 20 * time.Minute},
		{30 * time.Minute, 25 * time.Minute, 21*time.Minute + 30*time.Second},
		{10 * time.Minute, 10 * time.Minute, 10 * time.Minute},
		{1000 * time.Minute, 960 * time.Minute, 70 * time.Minute},
		{1000 * time.Minute, 69 * time.Minute, 69 * time.Minute},
		{40 * 24 * time.Hour, 48 * time.Hour, 48 * time.Hour},
		{90*time.Second + 400*time.Millisecond, time.Hour, 90 * time.Second}, // never more than it ran
	} {
		t.Run(fmt.Sprintf("%s of %s", c.away, c.ran), func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 100_000*credittest.Price)
			id := e.phone(t)
			e.lineAway(0, c.away)
			e.clock.Advance(c.ran)
			if q, err := e.gateway().Renew(bg, e.stored(t, id)); err != nil || q.Over || q.Away != c.free {
				t.Errorf("%+v, %v; want %s", q, err, c.free)
			}
		})
	}
}

// silent is a phone that runs for 22 minutes and has no line for the last 21 of them. It returns what is paid for it.
func (e *restartEnv) silent(t *testing.T) int {
	t.Helper()
	id := e.phone(t)
	e.goesOn(t, id, 22*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	if h := e.credit.Hold(id); h.Open {
		t.Fatalf("still open: %+v", h)
	}
	return e.credit.Hold(id).ChargedMinutes
}

// Whoever opens a phone again and again has an hour free in a day, and not twenty minutes each time.
func TestQuota_AnHourADay(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	e.lineAway(time.Minute, 1000*time.Hour)
	for i, want := range []int{1, 1, 3, 21, 21} { // 21 and 21 are free, then the 18 that are left and a twentieth, then only that
		if paid := e.silent(t); paid != want {
			t.Errorf("phone %d: %d minutes are paid, want %d", i+1, paid, want)
		}
	}
	e.clock.Advance(24 * time.Hour)
	if paid := e.silent(t); paid != 1 {
		t.Errorf("a day later: %d minutes are paid", paid)
	}
}

// What was free for a phone stays free when others of the workspace end meanwhile: else its end would come nearer at
// once, and without a warning.
func TestQuota_OthersTakeNothingFromAPhoneThatRuns(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	id := e.phone(t)
	e.lineAway(time.Minute, 21*time.Minute)
	e.goesOn(t, id, 21*time.Minute)
	for range 4 {
		e.silent(t)
	}
	if q, err := e.gateway().Renew(bg, e.stored(t, id)); err != nil || q.Away != 20*time.Minute {
		t.Errorf("%+v, %v", q, err)
	}
}

// Without a line while billing-svc is away too: what is free needs no answer, and nothing ends before its day is over.
func TestQuota_WithoutALineAndWithoutAnAnswer(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	id := e.phone(t)
	e.goesOn(t, id, 7*time.Minute)
	e.credit.Away(true)
	e.lineAway(7*time.Minute, 9*time.Hour)
	if _, last := e.goesOn(t, id, 9*time.Hour); last.Over {
		t.Fatalf("after %s: %+v", e.ranFor(t, id), last)
	}
	e.credit.Away(false)
	e.goesOn(t, id, 4*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 504) // 551 less 20 less 27.55
}

// The number of the close is counted once. The answer to it is lost, and then the demos say another one: billing-svc
// hears the first one again, so there is no alarm about two numbers for one phone.
func TestQuota_TheTimeWithoutALineIsSaidOnce(t *testing.T) {
	for name, lost := range map[string]struct {
		done bool
		say  error
	}{"the call is lost": {false, errors.New("connection refused")}, "the answer is lost": {true, errors.New("connection reset")}} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 1000*credittest.Price)
			id := e.phone(t)
			e.lineAway(2*time.Minute, 5*time.Minute)
			e.goesOn(t, id, 12*time.Minute)
			e.credit.Lose(func(step, _ string, done bool) error {
				if step == credittest.Close && done == lost.done {
					return lost.say
				}
				return nil
			})
			e.report(t, id, builds.StatusSucceeded, 0)
			e.credit.Lose(nil)
			e.lineAway(2*time.Minute, 10*time.Minute)
			for range 3 {
				e.clock.Advance(2 * time.Minute)
				e.reconcile(t, id)
			}
			e.wantCharged(t, id, 9)
			if a := e.credit.Alarms(); len(a) != 0 {
				t.Errorf("alarms: %v", a)
			}
		})
	}
}

// While nobody can say it, nothing is charged and nothing is counted. It is asked again.
func TestQuota_NobodyKnowsTheTimeWithoutALine(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	id := e.phone(t)
	e.goesOn(t, id, 12*time.Minute)
	e.away = func(time.Time, time.Time) (time.Duration, error) { return 0, errors.New("the database is away") }
	if _, err := e.gateway().Renew(bg, e.stored(t, id)); err == nil {
		t.Error("a slice was asked for without knowing for what")
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	if h := e.credit.Hold(id); !h.Open || len(e.meter.Events()) != 0 {
		t.Fatalf("charged without knowing for what: %+v, %+v", h, e.meter.Events())
	}
	e.lineAway(0, 12*time.Hour) // it had no line at all, and not for long: the smallest charge is one minute
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	e.wantCharged(t, id, 1)
}
