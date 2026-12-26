//go:build integration

package demos

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// starts brings a demo as far as our program in its machine: that has said hello, and the phone starts in it.
func (e *env) starts(d *Started) (epoch int64, order string) {
	e.t.Helper()
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
	e.round()
	order = e.order(d.ID)
	e.mac(order, builds.StatusRunning)
	e.round()
	e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))})
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true})
	return a.Epoch, order
}

// A customer opened a phone, ended it 99 seconds later and had seen it for 38 of them. He pays a minute, and the owner of the Mac
// earns with the same one. Our program was there long before the phone was.
func TestStart_CountsFromTheFirstPicture(t *testing.T) {
	e := newEnv(t)
	e.owner = "the owner of the Mac"
	_, reference := e.link(maker)
	e.settle()
	e.credit.Grant(maker, 100*credittest.Price)
	d := e.start(reference)
	epoch, order := e.starts(d)

	e.sql(`UPDATE build_gateway_builds SET record = jsonb_set(record, '{started_at}', to_jsonb(now() - interval '14 minutes')) WHERE id = $1`, order)
	e.sql(`UPDATE build_gateway_demos SET begun_at = now() - interval '14 minutes', device_at = now() - interval '13 minutes' WHERE id = $1`, d.ID)
	e.round()
	used := func() credit.Amount {
		t.Helper()
		b, err := e.builds.Balance(bg, maker)
		if err != nil {
			t.Fatal(err)
		}
		return b.Used
	}
	if h := e.credit.Hold(order); h.ReservedMinutes != 10 || h.EarnedMinutes != 0 || used() != 0 {
		t.Fatalf("it starts for 14 minutes: %+v, used %s", h, used())
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Viewer: true, Device: true, Picture: true})
	e.since(order, 38*time.Second)
	e.round()
	if used() != credittest.Price {
		t.Errorf("in its first minute: used %s", used())
	}
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE build_gateway_demos SET picture_at = picture_at - interval '25 seconds', ended_at = ended_at - interval '25 seconds' WHERE id = $1`, d.ID)
	if h := e.stops(order); h.ChargedMinutes != 1 || h.EarnedBy(e.owner) != 1 {
		t.Errorf("38 seconds, and 25 until its machine had stopped: %d minutes are paid, %+v", h.ChargedMinutes, h.Earned)
	}
}

// What is ended before it is there costs nothing, also when our program was there.
func TestStart_EndedBeforeItIsThere(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	e.settle()
	e.credit.Grant(maker, 10*credittest.Price)
	d := e.start(reference)
	_, order := e.starts(d)
	e.sql(`UPDATE build_gateway_builds SET record = jsonb_set(record, '{started_at}', to_jsonb(now() - interval '5 minutes')) WHERE id = $1`, order)
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	if h := e.stops(order); h.ChargedMinutes != 0 || e.credit.Available(maker) != 10*credittest.Price {
		t.Errorf("%+v, %s are left", h, e.credit.Available(maker))
	}
}

// The limit that a maker sets for a phone counts from there too: a start of twelve minutes takes nothing of his ten.
func TestStart_TheLimitOfTheMaker(t *testing.T) {
	e := newEnv(t)
	d, _, order := e.payable(100, 10)
	e.since(order, 9*time.Minute)
	e.sql(`UPDATE build_gateway_builds SET record = jsonb_set(record, '{started_at}', to_jsonb(now() - interval '21 minutes')) WHERE id = $1`, order)
	e.round()
	if st := e.state(d); st.State != Running {
		t.Fatalf("after nine minutes of ten: %+v", st)
	}
	e.since(order, 10*time.Minute)
	e.round()
	e.ended(d, TimeOver)
	if h := e.stops(order); h.ChargedMinutes > 11 {
		t.Errorf("%d minutes are paid", h.ChargedMinutes)
	}
}

// The Mac is gone before the phone was there, and another one starts it again: that is free as well.
func TestStart_TheSecondStartIsFreeToo(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	e.settle()
	e.credit.Grant(maker, 100*credittest.Price)
	d := e.start(reference)
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
	e.round()
	order := e.order(d.ID)
	e.builds.NotAnew(e.pod().Used)
	e.mac(order, builds.StatusRunning)
	e.round()
	e.sql(`UPDATE build_gateway_demos SET begun_at = now() - interval '9 minutes' WHERE id = $1`, d.ID)
	e.macs.SetState(order, workloadclient.State{Status: string(builds.StatusQueued), GivenBack: 1, BuildsBefore: new(int)})
	if _, err := e.builds.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
		t.Fatal(err)
	}
	e.round()
	e.mac(order, builds.StatusRunning)
	e.round()
	if since := one[float64](e, `SELECT EXTRACT(EPOCH FROM now() - begun_at)::float8 FROM build_gateway_demos WHERE id = $1`, d.ID); since > 60 {
		t.Errorf("the first Mac still counts: begun %.0f s ago", since)
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))})
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true, Picture: true})
	e.since(order, 90*time.Second)
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	if h := e.stops(order); h.ChargedMinutes != 2 {
		t.Errorf("%d minutes are paid, want 2", h.ChargedMinutes)
	}
}

// ownPhone makes the link of a phone that stays.
func (e *env) ownPhone(person, workspace string) string {
	e.t.Helper()
	l, err := e.pod().CreateOwned(bg, by(workspace, person), e.built(workspace, "Shop.app.zip", appZip("iPhoneSimulator")).ID, "", func(pgx.Tx, *Link) error { return nil })
	if err != nil {
		e.t.Fatal(err)
	}
	return l.ID
}

func (e *env) open(link string) (*Started, error) {
	d, _, err := e.pod().StartOwned(bg, link, Opening{Key: func(demo string) string { return demo + demo }, Also: func(pgx.Tx, string) (string, error) { return "", nil }})
	return d, err
}

// Somebody opens a phone and ends it before it is there, again and again. It costs him nothing, and after an hour of a Mac no
// phone starts for him. Others go on.
func TestStart_OpenedAndEndedAgainAndAgain(t *testing.T) {
	e := newEnv(t)
	e.limits.Orders = 3
	link := e.ownPhone("somebody", maker)
	none := func(pgx.Tx) error { return nil }
	n := 0
	for ; n < 60; n++ {
		d, err := e.open(link)
		if errors.Is(err, ErrManyStarts) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		// A Mac has started it for 99 seconds.
		e.sql(`UPDATE build_gateway_demos SET begun_at = now() - interval '99 seconds' WHERE id = $1`, d.ID)
		if err := e.pod().PauseOwned(bg, link, none); err != nil {
			t.Fatal(err)
		}
	}
	if n != 37 { // 36 of them are 59 minutes and 24 seconds
		t.Errorf("he has started it %d times", n)
	}
	if _, err := e.open(e.ownPhone("somebody", "another workspace")); !errors.Is(err, ErrManyStarts) {
		t.Errorf("the same person in another workspace: %v", err)
	}
	if _, err := e.open(e.ownPhone("a colleague", maker)); !errors.Is(err, ErrManyStarts) {
		t.Errorf("another person in the same workspace: %v", err)
	}
	if _, err := e.open(e.ownPhone("nobody of them", "a third workspace")); err != nil {
		t.Errorf("somebody else: %v", err)
	}
	// The visitors of his links have a time of their own, and the other way round.
	_, reference := e.linkBy("somebody", maker)
	e.start(reference)
	// A day later he may again.
	e.sql(`UPDATE build_gateway_demos SET created_at = created_at - interval '1 day' WHERE link_id = $1`, link)
	if _, err := e.open(link); err != nil {
		t.Errorf("a day later: %v", err)
	}
}

// A Mac is slow or breaks: our program says hello, and no picture comes for fifteen minutes. Who has only waited may try again, twelve
// times a day. Not without an end, for it can also be the app that keeps the picture away and works on a Mac for nothing. When not
// even our program came, no app was there, and nothing counts.
func TestStart_OnASlowMac(t *testing.T) {
	for name, c := range map[string]struct {
		why   Reason
		hello bool
		want  int
	}{
		"no picture":                 {StartFailed, true, 12},
		"the Mac is lost":            {DeviceLost, true, 12},
		"no hello":                   {StartFailed, false, 20},
		"the Mac is lost before one": {DeviceLost, false, 20},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.credit.Grant(maker, 1000*credittest.Price)
			link := e.ownPhone("somebody", maker)
			n := 0
			for ; n < 20; n++ {
				d, err := e.open(link)
				if errors.Is(err, ErrManyStarts) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				e.round() // it is ordered
				e.sql(`
UPDATE build_gateway_demos
   SET begun_at = now() - interval '15 minutes 5 seconds', device_at = CASE WHEN $2 THEN now() - interval '14 minutes' END,
       lease_until = now() + interval '1 minute'
 WHERE id = $1`, d.ID, c.hello)
				if c.why == StartFailed {
					err = e.pod().expire(bg)
				} else {
					err = e.pod().end(bg, d.ID, DeviceLost)
				}
				if err != nil {
					t.Fatal(err)
				}
				if got := one[string](e, `SELECT reason FROM build_gateway_demos WHERE id = $1`, d.ID); got != string(c.why) {
					t.Fatalf("it ended as %q", got)
				}
				e.stops(e.order(d.ID))
			}
			if n != c.want {
				t.Errorf("he could try it %d times, want %d", n, c.want)
			}
		})
	}
}

// Which starts count, and what takes them back.
func TestStart_WhatCountsAsFree(t *testing.T) {
	for name, c := range map[string]struct {
		started, used time.Duration // used 0: there was no picture
		device        bool
		why           Reason
		refused       bool
	}{
		"ended before our program came":        {61 * time.Minute, 0, false, EndedByMaker, true},
		"not that long":                        {59 * time.Minute, 0, true, EndedByMaker, false},
		"the app keeps the picture away":       {61 * time.Minute, 0, true, StartFailed, false}, // five minutes of it, see OnASlowMac
		"our program never came":               {61 * time.Minute, 0, false, StartFailed, false},
		"the Mac was lost before it":           {61 * time.Minute, 0, false, DeviceLost, false},
		"a fault of our service":               {61 * time.Minute, 0, true, Interrupted, false},
		"he used it nearly as long":            {90 * time.Minute, 31 * time.Minute, true, EndedByMaker, false},
		"he looked at it for a moment":         {90 * time.Minute, 29 * time.Minute, true, EndedByMaker, true},
		"his credit was used up in the end":    {5 * time.Minute, 10 * time.Hour, true, NoCredit, false},
		"it was there, and then the Mac broke": {90 * time.Minute, time.Minute, true, DeviceLost, true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			_, reference := e.link(maker)
			d := e.start(reference)
			if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
				t.Fatal(err)
			}
			e.sql(`
UPDATE build_gateway_demos
   SET reason = $2, ended_at = now(), begun_at = now() - $3::interval - $4::interval, device_at = CASE WHEN $5 THEN now() - $3::interval - $4::interval END,
       picture_at = CASE WHEN $4::interval > '0' THEN now() - $4::interval END
 WHERE id = $1`, d.ID, string(c.why), c.started, c.used, c.device)
			_, err := e.pod().Start(bg, reference)
			if refused := errors.Is(err, ErrManyStarts); refused != c.refused || !refused && err != nil {
				t.Errorf("%v", err)
			}
		})
	}
}
