package builds_test

import (
	"errors"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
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
var prices = credit.Prices{IOS: credittest.Price, Android: credittest.Price}

// The balance goes down by the price of a minute with every minute that a phone runs, not in the
// steps of the slices, and it does not jump when the phone ends.
func TestBalance_GoesDownWhileAPhoneRuns(t *testing.T) {
	e := newRestartEnv(t)
	const have = 100 * credit.Grid
	e.credit.Grant("ws-1", have)
	if got, want := e.balance(t), (builds.Balance{Balance: have, Available: have, Prices: prices}); got != want {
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
	if got, want := e.balance(t), (builds.Balance{Balance: left, Available: left, Prices: prices}); got != want {
		t.Errorf("booked: %+v, want %+v", got, want)
	}
}

func TestBalance_OfTheWorkspaceOnly(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credit.Grid)
	e.phone(t)
	e.credit.Freeze("ws-2", true)
	if got, err := e.gateway().Balance(bg, "ws-2"); err != nil || got != (builds.Balance{Frozen: true, Prices: prices}) {
		t.Errorf("another workspace: %+v, %v", got, err)
	}
	e.credit.Away(true)
	if got, err := e.gateway().Balance(bg, "ws-1"); !errors.Is(err, builds.ErrBillingUnavailable) {
		t.Errorf("without an answer: %+v, %v", got, err)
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
