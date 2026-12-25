package builds_test

import (
	"context"
	"errors"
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
	req := minutesOf(validSubmit(), builds.NoTimeLimit)
	req.APIKey, req.DemoID = "key-1", "demo-1"
	b, err := e.gateway().Submit(bg, "ws-1", person, "free", req)
	if err != nil {
		t.Fatal(err)
	}
	e.report(t, b.ID, builds.StatusRunning, 0)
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
	for i, want := range []struct{ earned, reserved int }{{6, 16}, {12, 22}, {18, 28}, {24, 34}} {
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
	want := []credittest.Part{part(1, 6), part(2, 6), part(3, 6), part(4, 6), part(0, 1)}
	if h := e.credit.Hold(id); !reflect.DeepEqual(h.Earned, want) || h.OrderedBy != buyer {
		t.Errorf("earned %+v for %q, want %+v", h.Earned, h.OrderedBy, want)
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
			if h := e.credit.Hold(id); h.EarnedMinutes < 18 {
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
	if h := e.credit.Hold(id); !reflect.DeepEqual(h.Earned, []credittest.Part{part(3, 18)}) {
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

// A phone on somebody's own Mac costs him nothing, neither while it runs nor at its end, also
// when the owner is known only then.
func TestEarn_OnHisOwnMac(t *testing.T) {
	for name, before := range map[string]bool{"known from the first slice": true, "known only at the end": false} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			away, _ := e.owned(strings.ToUpper(buyer))
			*away = !before
			const have = 100 * credittest.Price
			e.credit.Grant("ws-1", have)
			id := e.phoneOf(t, buyer)
			e.runs(t, id, 25*time.Minute)
			if h := e.credit.Hold(id); h.EarnedMinutes != 0 || h.Slice != 4 || (e.stored(t, id).Hold.Owner != "") != before {
				t.Fatalf("while it runs: %+v", h)
			}
			used := credit.Amount(0)
			if !before {
				used = 25 * credittest.Price // as far as we know then
			}
			if got := e.balance(t); got.Used != used || got.Balance != have-used {
				t.Errorf("while it runs he has %+v, want %d used", got, used)
			}
			*away = before
			e.report(t, id, builds.StatusSucceeded, 0)
			e.left(t, have)
			if h, b := e.credit.Hold(id), e.stored(t, id); h.Open || h.Charged != 0 || h.Earned != nil || b.Hold.End != builds.EndOwn || b.SettleDue != nil {
				t.Errorf("at its end: %+v, the build has %+v", h, b.Hold)
			}
		})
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

// The Mac fell silent and the phone went to another one. What the slices charged for the first
// stays, and nothing of the second is earned by the owner of the first.
func TestEarn_ASecondMac(t *testing.T) {
	const second = "0b6c1d8e-2f3a-4b5c-8d7e-9f0a1b2c3d4e"
	for name, c := range map[string]struct {
		slices, minutes int // of the first Mac; charged in all
		alarm           string
	}{
		"before a slice":        {0, 13, ""},
		"after a slice charged": {1, 6, "close_with_other_numbers "},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.owner = func(_ context.Context, mac string) (string, error) {
				return map[string]string{"mac-1": macOwner, "mac-2": second}[mac], nil
			}
			id := e.phoneOf(t, buyer)
			for range c.slices {
				e.slice(t, id)
			}
			e.disp.SetState(id, workloadclient.State{Status: "running", ProviderID: "mac-2", GivenBack: 1, StartedAt: e.clock.Now()})
			if b := e.reconcile(t, id); b.ProviderID != "mac-2" || b.GivenBack != 1 || b.Hold.Owner != "" {
				t.Fatalf("on the second Mac: %+v, %+v", b, b.Hold)
			}
			if _, q := e.goesOn(t, id, 13*time.Minute); q != (builds.Quota{}) {
				t.Fatalf("the second Mac: %+v", q)
			}
			if h := e.credit.Hold(id); h.EarnedMinutes != 6*c.slices || h.EarnedBy(second) != 0 {
				t.Fatalf("while it runs: %+v", h)
			}
			if _, err := e.gateway().UpdateStatus(bg, id, builds.StatusSucceeded, "", "mac-2", 0); err != nil {
				t.Fatal(err)
			}
			h := e.credit.Hold(id)
			if h.Open || h.ChargedMinutes != c.minutes || h.EarnedBy(macOwner) != 6*c.slices || h.EarnedBy(second) != c.minutes-6*c.slices {
				t.Errorf("at its end: %+v", h)
			}
			if a := strings.Join(e.credit.Alarms(), " "); (a == "") != (c.alarm == "") || !strings.HasPrefix(a, c.alarm) {
				t.Errorf("alarms: %q, want %q", a, c.alarm)
			}
		})
	}
}

// What the slices charged stays used when a phone waits for its second Mac, and when it ends there
// without a run: the balance does not jump up for a moment.
func TestEarn_BalanceOfATakenPhone(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	const have = 100 * credittest.Price
	e.credit.Grant("ws-1", have)
	id := e.phoneOf(t, buyer)
	e.slice(t, id)
	e.disp.SetState(id, workloadclient.State{Status: "queued", GivenBack: 1})
	e.reconcile(t, id)
	if got := e.balance(t); got.Balance != have-6*credittest.Price {
		t.Fatalf("waiting: %+v", got)
	}
	e.cancelled(t, id)
	if h := e.credit.Hold(id); h.Open || h.ChargedMinutes != 6 || h.Earned[0] != part(1, 6) {
		t.Errorf("cancelled: %+v", h)
	}
	if got, want := e.balance(t), (builds.Balance{Balance: have - 6*credittest.Price, Available: have - 6*credittest.Price}); got != want {
		t.Errorf("cancelled: %+v, want %+v", got, want)
	}
}
