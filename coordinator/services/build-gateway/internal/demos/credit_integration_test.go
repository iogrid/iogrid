//go:build integration

package demos

import (
	"errors"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
)

func (e *env) startsLeft(l *Link) int {
	e.t.Helper()
	return one[int](e, `SELECT starts_left FROM build_gateway_demo_links WHERE id = $1`, l.ID)
}

// later lets the ten seconds pass after which an order is tried again.
func (e *env) later() {
	e.t.Helper()
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second' WHERE claimed_until > now()`)
}

// settle makes the regular round of the builds, which closes what has ended.
func (e *env) settle() {
	e.t.Helper()
	if _, err := e.builds.ReapStale(bg, 0); err != nil {
		e.t.Fatal(err)
	}
}

// A phone in the browser is an order: whoever made the link pays its started minutes, by the
// price of its platform, and with the key that he made the link with.
func TestCredit_TheMakerPaysForThePhone(t *testing.T) {
	for platform, link := range map[string]func(e *env) (*Link, string){
		builds.PlatformIOS:     func(e *env) (*Link, string) { return e.linkBy("maker", maker) },
		builds.PlatformAndroid: func(e *env) (*Link, string) { return e.linkAndroid() },
	} {
		t.Run(platform, func(t *testing.T) {
			e := newEnv(t)
			e.android = true
			_, reference := link(e)
			e.settle()
			e.credit.Grant(maker, 100*credit.Grid)
			d := e.start(reference)
			if n := e.credit.Available(maker); n != 100*credit.Grid {
				t.Fatalf("%s are left before there is an order", n)
			}
			e.running(d)
			order := e.order(d.ID)
			h := e.credit.Hold(order)
			if h == nil || !h.Open || h.WorkspaceID != maker || h.APIKey != "key of maker" || h.Platform != platform {
				t.Fatalf("the hold of the phone: %+v", h)
			}
			if left := e.credit.Available(maker); left != 100*credit.Grid-h.Reserved || h.Reserved == 0 {
				t.Errorf("%s are left while %s are reserved", left, h.Reserved)
			}
			e.sql(`UPDATE build_gateway_builds SET record = jsonb_set(record, '{started_at}', to_jsonb(now() - interval '150 seconds')) WHERE id = $1`, order)
			e.mac(order, builds.StatusSucceeded)
			e.settle()
			e.settle() // once is enough
			h = e.credit.Hold(order)
			if h.Open || h.ChargedMinutes != 3 || h.Charged != 3*credittest.Price || h.Changes != 2 {
				t.Errorf("150 seconds of a phone: %+v", h)
			}
			if left := e.credit.Available(maker); left != 100*credit.Grid-3*credittest.Price {
				t.Errorf("%s are left after three minutes", left)
			}
		})
	}
}

// A start that nobody could use costs nothing, and the link gets it back.
func TestCredit_NoMachineCostsNothing(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	before := e.startsLeft(l)
	d := e.start(reference)
	e.round()
	order := e.order(d.ID)
	e.mac(order, builds.StatusRejected)
	e.round()
	e.settle()
	e.ended(d, NoMachine)
	if h := e.credit.Hold(order); h.Open || h.Charged != 0 || h.Changes != 2 {
		t.Errorf("a phone that no Mac started: %+v", h)
	}
	if left := e.startsLeft(l); left != before {
		t.Errorf("%d starts are left, want %d", left, before)
	}
}

// The maker cannot pay: the visitor is told at once, and the start is not given back, or a page
// that is opened again and again would try for ever.
func TestCredit_TheMakerCannotPay(t *testing.T) {
	for what, set := range map[string]func(e *env){
		"no credit":         func(e *env) { e.credit.Grant(maker, 1) },
		"frozen":            func(e *env) { e.credit.Freeze(maker, true) },
		"the key's minutes": func(e *env) { e.credit.Refuse(maker, &credit.Refusal{Code: credit.DailyLimit}) },
	} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t)
			l, reference := e.link(maker)
			before := e.startsLeft(l)
			set(e)
			d := e.start(reference)
			e.round()
			e.ended(d, NoCredit)
			if left := e.startsLeft(l); left != before-1 {
				t.Errorf("%d starts are left, want %d", left, before-1)
			}
			e.later()
			e.round() // the row is done
			if n := one[int](e, `SELECT count(*)::int FROM build_gateway_builds WHERE status <> 'succeeded'`); n != 0 || e.order(d.ID) != "" {
				t.Errorf("%d orders stay, the demo has %q", n, e.order(d.ID))
			}
			if !one[bool](e, `SELECT ended_at IS NULL FROM build_gateway_demo_links WHERE id = $1`, l.ID) {
				t.Error("the link has ended: the maker may pay tomorrow")
			}
		})
	}
}

// The maker's builds that run have his credit. His demo waits for it behind the others.
func TestCredit_WaitsForTheMakersOtherBuilds(t *testing.T) {
	e := newEnv(t)
	_, his := e.link(maker)
	_, foreign := e.link(other)
	e.credit.Refuse(maker, &credit.Refusal{Code: credit.TryLater, Reason: "credit", RetryAfter: time.Minute})
	first, second := e.start(his), e.start(foreign)
	e.round()
	if e.order(first.ID) != "" || e.order(second.ID) != "" {
		t.Fatal("it has an order, or was not the first: this test shows nothing")
	}
	if a, b := e.state(first).Place, e.state(second).Place; a != 2 || b != 1 {
		t.Errorf("they have the places %d and %d, want 2 and 1", a, b)
	}
	e.credit.Refuse(maker, nil)
	e.later()
	e.round()
	if e.order(second.ID) == "" || e.order(first.ID) != "" {
		t.Fatal("the demo of another customer still waits")
	}
	e.mac(e.order(second.ID), builds.StatusRunning)
	e.mac(e.order(second.ID), builds.StatusSucceeded)
	e.round() // it ends, and its place is free
	e.later()
	e.round()
	if e.order(first.ID) == "" {
		t.Error("it never gets its order")
	}
}

// billing-svc is away: nobody loses his turn or his start, and there is one order at the end,
// also if only the answer was lost.
func TestCredit_BillingAway(t *testing.T) {
	for what, lose := range map[string]bool{"the request is lost": false, "the answer is lost": true} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t)
			l, his := e.link(maker)
			_, foreign := e.link(other)
			before := e.startsLeft(l)
			e.credit.Grant(maker, 1000*credit.Grid)
			e.credit.Lose(func(step, _ string, done bool) error {
				if step == credittest.Reserve && done == lose {
					return errors.New("the connection is lost")
				}
				return nil
			})
			first, second := e.start(his), e.start(foreign)
			e.round()
			if e.order(first.ID) != "" {
				t.Fatal("it has an order without credit")
			}
			if a, b := e.state(first).Place, e.state(second).Place; a != 1 || b != 2 {
				t.Errorf("they have the places %d and %d, want 1 and 2", a, b)
			}
			e.credit.Away(false)
			e.later()
			e.round()
			order := e.order(first.ID)
			if order == "" || e.order(second.ID) != "" {
				t.Fatal("it was his turn")
			}
			if left := e.startsLeft(l); left != before-1 {
				t.Errorf("%d starts are left, want %d", left, before-1)
			}
			e.settle()
			open := 0
			for _, id := range e.credit.Builds() {
				if h := e.credit.Hold(id); h.WorkspaceID == maker && h.Open {
					open++
				}
			}
			if left := e.credit.Available(maker); open != 1 || left != 1000*credit.Grid-e.credit.Hold(order).Reserved {
				t.Errorf("%d holds are open, %s are left", open, left)
			}
		})
	}
}

// The credit is gone between the order and the Mac: no Mac gets it, and the visitor reads the
// same as if it had never been ordered.
func TestCredit_FrozenWhileItWaits(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	before := e.startsLeft(l)
	d := e.start(reference)
	e.round()
	order := e.order(d.ID)
	e.credit.Freeze(maker, true)
	if _, err := e.builds.Job(bg, order); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("the Mac gets %v", err)
	}
	e.round()
	e.settle()
	e.ended(d, NoCredit)
	if h := e.credit.Hold(order); h.Open || h.Charged != 0 {
		t.Errorf("a phone that never started: %+v", h)
	}
	if left := e.startsLeft(l); left != before-1 {
		t.Errorf("%d starts are left, want %d", left, before-1)
	}
}

// A link from before its orders took credit names no key. The limits of a key then count for
// all such links of the workspace, and its workspace pays.
func TestCredit_ALinkOfTheReleaseBefore(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	e.sql(`UPDATE build_gateway_demo_links SET made_with = DEFAULT WHERE id = $1`, l.ID)
	d := e.start(reference)
	e.round()
	if h := e.credit.Hold(e.order(d.ID)); h == nil || h.WorkspaceID != maker || h.APIKey != "demo-links:"+maker {
		t.Errorf("the hold of the phone: %+v", h)
	}
}
