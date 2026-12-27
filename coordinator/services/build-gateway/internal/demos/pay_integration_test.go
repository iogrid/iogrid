//go:build integration

package demos

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
)

// machine is how long that of a phone runs before anybody sees the phone.
const machine = 62 * time.Second

// since lets whoever opened the phone of an order have it for d already.
func (e *env) since(order string, d time.Duration) {
	e.t.Helper()
	e.sql(`UPDATE build_gateway_demos SET picture_at = now() - $2::interval WHERE order_id = $1 AND picture_at IS NOT NULL`, order, d)
	e.sql(`UPDATE build_gateway_builds SET record = jsonb_set(record, '{started_at}', to_jsonb(now() - $2::interval)) WHERE id = $1`, order, d+machine)
}

// asked moves the moments of the last question to billing-svc back by d.
func (e *env) asked(order string, d time.Duration) {
	e.t.Helper()
	for _, at := range []string{"asked_at", "no_answer_since"} {
		e.sql(`UPDATE build_gateway_builds SET credit = jsonb_set(credit, ARRAY[$3], to_jsonb(now() - $2::interval)) WHERE id = $1 AND credit ? $3`,
			order, fmt.Sprintf("%d milliseconds", d.Milliseconds()), at)
	}
}

// stops lets the machine of an ended phone stop, and the builds be closed.
func (e *env) stops(order string) *credittest.Hold {
	e.t.Helper()
	e.round() // cancels the order
	e.mac(order, builds.StatusCancelled)
	e.settle()
	e.settle() // once is enough
	h := e.credit.Hold(order)
	if h == nil || h.Open {
		e.t.Fatalf("the hold is still open: %+v", h)
	}
	return h
}

// A phone runs for as long as there is credit. When it runs low the page is told, a payment in
// the meantime takes that back, and at the end of the credit the phone ends.
func TestPay_UsedUp(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	e.settle()
	e.credit.Grant(maker, 12*credittest.Price)
	d := e.start(reference)
	epoch := e.running(d)
	order := e.order(d.ID)
	told := func() *HoldAnswer {
		return e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
	}
	if a := told(); a.EndsInSeconds != nil || a.EndsWhy != "" {
		t.Fatalf("an end is announced while there is credit: %+v", a)
	}

	e.since(order, 8*time.Minute)
	e.round() // gets the last two minutes
	e.round() // and now there is no more
	a := told()
	if a.EndsInSeconds == nil || *a.EndsInSeconds < 225 || *a.EndsInSeconds > 240 || a.EndsWhy != NoCredit {
		t.Fatalf("four minutes before the credit is used up: %+v", a)
	}
	if n := e.credit.Available(maker); n != 0 {
		t.Errorf("%s are still available", n)
	}

	e.credit.Grant(maker, 3*credittest.Price)
	e.asked(order, 31*time.Second)
	e.round()
	if a := told(); a.EndsInSeconds != nil || a.EndsWhy != "" {
		t.Fatalf("the end is still announced after a payment: %+v", a)
	}

	e.round() // hears that three minutes were all
	e.since(order, 15*time.Minute-time.Second)
	e.round()
	if st := e.state(d); st.State == Ended {
		t.Fatalf("ended in a minute that is paid: %+v", st)
	}
	e.since(order, 15*time.Minute)
	e.round()
	e.ended(d, NoCredit)
	if h := e.stops(order); h.ChargedMinutes != 15 || h.Charged != 15*credittest.Price {
		t.Errorf("the charge: %+v", h)
	}
	if n := e.credit.Available(maker); n != 0 {
		t.Errorf("%s are left", n)
	}
}

// The maker of a link may say how much one phone of it may cost him at most. No visitor can move
// that end, and the maker can take it back while the phone runs.
func TestPay_TheMakersLimit(t *testing.T) {
	e := newEnv(t)
	app := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator")).ID
	l, err := e.pod().CreateLink(bg, by(maker, "maker"), app, "", "", OwnLimits{MaxMinutes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if l.MaxMinutes == nil || *l.MaxMinutes != 10 {
		t.Fatalf("%+v", l)
	}
	_, reference, _ := strings.Cut(l.URL, "#")
	d := e.start(reference)
	epoch := e.running(d)
	order := e.order(d.ID)
	told := func() *HoldAnswer {
		return e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Viewer: true, Device: true, Picture: true})
	}
	set := func(o OwnLimits) {
		t.Helper()
		if _, err := e.pod().SetLimits(bg, maker, app, l.ID, o); err != nil {
			t.Fatal(err)
		}
		e.round()
	}

	e.since(order, 8*time.Minute)
	e.round()
	if a := told(); a.EndsInSeconds != nil {
		t.Fatalf("two minutes before the end: %+v", a)
	}
	e.since(order, 9*time.Minute)
	e.round()
	if a := told(); a.EndsInSeconds == nil || *a.EndsInSeconds < 35 || *a.EndsInSeconds > 50 || a.EndsWhy != TimeOver {
		t.Fatalf("a minute before the end: %+v", a)
	}
	set(OwnLimits{})
	if a := told(); a.EndsInSeconds != nil || a.EndsWhy != "" {
		t.Fatalf("the maker has taken his limit back: %+v", a)
	}
	e.since(order, 10*time.Minute-5*time.Second)
	set(OwnLimits{MaxMinutes: 11})
	if a := told(); a.EndsInSeconds == nil || a.EndsWhy != TimeOver {
		t.Fatalf("a minute more: %+v", a)
	}
	set(OwnLimits{MaxMinutes: 10})
	e.ended(d, TimeOver)
	if h := e.stops(order); h.ChargedMinutes != 10 {
		t.Errorf("a phone of ten minutes at most: %+v", h)
	}
}

// billing-svc stays away: the phone goes on for a day without anybody being told, and then ends by
// our fault. What it ran is charged when billing-svc is back.
func TestPay_NoAnswer(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	epoch := e.running(d)
	order := e.order(d.ID)
	e.credit.Away(true)
	e.since(order, 8*time.Minute)
	e.round()
	e.since(order, 24*time.Hour+9*time.Minute)
	e.asked(order, 24*time.Hour+time.Minute)
	e.round()
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true}); a.EndsInSeconds != nil || a.State.State == Ended {
		t.Fatalf("a minute less than a day after the last paid one: %+v", a)
	}
	e.since(order, 24*time.Hour+10*time.Minute+30*time.Second)
	e.asked(order, 24*time.Hour+3*time.Minute)
	e.round()
	e.ended(d, Interrupted)
	e.credit.Away(false)
	if h := e.stops(order); h.ChargedMinutes != 24*60+11 {
		t.Errorf("the charge once billing-svc is back: %+v", h)
	}
}

// Nobody ever came to the phone, so it ends by itself: its maker pays the few minutes that a
// machine ran, and gets the rest of what was reserved back.
func TestPay_NobodyCame(t *testing.T) {
	for name, c := range map[string]struct {
		begins  bool
		minutes int64
	}{
		"its order waits for a Mac": {false, 0},
		"it shows its picture":      {true, 5},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			_, reference := e.link(maker)
			e.settle()
			e.credit.Grant(maker, 30*credittest.Price)
			before := e.credit.Available(maker)
			d := e.start(reference)
			e.round()
			order := e.order(d.ID)
			if e.credit.Available(maker) >= before {
				t.Fatal("nothing is reserved")
			}
			if c.begins {
				e.begins(d)
				epoch := e.shows(d)
				e.ago(d.ID, 5*time.Minute+10*time.Second)
				e.since(order, 4*time.Minute+50*time.Second)
				e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
			} else {
				e.ago(d.ID, 5*time.Minute+10*time.Second)
			}
			e.round()
			if got := e.row(d); got != "ended left" {
				t.Fatalf("%s", got)
			}
			h := e.stops(order)
			if int64(h.ChargedMinutes) != c.minutes || int64(h.Charged) != c.minutes*int64(credittest.Price) {
				t.Errorf("the charge: %+v", h)
			}
			if n := before - e.credit.Available(maker); int64(n) != c.minutes*int64(credittest.Price) {
				t.Errorf("it cost %s", n)
			}
		})
	}
}

func TestHTTP_TheMakersLimit(t *testing.T) {
	e := newEnv(t)
	h := e.api()
	links := "/v1/builds/" + e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator")).ID + "/demo-links"
	mine := bearer("key-of-maker")
	code, link, _ := call{"POST", links, `{"max_minutes":30}`, mine}.to(h)
	if code != 201 || link["max_minutes"] != 30.0 {
		t.Fatalf("%d %v", code, link)
	}
	one := links + "/" + link["id"].(string)
	shown := func() any {
		t.Helper()
		code, all, _ := call{"GET", links, "", mine}.to(h)
		if code != 200 {
			t.Fatalf("%d %v", code, all)
		}
		return all["demo_links"].([]any)[0].(map[string]any)["max_minutes"]
	}
	if n := shown(); n != 30.0 {
		t.Errorf("the list says %v", n)
	}
	for _, wrong := range []string{`{"max_minutes":-1}`, fmt.Sprintf(`{"max_minutes":%d}`, mostMinutes+1)} {
		for _, c := range []call{{"POST", links, wrong, mine}, {"PUT", one, wrong, mine}} {
			if code, no, _ := c.to(h); code != 400 || no["error"] != "wrong_limit" {
				t.Errorf("%s %s: %d %v", c.method, wrong, code, no)
			}
		}
	}
	if code, l, _ := (call{"PUT", one, `{}`, mine}).to(h); code != 200 || l["max_minutes"] != nil {
		t.Errorf("%d %v", code, l)
	}
	if n := shown(); n != nil {
		t.Errorf("after it was taken back the list says %v", n)
	}
}

// gap writes down that the phone had no line from the first to the second time ago, 0 for now and still.
func (e *env) gap(d *Started, from, to time.Duration) {
	e.t.Helper()
	e.sql(`INSERT INTO build_gateway_demo_gaps (demo_id, lost_at, back_at) VALUES ($1, now() - $2::interval, CASE WHEN $3::interval > '0' THEN now() - $3::interval END)`, d.ID, from, to)
}

// Of two gaps that lie over each other the time counts once, and only what lies between the two moments.
func TestAway(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.running(d)
	e.gap(d, 4*time.Hour, 2*time.Hour+50*time.Minute) // ten minutes of it
	e.gap(d, 2*time.Hour, time.Hour)
	e.gap(d, 90*time.Minute, 30*time.Minute) // half an hour more
	e.gap(d, 25*time.Minute, 24*time.Minute)
	e.gap(d, 80*time.Second, 0) // it is away now
	for name, c := range map[string]struct {
		order    string
		from, to time.Duration
		want     time.Duration
	}{
		"all":        {e.order(d.ID), 3 * time.Hour, 0, 102*time.Minute + 20*time.Second},
		"until then": {e.order(d.ID), 3 * time.Hour, 45 * time.Minute, 85 * time.Minute},
		"in between": {e.order(d.ID), 24 * time.Minute, 2 * time.Minute, 0},
		"no time":    {e.order(d.ID), time.Hour, 2 * time.Hour, 0},
		"no phone":   {"of nobody", 3 * time.Hour, 0, 0},
	} {
		if away, err := e.pod().Away(bg, c.order, before(c.from), before(c.to)); err != nil || (away-c.want).Abs() > 3*time.Second {
			t.Errorf("%s: %s, %v, want %s", name, away, err, c.want)
		}
	}
}

// Who pays for a phone does not pay for the time in which nobody could use it. So that time brings no end nearer, also
// not the one by what a phone may cost its maker at most.
func TestPay_NotForTheTimeWithoutALine(t *testing.T) {
	e := newEnv(t)
	app := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator")).ID
	l, err := e.pod().CreateLink(bg, by(maker, "maker"), app, "", "", OwnLimits{MaxMinutes: 10})
	if err != nil {
		t.Fatal(err)
	}
	e.settle()
	e.credit.Grant(maker, 12*credittest.Price)
	_, reference, _ := strings.Cut(l.URL, "#")
	d := e.start(reference)
	epoch := e.running(d)
	order := e.order(d.ID)
	told := func() *HoldAnswer {
		return e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
	}
	e.gap(d, 23*time.Minute, 5*time.Minute)
	e.since(order, 26*time.Minute) // so it was there for 8 of them
	e.round()
	if a := told(); a.State.State == Ended || a.EndsInSeconds != nil {
		t.Fatalf("after 8 minutes that he could use: %+v", a)
	}
	e.since(order, 27*time.Minute+20*time.Second)
	e.round()
	if a := told(); a.EndsInSeconds == nil || *a.EndsInSeconds < 15 || *a.EndsInSeconds > 30 || a.EndsWhy != TimeOver {
		t.Fatalf("40 seconds before the end: %+v", a)
	}
	e.since(order, 27*time.Minute+50*time.Second)
	e.round()
	e.ended(d, TimeOver)
	if h := e.stops(order); h.ChargedMinutes != 10 || h.Changes != 2 {
		t.Errorf("a phone of ten minutes at most: %+v", h)
	}
}

// payable is a phone that shows its picture, of a maker with credit for so many minutes, who may have set how many one phone may cost him.
func (e *env) payable(minutes, most int) (d *Started, epoch int64, order string) {
	e.t.Helper()
	app := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator")).ID
	l, err := e.pod().CreateLink(bg, by(maker, "maker"), app, "", "", OwnLimits{MaxMinutes: most})
	if err != nil {
		e.t.Fatal(err)
	}
	e.settle()
	e.credit.Grant(maker, credittest.Price*credit.Amount(minutes))
	_, reference, _ := strings.Cut(l.URL, "#")
	d = e.start(reference)
	epoch, _ = e.phone(d)
	return d, epoch, e.order(d.ID)
}

// An app silences our program in its machine and works on. Its pod renews the lease all the time, and its Mac is well. That is free for
// a while and then paid again, so it ends as every phone does: for its credit or for the time that its maker has set.
func TestPay_SilentForGood(t *testing.T) {
	for _, c := range []struct {
		credit, most int
		why          Reason
		paid         int
	}{{12, 0, NoCredit, 12}, {100, 15, TimeOver, 15}} {
		t.Run(string(c.why), func(t *testing.T) {
			e := newEnv(t)
			d, epoch, order := e.payable(c.credit, c.most)
			e.gap(d, 0, 0)
			ran := 30 * time.Minute
			for ; ran < 2*time.Hour; ran += 10 * time.Second {
				e.since(order, ran)
				e.sql(`UPDATE build_gateway_demo_gaps SET lost_at = now() - $2::interval WHERE demo_id = $1`, d.ID, ran-3*time.Minute) // silent since its third minute
				e.round()
				if e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true}).State.State == Ended {
					break
				}
			}
			e.ended(d, c.why)
			if h := e.stops(order); h.ChargedMinutes != c.paid || ran < 33*time.Minute || ran > 37*time.Minute {
				t.Errorf("it had a Mac for %s, and %d minutes are paid", ran, h.ChargedMinutes)
			}
		})
	}
}

// There again and again for ten seconds, and silent for five minutes in between.
func TestPay_SilentAgainAndAgain(t *testing.T) {
	e := newEnv(t)
	d, _, order := e.payable(2000, 0)
	const ran = 1000 * time.Minute
	e.since(order, ran)
	for at := 3 * time.Minute; at+310*time.Second < ran; at += 310 * time.Second {
		e.gap(d, ran-at, ran-at-300*time.Second)
	}
	e.round()
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	if h := e.stops(order); h.ChargedMinutes < 930 || h.ChargedMinutes > 931 { // 1000 less 20 less 50
		t.Errorf("of 1000 minutes %d are paid", h.ChargedMinutes)
	}
}

// An app silences our program after a minute and has the Mac for 21 more. Then the phone is ended, and somebody opens the link again.
func TestPay_OpenedAgainAndAgain(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	e.settle()
	e.credit.Grant(maker, 1000*credittest.Price)
	const times, ran = 10, 22 * time.Minute
	paid := 0
	for range times {
		d := e.start(reference)
		epoch, _ := e.phone(d)
		order := e.order(d.ID)
		e.since(order, ran)
		e.gap(d, ran-time.Minute, 0)
		e.round()
		if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true}); a.State.State == Ended {
			t.Fatalf("%+v", a.State)
		}
		if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
			t.Fatal(err)
		}
		paid += e.stops(order).ChargedMinutes
	}
	if want := 1 + 1 + 3 + 7*21; paid != want {
		t.Errorf("he had a Mac for %d minutes: %d are paid, want %d", int(times*ran/time.Minute), paid, want)
	}
}

// build-gateway and demo-gateway were both away, and build-gateway is back first: nobody has said yet since when the phone has no
// pod. It was used for four minutes.
func TestPay_BothAway(t *testing.T) {
	for name, c := range map[string]struct {
		credit, most int
		away         time.Duration
	}{
		"the limit of the maker": {100, 10, 10 * time.Minute}, "the credit": {12, 0, 20 * time.Minute}, "the slices": {100, 0, 15 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			d, _, order := e.payable(c.credit, c.most)
			e.owner = "the owner of the Mac" // so there are slices
			e.since(order, 4*time.Minute)
			e.round()
			e.ago(d.ID, c.away)
			e.since(order, 4*time.Minute+c.away)
			e.limits.settle = 0 // the two minutes of the real one
			for range 3 {
				e.round()
			}
			if st := e.state(d); st.State != Running {
				t.Fatalf("before a pod could say a word: %+v", st)
			}
			// Now the pod is there, and the machine comes back to it.
			a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			if !a.Mine || a.AwaySince == nil {
				t.Fatalf("%+v", a)
			}
			now := time.Now()
			e.hold(d.ID, HoldRequest{Relay: "b:1", Epoch: a.Epoch, Device: true, Picture: true, Gaps: []Gap{{From: *a.AwaySince, Until: &now}}})
			e.round()
			if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
				t.Fatal(err)
			}
			if h := e.stops(order); h.ChargedMinutes < 4 || h.ChargedMinutes > 5 {
				t.Errorf("%d minutes are paid", h.ChargedMinutes)
			}
		})
	}
}

// build-gateway has just started, and the phone has its pod all the time: its slices go on at once.
func TestPay_APodHasIt(t *testing.T) {
	e := newEnv(t)
	_, _, order := e.payable(100, 0)
	e.since(order, 8*time.Minute)
	e.limits.settle = time.Hour
	e.round()
	if h := e.credit.Hold(order); h.ReservedMinutes <= 10 {
		t.Errorf("after 8 minutes of 10: %+v", h)
	}
}

// No pod of demo-gateway runs. Nobody can use the phone, and nobody says so: its end comes no nearer by that.
func TestPay_NoPod(t *testing.T) {
	for name, c := range map[string]struct{ credit, most int }{"the maker's limit": {100, 10}, "the credit": {12, 0}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			d, _, order := e.payable(c.credit, c.most)
			e.since(order, 4*time.Minute)
			e.round()
			e.ago(d.ID, 18*time.Minute)
			e.since(order, 22*time.Minute) // 4 of them it could be used
			for range 2 {
				e.round()
			}
			if st := e.state(d); st.State != Running {
				t.Fatalf("used for 4 minutes, then no pod for 18: %+v", st)
			}
			if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)}); !a.Mine || a.AwaySince == nil || time.Since(*a.AwaySince) < 18*time.Minute {
				t.Errorf("the next pod: %+v", a)
			}
		})
	}
}

// A pod that does not reach us for a while has its phones all the same, and people use them. The gap that we saw meanwhile was none,
// but for what the pod says itself.
func TestPay_APodThatCouldNotSayIt(t *testing.T) {
	e := newEnv(t)
	d, epoch, order := e.payable(100, 0)
	renew := func(gaps ...Gap) {
		e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true, Gaps: gaps})
	}
	e.ago(d.ID, 10*time.Minute)
	e.since(order, 14*time.Minute)
	e.limits.settle = time.Hour
	e.round()
	e.hasGaps(d, "we have just started, and no pod could say anything yet")
	e.limits.settle = -1
	e.round()
	e.hasGaps(d, "nobody has it", "600..")
	renew()
	e.hasGaps(d, "its pod had it all the time")
	e.ago(d.ID, 5*time.Minute)
	e.round()
	renew(Gap{before(4 * time.Minute), until(3 * time.Minute)})
	e.hasGaps(d, "and a minute of it not", "240..180")
	renew(Gap{From: before(time.Minute)})
	e.ago(d.ID, 30*time.Second)
	e.round()
	renew()
	e.hasGaps(d, "what a pod has said itself stays", "240..180", "60..")
	e.since(order, 13*time.Minute+30*time.Second)
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	if h := e.stops(order); h.ChargedMinutes != 12 {
		t.Errorf("13 and a half minutes, 2 of them without a line: %d are paid", h.ChargedMinutes)
	}
}
