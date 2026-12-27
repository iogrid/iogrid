package builds_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/shared/programprice"
)

func (e *restartEnv) balance(t *testing.T) builds.Balance {
	t.Helper()
	b, err := e.gateway().Balance(bg, "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// prices are what the stand-in of billing-svc says with each balance.
var (
	prices      = credit.Prices{IOS: credittest.Price, Android: credittest.Price}
	phonePrices = credit.Phones{LowPrice: credittest.LowPrice, GBDay: credittest.GBDay}
)

// onePhone is how long an amount is enough for one phone that never goes off: 24.2 GRID for each whole day.
func onePhone(has credit.Amount) builds.Lasting {
	const first, further = 20 * credittest.Price, (24*60 - 20) * credittest.LowPrice
	days, rest := int(has/(first+further)), has%(first+further)
	if rest < first {
		return builds.Lasting{Phone: days*24*60 + int(rest/credittest.Price)}
	}
	return builds.Lasting{Phone: days*24*60 + 20 + int((rest-first)/credittest.LowPrice)}
}

// The balance goes down by the price of a minute with every minute that a phone runs, not in the
// steps of the slices, and it does not jump when the phone ends.
func TestBalance_GoesDownWhileAPhoneRuns(t *testing.T) {
	e := newRestartEnv(t)
	const have = 100 * credit.Grid
	e.credit.Grant("ws-1", have)
	if got, want := e.balance(t), (builds.Balance{Balance: have, Available: have, Prices: prices, Phones: phonePrices, Minutes: onePhone(have)}); !reflect.DeepEqual(got, want) {
		t.Fatalf("before: %+v, want %+v", got, want)
	}
	id := e.phone(t)
	const ran = 45
	for minute := 1; minute <= ran; minute++ {
		e.goesOn(t, id, 30*time.Second)
		got := e.balance(t)
		if want := have - credit.Amount(minute)*credittest.Price; got.Balance != want || got.Available+got.Reserved != have ||
			got.Used != have-want || got.Reserved < got.Used {
			t.Fatalf("in minute %d: %+v, want %s", minute, got, want)
		}
		e.goesOn(t, id, 30*time.Second)
	}
	const left = have - ran*credittest.Price

	// Its charge is not booked yet: the close is lost.
	e.credit.Lose(func(step, _ string, done bool) error {
		if step == credittest.Close && !done {
			return errors.New("connection reset")
		}
		return nil
	})
	e.report(t, id, builds.StatusSucceeded, 0)
	if got := e.balance(t); got.Balance != left || !e.credit.Hold(id).Open {
		t.Errorf("ended, and not booked: %+v, want %s", got, left)
	}
	e.credit.Lose(nil)
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, id)
	if got, want := e.balance(t), (builds.Balance{Balance: left, Available: left, Prices: prices, Phones: phonePrices, Minutes: onePhone(left)}); !reflect.DeepEqual(got, want) {
		t.Errorf("booked: %+v, want %+v", got, want)
	}
}

func TestBalance_OfTheWorkspaceOnly(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credit.Grid)
	e.phone(t)
	e.credit.Freeze("ws-2", true)
	if got, err := e.gateway().Balance(bg, "ws-2"); err != nil || !reflect.DeepEqual(got, builds.Balance{Frozen: true, Prices: prices, Phones: phonePrices}) {
		t.Errorf("another workspace: %+v, %v", got, err)
	}
	e.credit.Away(true)
	if got, err := e.gateway().Balance(bg, "ws-1"); !errors.Is(err, builds.ErrBillingUnavailable) {
		t.Errorf("without an answer: %+v, %v", got, err)
	}
}

// The ledger has an entry for a phone or a build only when it has ended. Until then it is one of the runs, so the entries and the
// runs come to the balance at every moment.
func TestBalance_WhatRunsNow(t *testing.T) {
	e := newRestartEnv(t)
	const have = 200 * credit.Grid
	e.credit.Grant("ws-1", have)
	begun := e.clock.Now()
	first := e.phone(t)
	there := map[string]time.Time{first: begun.Add(2 * time.Minute)}
	e.shownOf = func(id string) (from, until *time.Time) {
		if at, ok := there[id]; ok && !e.clock.Now().Before(at) {
			return &at, nil
		}
		return nil, nil
	}
	if got := e.balance(t); got.Runs != nil || got.Balance != have {
		t.Errorf("while the phone starts: %+v", got)
	}
	e.clock.Advance(5 * time.Minute)
	build := e.submit(t).ID
	e.report(t, build, builds.StatusRunning, 0)
	e.phone(t) // this one is not there yet
	e.clock.Advance(90 * time.Second)

	got := e.balance(t)
	want := []builds.Run{
		{BuildID: build, Since: begun.Add(5 * time.Minute), Minutes: 2, Amount: 2 * credittest.Price},
		{BuildID: first, Phone: true, Since: begun.Add(2 * time.Minute), Minutes: 5, Amount: 5 * credittest.Price},
	}
	if !reflect.DeepEqual(got.Runs, want) || got.Used != 7*credittest.Price || got.Balance != have-got.Used {
		t.Errorf("%+v\nwant the runs %+v", got, want)
	}

	// It has ended and is not booked yet: it stands there until the ledger has its entry.
	e.credit.Away(true)
	e.report(t, build, builds.StatusSucceeded, 0)
	e.credit.Away(false)
	if got := e.balance(t); !reflect.DeepEqual(got.Runs, want) {
		t.Errorf("before it is booked: %+v", got.Runs)
	}
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, build)
	got = e.balance(t)
	if len(got.Runs) != 1 || got.Runs[0].BuildID != first || got.Balance != have-2*credittest.Price-got.Runs[0].Amount {
		t.Errorf("after it: %+v", got)
	}
}

// Somebody has closed a phone, and its order goes on until its data is saved: then it is not open any more, and the minutes that the
// credit is enough for are the same as when its order has ended. So it is with one that was closed before its first picture.
func TestBalance_APhoneThatIsOnlySaved(t *testing.T) {
	for name, seen := range map[string]bool{"after its first picture": true, "before it": false} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 100*credit.Grid)
			begun := e.clock.Now()
			var first string
			var closed *time.Time
			e.shownOf = func(id string) (from, until *time.Time) {
				if id != first {
					return &begun, nil
				}
				if seen {
					from = &begun
				}
				return from, closed
			}
			first = e.phone(t)
			other := e.phone(t)
			e.clock.Advance(5*time.Minute + 10*time.Second)
			minutes := func() string {
				said, err := json.Marshal(e.balance(t).Minutes)
				if err != nil {
					t.Fatal(err)
				}
				return string(said)
			}
			open := func() (all, ended int) {
				for _, o := range e.balance(t).Open {
					if all++; o.Ended {
						ended++
					}
				}
				return all, ended
			}
			if all, ended := open(); all != 2 || ended != 0 {
				t.Fatalf("both are open: %d, ended %d", all, ended)
			}
			closed = new(e.clock.Now())
			if all, ended := open(); all != 2 || ended != 1 {
				t.Errorf("one is only saved: %d, ended %d", all, ended)
			}
			saved := minutes()
			e.report(t, first, builds.StatusSucceeded, 0)
			e.reconcile(t, first)
			if ended := minutes(); saved != ended || !strings.Contains(ended, "open") {
				t.Errorf("while it is saved %s, after it %s", saved, ended)
			}

			first, closed = other, new(e.clock.Now())
			if m := e.balance(t).Minutes; m.Open != nil || m.Phone == 0 {
				t.Errorf("only the last one is saved: %+v", m)
			}
		})
	}
}

// The ledger has booked it while the balance was put together. Then no run is named: it would be there twice.
func TestBalance_BookedInBetween(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credit.Grid)
	id := e.phone(t)
	e.clock.Advance(90 * time.Second)
	if _, err := e.credit.Close(bg, id, "ws-1", nil); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(t); got.Runs != nil || got.Used != 0 || got.Balance != 100*credit.Grid {
		t.Errorf("%+v", got)
	}
}

// A pod of the release before has charged a slice while a phone started for more than five minutes. Then its Mac gave it back, and it
// waits for another one. What is charged is shown, although there is no begin of a machine.
func TestBalance_AnOldSliceAndNoMac(t *testing.T) {
	e := newRestartEnv(t)
	const have = 100 * credittest.Price
	e.credit.Grant("ws-1", have)
	id, _ := e.opened(t, 20*time.Minute)
	knows, begun := e.shown, e.stored(t, id).StartedAt
	e.shown = func() (from, until *time.Time) { return begun, nil } // as that pod counts
	e.passes(t, id, 5*time.Minute+10*time.Second)
	e.shown = knows
	if _, err := e.store.Update(bg, id, func(b *builds.Build) error { // as takeBack does it
		b.StartedAt, b.ProviderID, b.Status = nil, "", builds.StatusDispatched
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := e.balance(t)
	want := []builds.Run{{BuildID: id, Phone: true, Since: e.stored(t, id).SubmittedAt, Minutes: 5, Amount: 5 * credittest.Price}}
	if !reflect.DeepEqual(got.Runs, want) || got.Balance != have-5*credittest.Price {
		t.Errorf("%+v, want the runs %+v", got, want)
	}
}

// A program that stays has one hold for weeks. What its slices have charged is gone from the balance all the same.
func TestBalance_GoesDownWhileAProgramRuns(t *testing.T) {
	e := newRestartEnv(t)
	const have = 100 * credit.Grid
	e.credit.Grant("ws-1", have)
	o := credit.Order{BuildID: "run-1", WorkspaceID: "ws-1", TimeoutSecs: 600, Renewable: true, Program: &programprice.Size{CPUs: 1, MemoryMiB: 2048, Stays: true}}
	if _, err := e.credit.Reserve(bg, o); err != nil {
		t.Fatal(err)
	}
	if _, err := e.credit.Extend(bg, "run-1", "ws-1", 1, 20, &credit.Use{Minutes: 7, ProviderID: "m", OwnerID: "o", OrderedBy: "c"}); err != nil {
		t.Fatal(err)
	}
	used := 7 * credittest.ProgramPrices.Stays
	if got := e.balance(t); got.Balance != have-used || got.Used != used || got.ProgramsUsed != used || got.Available+got.Reserved != have || got.Runs != nil {
		t.Errorf("%+v, want %s used", got, used)
	}
	if _, err := e.credit.Close(bg, "run-1", "ws-1", nil); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(t); got.Balance != have-used || got.Used != 0 || got.Reserved != 0 {
		t.Errorf("after its end: %+v", got)
	}
}

// A build that waits has used nothing, and one that nobody pays for neither.
func TestBalance_WhatIsNotUsed(t *testing.T) {
	e := newRestartEnv(t)
	const have = 100 * credit.Grid
	e.credit.Grant("ws-1", have)
	e.queued(t)
	e.clock.Advance(5 * time.Minute)
	if got := e.balance(t); got.Balance != have || got.Used != 0 || got.Reserved == 0 {
		t.Errorf("a build that waits: %+v", got)
	}
}
