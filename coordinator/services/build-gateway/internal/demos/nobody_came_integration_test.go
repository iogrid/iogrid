//go:build integration

package demos

import (
	"errors"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// row is how the demo stands, without a visit: StateFor would be one.
func (e *env) row(d *Started) string {
	e.t.Helper()
	return one[string](e, `SELECT status || ' ' || COALESCE(reason, '') FROM build_gateway_demos WHERE id = $1`, d.ID)
}

// begins lets a Mac take the order.
func (e *env) begins(d *Started) {
	e.t.Helper()
	e.round()
	e.mac(e.order(d.ID), builds.StatusRunning)
	e.round()
}

// shows brings the phone to its first picture, on the pod "a:1" and without its visitor.
func (e *env) shows(d *Started) int64 {
	e.t.Helper()
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))})
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true, Picture: true})
	return a.Epoch
}

func (e *env) linkIdle(seconds int) string {
	e.t.Helper()
	l, reference := e.link(maker)
	if _, err := e.pod().SetLimits(bg, maker, l.BuildID, l.ID, OwnLimits{IdleSeconds: seconds}); err != nil {
		e.t.Fatal(err)
	}
	return reference
}

// The answer to the start was lost on its way, so nobody has the key of this phone. It ends five
// minutes after the start, however far it is.
func TestPhone_NobodyCame(t *testing.T) {
	for name, c := range map[string]struct {
		idle  int
		until string
	}{
		"its order waits for a Mac":          {0, "ordered"},
		"a Mac has begun":                    {0, "begun"},
		"it shows its picture":               {0, "shown"},
		"it shows its picture, with a limit": {600, "shown"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			reference := e.linkIdle(c.idle)
			d := e.start(reference)
			e.round()
			if e.order(d.ID) == "" {
				t.Fatal("no Mac was asked")
			}
			var epoch int64
			if c.until != "ordered" {
				e.begins(d)
			}
			if c.until == "shown" {
				epoch = e.shows(d)
			}
			later := func(by time.Duration) {
				e.ago(d.ID, by)
				if epoch != 0 {
					e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
				}
				e.round()
			}
			before := e.row(d)
			later(4*time.Minute + 50*time.Second)
			if got := e.row(d); got != before {
				t.Fatalf("before the five minutes are over: %s, it was %s", got, before)
			}
			later(20 * time.Second)
			if got := e.row(d); got != "ended left" {
				t.Fatalf("nobody can ever see it or end it: %s", got)
			}
			e.round()
			if len(e.macs.Cancels()) == 0 {
				t.Error("its Mac goes on")
			}
		})
	}
}

// Whoever was there once keeps his phone, by whatever way he came, and however long he is away.
func TestPhone_CameOnce(t *testing.T) {
	for name, c := range map[string]struct {
		before, after func(e *env, d *Started) // the phone shows its picture
	}{
		"before the phone": {before: func(e *env, d *Started) {
			e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		}},
		// The pod with the phone never says that he was there: he was gone before.
		"after the phone, on another pod": {after: func(e *env, d *Started) {
			if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)}); a.Mine || a.Holder != "a:1" {
				e.t.Fatalf("%+v", a)
			}
		}},
		"without a socket, before the phone": {before: func(e *env, d *Started) { e.state(d) }},
		"without a socket, after the phone":  {after: func(e *env, d *Started) { e.state(d) }},
		// The clock of the database was set back between his start and his visit.
		"earlier than his start": {before: func(e *env, d *Started) {
			e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			e.sql(`UPDATE build_gateway_demos SET viewer_seen_at = created_at - interval '1 second' WHERE id = $1`, d.ID)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			_, reference := e.link(maker)
			d := e.start(reference)
			if c.before != nil {
				c.before(e, d)
			}
			e.begins(d)
			epoch := e.shows(d)
			if c.after != nil {
				c.after(e, d)
			}
			for _, more := range []time.Duration{6 * time.Minute, 24 * time.Hour, 30 * 24 * time.Hour} {
				e.ago(d.ID, more)
				e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
				e.round()
				if got := e.row(d); got != "running " {
					t.Fatalf("%s later: %s", more, got)
				}
			}
		})
	}
}

// Only his own key is a visit: neither that of another visitor nor the one of the phone.
func TestPhone_OtherKeysAreNoVisit(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.begins(d)
	_, foreign := e.link(other)
	wrong := e.start(foreign).ViewerKey
	epoch := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))}).Epoch
	if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))}); a.Mine {
		t.Fatalf("%+v", a)
	}
	if _, err := e.pod().Hold(bg, d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(wrong)}); !errors.Is(err, ErrNoDemo) {
		t.Errorf("a socket: %v", err)
	}
	if _, err := e.pod().StateFor(bg, d.ID, wrong); !errors.Is(err, ErrNoDemo) {
		t.Errorf("a question: %v", err)
	}
	e.ago(d.ID, 6*time.Minute)
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
	e.round()
	if got := e.row(d); got != "ended left" {
		t.Errorf("%s", got)
	}
}

// All Macs were busy for twenty minutes while he waited on the page. Then he closed it, and his
// phone starts and runs all the same.
func TestPhone_LongInTheLine(t *testing.T) {
	e := newEnv(t)
	_, foreign := e.link(other)
	before := e.start(foreign)
	e.round()
	_, reference := e.link(maker)
	d := e.start(reference)
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
	for range 5 {
		e.ago(d.ID, 4*time.Minute)
		e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true})
		e.round()
	}
	if got := e.row(d); got != "waiting " || e.order(d.ID) != "" {
		t.Fatalf("he is still in the line: %s", got)
	}
	if err := e.pod().end(bg, before.ID, EndedByVisitor); err != nil {
		t.Fatal(err)
	}
	e.mac(e.order(before.ID), builds.StatusCancelled)
	e.round()
	if e.order(d.ID) == "" {
		t.Fatal("it is his turn")
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Release: true})
	e.ago(d.ID, 6*time.Minute)
	e.begins(d)
	epoch := e.shows(d)
	e.ago(d.ID, 24*time.Hour)
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
	e.round()
	if got := e.row(d); got != "running " {
		t.Errorf("a day later: %s", got)
	}
}

// inThisOrder lets both begin while the row of the demo is held, and then first is written down first.
func (e *env) inThisOrder(d *Started, first, second func() error) {
	e.t.Helper()
	tx, err := e.pool.Begin(bg)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(bg) }()
	if _, err := tx.Exec(bg, `SELECT FROM build_gateway_demos WHERE id = $1 FOR UPDATE`, d.ID); err != nil {
		e.t.Fatal(err)
	}
	done := make(chan error, 2)
	for i, f := range []func() error{first, second} {
		go func() { done <- f() }()
		e.eventually("it waits for the row", func() bool {
			return one[int](e, `SELECT count(*)::int FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`) == i+1
		})
	}
	if err := tx.Commit(bg); err != nil {
		e.t.Fatal(err)
	}
	for range 2 {
		if err := <-done; err != nil {
			e.t.Fatal(err)
		}
	}
}

// comes is his socket, on another pod than the one with his phone.
func (e *env) comes(d *Started) func() error {
	s := e.pod()
	return func() error {
		_, err := s.Hold(bg, d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		return err
	}
}

// The five minutes are over, and he comes after the round has read that and before it ends his demo.
func TestPhone_ComesInTheLastMoment(t *testing.T) {
	for name, late := range map[string]func(e *env, d *Started){
		"for the first time, to a phone that runs": func(e *env, d *Started) {
			e.begins(d)
			epoch := e.shows(d)
			e.ago(d.ID, 5*time.Minute+time.Second)
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
		},
		"back to his place in the line": func(e *env, d *Started) {
			e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			e.ago(d.ID, 5*time.Minute+31*time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			_, reference := e.link(maker)
			d := e.start(reference)
			late(e, d)
			before, s := e.row(d), e.pod()
			e.inThisOrder(d, e.comes(d), func() error { return s.expire(bg) })
			if got := e.row(d); got != before {
				t.Fatalf("he was there: %s, it was %s", got, before)
			}
			e.round()
			if got := e.row(d); got != before {
				t.Errorf("a round later: %s, it was %s", got, before)
			}
		})
	}
}

// A page asks how it stands in the same moment in which its socket gets through. The question comes
// second and knows less: the time of the socket stays, and with it his place in the line.
func TestLine_AQuestionSetsNothingBack(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.ago(d.ID, 4*time.Minute)
	s := e.pod()
	e.inThisOrder(d, e.comes(d), func() error {
		_, err := s.StateFor(bg, d.ID, d.ViewerKey)
		return err
	})
	e.state(d) // and one more, afterwards
	if !one[bool](e, `SELECT viewer_seen_at > now() - interval '1 minute' FROM build_gateway_demos WHERE id = $1`, d.ID) {
		t.Error("he was there a moment ago, and the question has set his time back")
	}
}
