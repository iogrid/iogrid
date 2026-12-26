package builds_test

import (
	"errors"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

// myPhone opens a phone of "My phones", for whom only the first 20 minutes of a day have the full price.
func (e *restartEnv) myPhone(t *testing.T, person, phone string) string {
	t.Helper()
	req := minutesOf(validSubmit(), builds.NoTimeLimit)
	req.APIKey, req.DemoID, req.PhoneID = "key-1", "demo-1", phone
	b, err := e.gateway().Submit(bg, "ws-1", person, "free", req)
	if err != nil {
		t.Fatal(err)
	}
	e.report(t, b.ID, builds.StatusRunning, 0)
	return b.ID
}

func (e *restartEnv) ended(t *testing.T, id string, full, low int) {
	t.Helper()
	e.report(t, id, builds.StatusSucceeded, 0)
	e.wantPaid(t, id, full, low)
}

// wantPaid checks that a phone was charged once, so many minutes at each price.
func (e *restartEnv) wantPaid(t *testing.T, id string, full, low int) {
	t.Helper()
	h, b := e.credit.Hold(id), e.stored(t, id)
	if h.Open || h.Changes != 2 || h.ChargedMinutes != full+low || h.ChargedLow != low || h.Charged != twoPrices(full, low) {
		t.Fatalf("billing-svc has %+v, want %d minutes at the full price and %d at the low one", h, full, low)
	}
	if b.Hold.Open || b.Hold.Hold != h.Hold {
		t.Fatalf("the phone has %+v, billing-svc %+v", b.Hold, h.Hold)
	}
}

func twoPrices(full, low int) credit.Amount {
	return credit.Amount(full)*credittest.Price + credit.Amount(low)*credittest.LowPrice
}

// A phone that runs for its whole day costs 24.2 GRID. The customer's balance goes down with every
// minute by what that minute costs, and nothing jumps at the end. The owner of the Mac reads the same sum,
// but for the last minutes of a day: there those of the next one that are held already count first (Hold.Charge).
func TestPhonePrice_AWholeDay(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	const have = 100 * credit.Grid
	e.credit.Grant("ws-1", have)
	id := e.myPhone(t, buyer, "phone-1")
	for minute := 1; minute <= 24*60; minute++ {
		if q, _ := e.goesOn(t, id, 30*time.Second); q != (builds.Quota{}) {
			t.Fatalf("in minute %d: %+v", minute, q)
		}
		want := twoPrices(min(minute, 20), max(minute-20, 0))
		got := e.balance(t)
		if got.Used != want || got.Balance != have-want || got.Available+got.Reserved != have {
			t.Fatalf("in minute %d: %+v, want %s used", minute, got, want)
		}
		// At the full price 11 minutes ahead are 5.5 GRID, at the low one 0.11. Shortly before its end the first minutes of the
		// next day are among them.
		if ahead := got.Reserved - got.Used; ahead < 0 || ahead > 11*credittest.Price || minute > 20 && minute < 24*60-11 && ahead > 11*credittest.LowPrice {
			t.Fatalf("in minute %d: %s held ahead", minute, ahead)
		}
		r := e.runningOn(t, macOwner, "mac-1")
		if len(r) != 1 || r[0].Minutes != minute || r[0].Charged < want || r[0].Charged > want+11*credittest.Price ||
			minute < 24*60-11 && r[0].Charged != want {
			t.Fatalf("in minute %d the owner reads %+v, want %s", minute, r, want)
		}
		e.goesOn(t, id, 30*time.Second)
	}
	e.ended(t, id, 20, 24*60-20)
	if want := credit.Amount(242 * credit.Grid / 10); have-e.credit.Available("ws-1") != want {
		t.Errorf("%s are left, want %s less than %s", e.credit.Available("ws-1"), want, credit.Amount(have))
	}
	if h := e.credit.Hold(id); h.EarnedBy(macOwner) != 24*60 {
		t.Errorf("its Mac's owner earns with %d minutes", h.EarnedBy(macOwner))
	}
}

// Its day counts for the phone, over all its openings. Another phone has its own.
func TestPhonePrice_TwiceInADay(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credit.Grid)
	first := e.myPhone(t, buyer, "phone-1")
	e.goesOn(t, first, 15*time.Minute)
	e.ended(t, first, 15, 0)

	e.clock.Advance(time.Hour)
	second := e.myPhone(t, buyer, "phone-1")
	e.goesOn(t, second, 15*time.Minute)
	e.ended(t, second, 5, 10)
	other := e.myPhone(t, buyer, "phone-2")
	e.goesOn(t, other, 15*time.Minute)
	e.ended(t, other, 15, 0)
	third := e.myPhone(t, buyer, "phone-1")
	e.goesOn(t, third, 3*time.Minute)
	e.ended(t, third, 0, 3)
	e.left(t, 100*credit.Grid-twoPrices(35, 13))
}

// A day ends 24 hours after its first paid minute, also in the middle of an opening: the next minute
// begins a new one.
func TestPhonePrice_OverTheEndOfItsDay(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credit.Grid)
	first := e.myPhone(t, buyer, "phone-1")
	e.goesOn(t, first, 20*time.Minute)
	e.ended(t, first, 20, 0)
	e.clock.Advance(23*time.Hour + 30*time.Minute)
	second := e.myPhone(t, buyer, "phone-1")
	for minute := 1; minute <= 40; minute++ {
		e.goesOn(t, second, 30*time.Second)
		want := twoPrices(min(max(minute-10, 0), 20), min(minute, 10)+max(minute-30, 0))
		if got := e.balance(t); got.Used != want {
			t.Fatalf("in minute %d: %s used, want %s", minute, got.Used, want)
		}
		e.goesOn(t, second, 30*time.Second)
	}
	e.ended(t, second, 20, 20)
}

// 10.15 GRID are 20 minutes and 15 more. The end is known minutes before, and is right.
func TestPhonePrice_UsedUp(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", twoPrices(20, 15))
	id := e.myPhone(t, buyer, "phone-1")
	started := *e.stored(t, id).StartedAt
	first, last := e.goesOn(t, id, time.Hour)
	if want := started.Add(35 * time.Minute); first.Until == nil || !first.Until.Equal(want) || first.Over {
		t.Fatalf("the warning: %+v, want the end at %s", first, want)
	}
	if ran := e.ranFor(t, id); !last.Over || last.NoAnswer || ran != 35*time.Minute {
		t.Fatalf("after %s: %+v", ran, last)
	}
	e.ended(t, id, 20, 15)
	e.left(t, 0)
}

// How long the credit is enough is right in every minute, with what is held already and with the day of the phone.
func TestPhonePrice_MinutesLeft(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", twoPrices(20, 15))
	id := e.myPhone(t, buyer, "phone-1")
	for minute := 1; minute <= 35; minute++ {
		e.goesOn(t, id, 30*time.Second)
		b := e.balance(t)
		if len(b.Open) != 1 || b.Open[0].BuildID != id || b.Open[0].PhoneID != "phone-1" || b.Open[0].Free {
			t.Fatalf("in minute %d: %+v", minute, b.Open)
		}
		if got := b.Minutes.Open; got == nil || *got != 35-minute || b.Lasts() != 35-minute {
			t.Fatalf("in minute %d: %+v left, want %d", minute, b.Minutes, 35-minute)
		}
		// 9.65 GRID, and a second one costs the full price, too.
		if minute == 1 && b.Minutes.Phone != 9 {
			t.Errorf("one more beside it: %+v, want 9 minutes", b.Minutes)
		}
		e.goesOn(t, id, 30*time.Second)
	}
	e.ended(t, id, 20, 15)
	if b := e.balance(t); b.Open != nil || b.Minutes != (builds.Lasting{}) {
		t.Errorf("ended: %+v, %+v", b.Open, b.Minutes)
	}
}

// Of the phones that are open at once each has its price: one of "My phones", one of a demo link, and one on its owner's Mac.
func TestPhonePrice_OfAllThatAreOpen(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	e.credit.Grant("ws-1", 100*credit.Grid)
	own := e.myPhone(t, macOwner, "phone-2")
	e.goesOn(t, own, 6*time.Minute) // whose Mac it is on is asked with its second slice, and that one closes the hold
	mine, link := e.myPhone(t, buyer, "phone-1"), e.phone(t)
	e.goesOn(t, mine, 90*time.Second)
	b, open := e.balance(t), map[string]builds.OpenPhone{}
	for _, o := range b.Open {
		open[o.BuildID] = o
	}
	const two = credit.Amount(2 * credittest.Price)
	next := e.stored(t, mine).StartedAt.Add(2 * time.Minute)
	for id, price := range map[string]phoneday.Price{
		mine: {Full: int64(credittest.Price), Low: int64(credittest.LowPrice)},
		link: {Full: int64(credittest.Price), Low: int64(credittest.Price)},
	} {
		if o := open[id]; o.Free || o.Next.Price != price || !o.Next.From.Equal(next) || o.Held != e.stored(t, id).Hold.Reserved-two {
			t.Errorf("%s: %+v, want %+v from %s on", id, o, price, next)
		}
	}
	if full, ends := open[mine].Next.Days.Left(next); full != 18 || ends == nil {
		t.Errorf("its day: %d minutes at the full price are left, until %v", full, ends)
	}
	if o := open[own]; len(open) != 3 || !o.Free || o.PhoneID != "phone-2" || b.Used != 2*two {
		t.Errorf("on his own Mac: %+v of %+v, %s used", o, open, b.Used)
	}
}

// Neither the time without a line nor an answer that is lost changes which minutes are cheap: the
// 20 at the full price are the first ones that somebody could use.
func TestPhonePrice_WhatGoesWrong(t *testing.T) {
	const have = 100 * credit.Grid
	for name, c := range map[string]struct {
		wrong     func(e *restartEnv, t *testing.T, id string)
		full, low int
	}{
		"without a line for 10 minutes": {func(e *restartEnv, t *testing.T, id string) {
			e.lineAway(5*time.Minute, 15*time.Minute)
			e.goesOn(t, id, 40*time.Minute)
		}, 20, 10},
		"billing-svc is away for an hour": {func(e *restartEnv, t *testing.T, id string) {
			e.goesOn(t, id, 7*time.Minute)
			e.credit.Away(true)
			e.goesOn(t, id, time.Hour)
			e.credit.Away(false)
			e.goesOn(t, id, 3*time.Minute)
		}, 20, 50},
		"billing-svc is away until its end": {func(e *restartEnv, t *testing.T, id string) {
			e.goesOn(t, id, 7*time.Minute)
			e.credit.Away(true)
			e.goesOn(t, id, 30*time.Minute)
		}, 20, 17},
		"each answer is lost once": {func(e *restartEnv, t *testing.T, id string) {
			answers := map[string]int{}
			e.credit.Lose(func(step, _ string, done bool) error {
				if !done {
					return nil
				}
				if answers[step]++; answers[step]%2 == 1 {
					return errors.New("connection reset")
				}
				return nil
			})
			e.goesOn(t, id, 40*time.Minute)
		}, 20, 20},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", have)
			id := e.myPhone(t, buyer, "phone-1")
			c.wrong(e, t, id)
			e.report(t, id, builds.StatusSucceeded, 0)
			e.credit.Away(false)
			for range 3 {
				e.clock.Advance(10 * time.Minute)
				e.reconcile(t, id)
			}
			e.wantPaid(t, id, c.full, c.low)
			e.left(t, have-twoPrices(c.full, c.low))
		})
	}
}

// On his own Mac it costs nothing, and begins no day: on another Mac the full minutes are still to come.
func TestPhonePrice_OnHisOwnMac(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(buyer)
	const have = 100 * credit.Grid
	e.credit.Grant("ws-1", have)
	id := e.myPhone(t, buyer, "phone-1")
	e.goesOn(t, id, 30*time.Minute)
	e.report(t, id, builds.StatusSucceeded, 0)
	e.left(t, have)

	e.owned(macOwner)
	id = e.myPhone(t, buyer, "phone-1")
	e.goesOn(t, id, 30*time.Minute)
	e.ended(t, id, 20, 10)
}

// A demo link names no phone, and each of its minutes has the full price, as before.
func TestPhonePrice_OnlyMyPhones(t *testing.T) {
	e := newRestartEnv(t)
	e.credit.Grant("ws-1", 100*credit.Grid)
	id := e.phone(t)
	e.goesOn(t, id, 30*time.Minute)
	e.ended(t, id, 30, 0)
	if days := e.balance(t).Phones.Days; len(days) != 0 {
		t.Errorf("it has begun a day: %+v", days)
	}
}
