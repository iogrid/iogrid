package builds_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

const (
	macOwner = "6b0c2f3e-5a57-4b52-9b1c-0f6a1f7f0a01"
	buyer    = "0d9a4a1e-8a3b-4f0f-9d3b-2f1f6a7c0b02"
)

// owned lets every Mac belong to owner and counts how often that was asked. While away is true
// providers-svc does not answer.
func (e *restartEnv) owned(owner string) (away *bool, asked *int) {
	away, asked = new(bool), new(int)
	e.owner = func(context.Context, string) (string, error) {
		*asked++
		if *away {
			return "", errors.New("providers-svc is away")
		}
		return owner, nil
	}
	return away, asked
}

func part(slice, minutes int) credittest.Part {
	return credittest.Part{Slice: slice, Minutes: minutes, OwnerID: macOwner}
}

// phoneOf is phone for a person.
func (e *restartEnv) phoneOf(t *testing.T, person string) string {
	t.Helper()
	id := e.orderOf(t, person)
	e.report(t, id, builds.StatusRunning, 0)
	return id
}

func (e *restartEnv) orderOf(t *testing.T, person string) string {
	t.Helper()
	req := minutesOf(validSubmit(), builds.NoTimeLimit)
	req.APIKey, req.DemoID = "key-1", "demo-1"
	b, err := e.gateway().Submit(bg, "ws-1", person, "free", req)
	if err != nil {
		t.Fatal(err)
	}
	return b.ID
}

// slice lets the phone run until its next slice is stored.
func (e *restartEnv) slice(t *testing.T, id string) {
	t.Helper()
	for was := e.stored(t, id).Hold.Slice; e.stored(t, id).Hold.Slice == was; {
		if _, q := e.goesOn(t, id, 5*time.Second); q.Over {
			t.Fatalf("over after %s", e.ranFor(t, id))
		}
	}
}

func (e *restartEnv) runs(t *testing.T, id string, until time.Duration) {
	t.Helper()
	e.goesOn(t, id, until-e.ranFor(t, id))
}

// The owner of the Mac earns with every slice what was used until then, and at the end the rest:
// 25 minutes and not one more. The customer pays what one charge at the end takes.
func TestEarn_WhileThePhoneRuns(t *testing.T) {
	e := newRestartEnv(t)
	_, asked := e.owned(macOwner)
	const have = 100 * credittest.Price
	e.credit.Grant("ws-1", have)
	id := e.phoneOf(t, buyer)
	for i, want := range []struct{ earned, reserved int }{{5, 16}, {11, 22}, {17, 28}, {23, 34}} {
		e.slice(t, id)
		h, b := e.credit.Hold(id), e.stored(t, id)
		if h.EarnedBy(macOwner) != want.earned || h.EarnedMinutes != want.earned || b.Hold.Hold != h.Hold || b.Hold.Owner != macOwner {
			t.Fatalf("slice %d: billing-svc has %+v, the build %+v, want %d minutes", i+1, h, b.Hold, want.earned)
		}
		e.left(t, have-credit.Amount(want.reserved)*credittest.Price)
	}
	if *asked != 1 {
		t.Errorf("asked %d times whose Mac it is", *asked)
	}
	e.runs(t, id, 25*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 25)
	e.left(t, have-25*credittest.Price)
	want := []credittest.Part{part(1, 5), part(2, 6), part(3, 6), part(4, 6), part(0, 2)}
	if h := e.credit.Hold(id); !reflect.DeepEqual(h.Earned, want) || h.OrderedBy != buyer {
		t.Errorf("earned %+v for %q, want %+v", h.Earned, h.OrderedBy, want)
	}
}

// Ten minutes without a line: the slices come so much later, and nobody pays them or earns them.
func TestEarn_NotForTheTimeWithoutALine(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id := e.phoneOf(t, buyer)
	e.lineAway(2*time.Minute, 12*time.Minute)
	for i, want := range []struct{ earned, reserved int }{{5, 16}, {11, 22}} {
		e.slice(t, id)
		if h := e.credit.Hold(id); h.EarnedMinutes != want.earned || h.ReservedMinutes != want.reserved {
			t.Fatalf("slice %d after %s: %+v, want %+v", i+1, e.ranFor(t, id), h, want)
		}
	}
	e.runs(t, id, 25*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 15)
	if h := e.credit.Hold(id); h.EarnedBy(macOwner) != 15 {
		t.Errorf("earned %+v", h.Earned)
	}
}

// On his own Mac it costs nothing, and the limit that he has set for his link needs to know it all the same: also while
// his credit could not be given back yet.
func TestEarn_OnHisOwnMacWithoutALine(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(buyer)
	id := e.phoneOf(t, buyer)
	e.lineAway(2*time.Minute, 10*time.Minute)
	for _, away := range []bool{true, false} {
		e.credit.Away(away)
		if _, last := e.goesOn(t, id, 30*time.Minute); last != (builds.Quota{Away: 8 * time.Minute}) {
			t.Errorf("billing-svc away: %v, %+v", away, last)
		}
	}
}

// A phone stops seconds before a slice is taken, and its Mac says so only afterwards. It pays what
// one charge at the end would have taken.
func TestEarn_StoppedJustBeforeASlice(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	id := e.phoneOf(t, buyer)
	e.slice(t, id)
	e.slice(t, id)
	stopped := e.stored(t, id).StartedAt.Add(11*time.Minute - 2*time.Second)
	if late := e.clock.Now().Sub(stopped); late <= 0 || late > 15*time.Second {
		t.Fatalf("the slice was taken %s after the phone stopped", late)
	}
	e.disp.SetState(id, workloadclient.State{Status: "succeeded", ProviderID: "mac-1", FinishedAt: stopped})
	e.reconcile(t, id)
	e.wantCharged(t, id, 11)
	if h := e.credit.Hold(id); h.EarnedBy(macOwner) != 11 {
		t.Errorf("earned %+v", h.Earned)
	}
}

// Two of three questions, or answers, are lost, and each time another pod goes on: every minute is
// earned once.
func TestEarn_LostOnTheWay(t *testing.T) {
	for name, answer := range map[string]bool{"the question": false, "the answer": true} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.owned(macOwner)
			e.credit.Grant("ws-1", 100*credittest.Price)
			id := e.phoneOf(t, buyer)
			n := 0
			e.credit.Lose(func(step, _ string, done bool) error {
				if step == credittest.Extend && done == answer {
					if n++; n%3 != 0 {
						return errors.New("connection reset")
					}
				}
				return nil
			})
			for minute := 1; minute <= 25; minute++ {
				e.runs(t, id, time.Duration(minute)*time.Minute)
				if h := e.credit.Hold(id); h.EarnedBy(macOwner) != h.EarnedMinutes || h.EarnedMinutes > minute {
					t.Fatalf("in minute %d: %+v", minute, h)
				}
			}
			if h := e.credit.Hold(id); h.EarnedMinutes < 17 {
				t.Errorf("after 25 minutes only %d are earned", h.EarnedMinutes)
			}
			e.credit.Lose(nil)
			e.report(t, id, builds.StatusSucceeded, 0)
			e.wantCharged(t, id, 25)
			if h := e.credit.Hold(id); h.EarnedBy(macOwner) != 25 {
				t.Errorf("earned %+v", h.Earned)
			}
		})
	}
}

// Nobody can say whose Mac it is at the first two slices: the phone goes on, and the third one
// carries everything.
func TestEarn_OwnerNotKnownAtFirst(t *testing.T) {
	e := newRestartEnv(t)
	away, _ := e.owned(macOwner)
	*away = true
	id := e.phoneOf(t, buyer)
	e.slice(t, id)
	e.slice(t, id)
	if h := e.credit.Hold(id); h.EarnedMinutes != 0 || h.ReservedMinutes != 22 || e.stored(t, id).Hold.Owner != "" {
		t.Fatalf("without the owner: %+v", h)
	}
	*away = false
	e.slice(t, id)
	if h := e.credit.Hold(id); !reflect.DeepEqual(h.Earned, []credittest.Part{part(3, 17)}) {
		t.Fatalf("once he is known: %+v", h.Earned)
	}
	*away = true // his name was kept
	e.slice(t, id)
	e.runs(t, id, 25*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 25)
	if h := e.credit.Hold(id); h.EarnedBy(macOwner) != 25 {
		t.Errorf("earned %+v", h.Earned)
	}
}

// A phone on somebody's own Mac costs him nothing and holds none of his credit, so however long it
// runs, it never ends for the lack of it.
func TestEarn_OnHisOwnMac(t *testing.T) {
	for name, c := range map[string]struct {
		noOwner, noBilling time.Duration // how long nobody says whose Mac it is, and then billing-svc is away
		slices             int
	}{
		"known from the first slice": {},
		"known later":                {noOwner: 15 * time.Minute, slices: 2},
		"billing-svc is away":        {noBilling: 30 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			away, _ := e.owned(strings.ToUpper(buyer))
			const have = 30 * credittest.Price
			e.credit.Grant("ws-1", have)
			id := e.phoneOf(t, buyer)
			goesOn := func(d time.Duration) {
				t.Helper()
				if first, _ := e.goesOn(t, id, d); first != (builds.Quota{}) {
					t.Fatalf("after %s: %+v", e.ranFor(t, id), first)
				}
			}
			*away = true
			goesOn(c.noOwner)
			*away = false
			e.credit.Away(true)
			before := e.credit.Calls(credittest.Close)
			goesOn(c.noBilling)
			if n := time.Duration(e.credit.Calls(credittest.Close) - before); n > c.noBilling/(10*time.Second) {
				t.Errorf("%d tries to give it back in %s", n, c.noBilling)
			}
			e.credit.Away(false)
			if got := e.balance(t); c.noBilling != 0 && (got.Balance != have || got.Used != 0 || got.Reserved == 0) {
				t.Errorf("before it is given back he has %+v", got)
			}
			goesOn(24 * time.Hour)

			h, b := e.credit.Hold(id), e.stored(t, id)
			if h.Open || h.Charged != 0 || h.Earned != nil || h.Slice != c.slices || b.Hold.Open || b.Hold.End != "" {
				t.Errorf("while it runs: %+v, the build has %+v", h, b.Hold)
			}
			if got, want := e.balance(t), (builds.Balance{Balance: have, Available: have, Prices: prices, Phones: phonePrices, Minutes: onePhone(have),
				Open: []builds.OpenPhone{{BuildID: id, Free: true}}}); !reflect.DeepEqual(got, want) {
				t.Errorf("while it runs he has %+v, want %+v", got, want)
			}
			e.report(t, id, builds.StatusSucceeded, 0)
			e.left(t, have)
			if b = e.stored(t, id); b.Hold.End != builds.EndOwn || b.SettleDue != nil {
				t.Errorf("at its end the build has %+v, due %v", b.Hold, b.SettleDue)
			}
		})
	}
}

// Nobody says whose Mac it is while the phone runs, so it holds credit like any other. The end
// finds out, and everything comes back.
func TestEarn_OnHisOwnMacAsTheEndFindsOut(t *testing.T) {
	e := newRestartEnv(t)
	away, _ := e.owned(buyer)
	*away = true
	const have = 100 * credittest.Price
	e.credit.Grant("ws-1", have)
	id := e.phoneOf(t, buyer)
	e.runs(t, id, 25*time.Minute)
	if h := e.credit.Hold(id); h.EarnedMinutes != 0 || h.Slice != 4 || e.stored(t, id).Hold.Owner != "" {
		t.Fatalf("while it runs: %+v", h)
	}
	if got := e.balance(t); got.Used != 25*credittest.Price || got.Balance != have-got.Used {
		t.Errorf("while it runs he has %+v", got)
	}
	*away = false
	e.report(t, id, builds.StatusSucceeded, 0)
	e.left(t, have)
	if h, b := e.credit.Hold(id), e.stored(t, id); h.Open || h.Charged != 0 || h.Earned != nil || b.Hold.End != builds.EndOwn || b.SettleDue != nil {
		t.Errorf("at its end: %+v, the build has %+v", h, b.Hold)
	}
}

// A Mac that nobody owns any more: nobody earns, and the question is asked once.
func TestEarn_NobodyToPay(t *testing.T) {
	e := newRestartEnv(t)
	_, asked := e.owned("")
	id := e.phoneOf(t, buyer)
	e.runs(t, id, 25*time.Minute)
	if h := e.credit.Hold(id); h.EarnedMinutes != 0 || h.Slice != 4 || *asked != 1 {
		t.Fatalf("while it runs: %+v, asked %d times", h, *asked)
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 25)
}

// The first Mac gave the phone back before it ran there. Its minutes belong to the second one.
func TestEarn_ASecondMac(t *testing.T) {
	const second = "0b6c1d8e-2f3a-4b5c-8d7e-9f0a1b2c3d4e"
	e := newRestartEnv(t)
	e.owner = func(_ context.Context, mac string) (string, error) {
		return map[string]string{"mac-1": macOwner, "mac-2": second}[mac], nil
	}
	id := e.orderOf(t, buyer)
	e.disp.SetState(id, workloadclient.State{Status: "running", ProviderID: "mac-2", GivenBack: 1, StartedAt: e.clock.Now()})
	if b := e.reconcile(t, id); b.ProviderID != "mac-2" || b.GivenBack != 1 || b.StartedAt == nil {
		t.Fatalf("on the second Mac: %+v", b)
	}
	e.runs(t, id, 13*time.Minute)
	if h := e.credit.Hold(id); h.EarnedMinutes != 11 || h.EarnedBy(second) != 11 {
		t.Fatalf("while it runs: %+v", h)
	}
	if _, err := e.gateway().UpdateStatus(bg, id, builds.StatusSucceeded, "", "mac-2", 0); err != nil {
		t.Fatal(err)
	}
	if h := e.credit.Hold(id); h.Open || h.ChargedMinutes != 13 || h.EarnedBy(second) != 13 {
		t.Errorf("at its end: %+v", h)
	}
	if a := e.credit.Alarms(); len(a) != 0 {
		t.Errorf("alarms: %q", a)
	}
}

// Nothing is heard of the Mac any more. The minutes since the last slice are free; what the slices
// charged stays, also in the balance that is shown before the hold is closed.
func TestEarn_ItsMacIsGone(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	const have, left = 100 * credittest.Price, 95 * credittest.Price
	e.credit.Grant("ws-1", have)
	id := e.phoneOf(t, buyer)
	e.slice(t, id)
	e.goesOn(t, id, 3*time.Minute)
	e.credit.Lose(func(step, _ string, _ bool) error {
		if step == credittest.Close {
			return errors.New("connection reset")
		}
		return nil
	})
	e.disp.SetState(id, workloadclient.State{Status: "failed", ExitCode: -1, Abandoned: true})
	e.reconcile(t, id)
	if got := e.balance(t); got.Balance != left || got.Used != have-left || e.stored(t, id).Hold.End != builds.EndFree {
		t.Errorf("before the hold is closed he has %+v", got)
	}
	e.credit.Lose(nil)
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	if got, want := e.balance(t), (builds.Balance{Balance: left, Available: left, Prices: prices, Phones: phonePrices, Minutes: onePhone(left)}); !reflect.DeepEqual(got, want) {
		t.Errorf("he has %+v, want %+v", got, want)
	}
	if h := e.credit.Hold(id); h.Open || !reflect.DeepEqual(h.Earned, []credittest.Part{part(1, 5)}) {
		t.Errorf("at its end: %+v", h)
	}
}

// The Mac of a phone stops: that is its end. What the slices charged stays, and the minutes since
// then are charged as well.
func TestEarn_ItsMacStops(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	const have = 100 * credittest.Price
	e.credit.Grant("ws-1", have)
	id := e.phoneOf(t, buyer)
	e.slice(t, id)
	e.goesOn(t, id, 3*time.Minute)
	e.disp.SetState(id, workloadclient.State{Status: "queued", GivenBack: 1})
	if b := e.reconcile(t, id); b.Status != builds.StatusCancelled {
		t.Fatalf("it is %s", b.Status)
	}
	if h := e.credit.Hold(id); h.Open || !reflect.DeepEqual(h.Earned, []credittest.Part{part(1, 5), part(0, 4)}) {
		t.Errorf("at its end: %+v", h)
	}
	const left = have - 9*credittest.Price
	if got, want := e.balance(t), (builds.Balance{Balance: left, Available: left, Prices: prices, Phones: phonePrices, Minutes: onePhone(left)}); !reflect.DeepEqual(got, want) {
		t.Errorf("he has %+v, want %+v", got, want)
	}
}

// macSays is what workloads-svc knows of the running phone when its Mac was last heard of so long after its begin.
func (e *restartEnv) macSays(t *testing.T, id string, last time.Duration) workloadclient.State {
	t.Helper()
	start := *e.stored(t, id).StartedAt
	st := workloadclient.State{Status: "running", StartedAt: start, LastSeen: start.Add(last)}
	e.disp.SetState(id, st)
	return st
}

// The program of the Mac hangs, and after a while the customer ends the phone himself. He pays until the last sign of
// life, as an end does, and the slices before it have not charged more than that.
func TestEarn_ItsMacIsSilentUntilHeEndsIt(t *testing.T) {
	for _, c := range []struct {
		last, end time.Duration
		slices    int // that were taken until the end
		charged   int
		want      []credittest.Part
	}{
		{6 * time.Minute, 12 * time.Minute, 2, 6, []credittest.Part{part(1, 5), part(2, 1)}},
		{6 * time.Minute, 18 * time.Minute, 3, 6, []credittest.Part{part(1, 5), part(2, 1)}},
		{10 * time.Minute, 24 * time.Minute, 4, 10, []credittest.Part{part(1, 5), part(2, 5)}},
		{6*time.Minute + time.Second, 18 * time.Minute, 3, 7, []credittest.Part{part(1, 5), part(2, 1), part(0, 1)}},
	} {
		t.Run(fmt.Sprintf("%s of %s", c.last, c.end), func(t *testing.T) {
			e := newRestartEnv(t)
			e.owned(macOwner)
			const have = 100 * credittest.Price
			e.credit.Grant("ws-1", have)
			id := e.phoneOf(t, buyer)
			e.slice(t, id)
			st := e.macSays(t, id, c.last)
			e.runs(t, id, c.end)
			if h := e.credit.Hold(id); h.Slice != c.slices || h.EarnedMinutes > int(c.last/time.Minute) {
				t.Fatalf("while it runs: %+v", h)
			}
			st.Status, st.FinishedAt = "cancelled", st.LastSeen
			e.disp.SetState(id, st)
			for range 2 { // told twice, it counts once
				e.reconcile(t, id)
			}
			e.wantCharged(t, id, c.charged)
			e.left(t, have-credit.Amount(c.charged)*credittest.Price)
			if h := e.credit.Hold(id); !reflect.DeepEqual(h.Earned, c.want) {
				t.Errorf("earned %+v, want %+v", h.Earned, c.want)
			}
		})
	}
}

// A Mac that is silent for good: workloads-svc takes the order from it, and the phone ends at its last sign of life. That
// is so also when another Mac has the order before we look, and when a slice comes between the two.
func TestEarn_ItsMacIsSilentForGood(t *testing.T) {
	const last = 6*time.Minute + 30*time.Second
	for name, c := range map[string]struct {
		next  workloadclient.State
		slice bool
	}{
		"it waits again":                  {next: workloadclient.State{Status: "queued"}},
		"another Mac has it":              {next: workloadclient.State{Status: "dispatched"}},
		"another Mac runs it":             {next: workloadclient.State{Status: "running", ProviderID: "mac-2"}},
		"a slice before we hear of it":    {next: workloadclient.State{Status: "queued"}, slice: true},
		"a slice while the other runs it": {next: workloadclient.State{Status: "running", ProviderID: "mac-2"}, slice: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.owned(macOwner)
			const have = 100 * credittest.Price
			e.credit.Grant("ws-1", have)
			id := e.phoneOf(t, buyer)
			left := e.macSays(t, id, last).LastSeen
			e.slice(t, id)
			e.runs(t, id, 16*time.Minute+30*time.Second)
			c.next.GivenBack, c.next.LeftAt = 1, left
			if c.next.Status == "running" {
				c.next.StartedAt, c.next.LastSeen = e.clock.Now(), e.clock.Now()
			}
			e.disp.SetState(id, c.next)
			if c.slice {
				e.slice(t, id)
			}
			for range 2 {
				if b := e.reconcile(t, id); b.Status != builds.StatusCancelled || !b.FinishedAt.Equal(left) || b.ProviderID != "mac-1" {
					t.Fatalf("it is %s on %q since %s, want the last sign of life, %s", b.Status, b.ProviderID, b.FinishedAt, left)
				}
			}
			e.wantCharged(t, id, 7)
			e.left(t, have-7*credittest.Price)
			if h := e.credit.Hold(id); !reflect.DeepEqual(h.Earned, []credittest.Part{part(1, 5), part(2, 1), part(0, 1)}) {
				t.Errorf("earned %+v", h.Earned)
			}
		})
	}
}

// A Mac that comes back ran the phone all the time: the next slice carries the minutes that the one before left out.
func TestEarn_ItsMacIsSilentAndComesBack(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	const have = 100 * credittest.Price
	e.credit.Grant("ws-1", have)
	id := e.phoneOf(t, buyer)
	e.slice(t, id)
	e.macSays(t, id, 6*time.Minute)
	e.slice(t, id)
	if h := e.credit.Hold(id); h.EarnedMinutes != 6 || h.ReservedMinutes != 22 {
		t.Fatalf("while it is silent: %+v", h)
	}
	e.macSays(t, id, 17*time.Minute)
	e.slice(t, id)
	e.macSays(t, id, 5*time.Minute) // an answer that is older than the last one takes nothing back
	e.slice(t, id)
	e.runs(t, id, 25*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 25)
	e.left(t, have-25*credittest.Price)
	if h := e.credit.Hold(id); !reflect.DeepEqual(h.Earned, []credittest.Part{part(1, 5), part(2, 1), part(3, 11), part(0, 8)}) {
		t.Errorf("earned %+v", h.Earned)
	}
}

// Nobody says when the Mac was last heard of: a slice counts until now, and no phone stops for that.
func TestEarn_NobodySaysWhenItsMacWasLastHeardOf(t *testing.T) {
	for name, prepare := range map[string]func(e *restartEnv, id string){
		"workloads-svc is older": func(e *restartEnv, id string) { e.disp.SetState(id, workloadclient.State{Status: "running"}) },
		"workloads-svc is away":  func(e *restartEnv, _ string) { e.disp.FailLookups(errors.New("connection refused")) },
		"its clock is ahead": func(e *restartEnv, id string) {
			e.disp.SetState(id, workloadclient.State{Status: "running", LastSeen: e.clock.Now().Add(time.Hour)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.owned(macOwner)
			e.credit.Grant("ws-1", 100*credittest.Price)
			id := e.phoneOf(t, buyer)
			prepare(e, id)
			for _, want := range []int{5, 11, 17} {
				e.slice(t, id)
				if h := e.credit.Hold(id); h.EarnedMinutes != want {
					t.Fatalf("%+v, want %d minutes", h, want)
				}
			}
		})
	}
}

// What an end charges is never taken back. So the phone of a Mac that is gone does not end as long as nobody can say when
// that one was last heard of: the file of the next Mac is refused, and it ends right as soon as there is an answer.
func TestEarn_NoEndWithoutTheLastSignOfLife(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id := e.phoneOf(t, buyer)
	e.slice(t, id)
	left := e.macSays(t, id, 6*time.Minute).LastSeen
	e.runs(t, id, 20*time.Minute)
	e.disp.FailLookups(errors.New("connection refused"))
	if err := e.result(id, "a.txt", "of the next one", 1); err == nil || e.stored(t, id).Status != builds.StatusRunning {
		t.Fatalf("%v, and it is %s", err, e.stored(t, id).Status)
	}
	e.disp.FailLookups(nil)
	e.disp.SetState(id, workloadclient.State{Status: "dispatched", GivenBack: 1, LeftAt: left})
	if err := e.result(id, "a.txt", "of the next one", 1); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("a file for a phone that has ended: %v", err)
	}
	e.wantCharged(t, id, 6)
}

// The phone on somebody's own Mac ends while its first slice still asks whose Mac it is, and at
// that moment the end gets no answer to the same question. The slice stores the owner on a phone
// that has ended, and the end still takes nothing.
func TestEarn_OnHisOwnMacEndsWhileASliceAsks(t *testing.T) {
	for name, lost := range map[string]bool{"billing-svc answers": false, "the first close is lost": true} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			var id string
			asked := 0
			e.owner = func(context.Context, string) (string, error) {
				switch asked++; asked {
				case 1: // the slice
					e.report(t, id, builds.StatusSucceeded, 0)
					return buyer, nil
				case 2: // its end
					return "", errors.New("providers-svc is away")
				}
				return buyer, nil
			}
			const have = 100 * credittest.Price
			e.credit.Grant("ws-1", have)
			id = e.phoneOf(t, buyer)
			e.clock.Advance(6 * time.Minute)
			if lost {
				n := 0
				e.credit.Lose(func(step, _ string, done bool) error {
					if step == credittest.Close && done {
						if n++; n == 1 {
							return errors.New("connection reset")
						}
					}
					return nil
				})
			}
			if _, err := e.gateway().Renew(bg, e.stored(t, id)); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				e.clock.Advance(2 * time.Minute)
				e.reconcile(t, id)
			}
			b, h := e.stored(t, id), e.credit.Hold(id)
			if h.Open || h.Charged != 0 || h.Earned != nil || b.Hold.End != builds.EndOwn || b.SettleDue != nil || len(e.credit.Alarms()) != 0 {
				t.Errorf("%+v, the build %+v, due %v, alarms %q", h, b.Hold, b.SettleDue, e.credit.Alarms())
			}
			e.left(t, have)
		})
	}
}

// A phone waits for its Mac before it begins: the wait is never charged, by no slice.
func TestEarn_NotForTheWait(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	id := e.orderOf(t, buyer)
	e.clock.Advance(40 * time.Minute)
	e.report(t, id, builds.StatusRunning, 0)
	e.runs(t, id, 13*time.Minute)
	if h := e.credit.Hold(id); h.EarnedMinutes != 11 {
		t.Errorf("after 13 minutes: %+v", h)
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantCharged(t, id, 13)
}
