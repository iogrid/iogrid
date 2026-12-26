//go:build integration

package demos

import (
	"context"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// phone is a demo with its first picture, held by the pod "a:1", whose device can come back. It
// returns the number of the lease and the key to come back with.
func (e *env) phone(d *Started) (epoch int64, again string) {
	e.t.Helper()
	again, _ = newKey()
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
	e.round()
	e.mac(e.order(d.ID), builds.StatusRunning)
	e.round()
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))}); a.Had || a.Again {
		e.t.Fatalf("%+v", a)
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true, Picture: true, AgainSHA256: hexHash(again)})
	return a.Epoch, again
}

// The machine comes back with the key that it has made itself, and with no other one.
func TestHold_DeviceComesBack(t *testing.T) {
	e := newEnv(t)
	e.limits.Orders = 2
	_, reference := e.link(maker)
	d := e.start(reference)
	epoch, again := e.phone(d)
	_, reference = e.link(other)
	foreign := e.start(reference)
	_, ofForeign := e.phone(foreign)
	first := hexHash(e.deviceKey(d.ID))
	ask := func(demo string, req HoldRequest) error { _, err := e.pod().Hold(bg, demo, req); return err }
	for range 2 { // before and after somebody tries to put a key of his own in its place
		refused(t, "the first key", ask(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: first}), ErrSpent)
		refused(t, "the key of another phone", ask(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(ofForeign)}), ErrNoDemo)
		refused(t, "its key at another phone", ask(foreign.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(again)}), ErrNoDemo)
		refused(t, "its key as that of a visitor", ask(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(again)}), ErrNoDemo)
		refused(t, "the hash instead of the key", ask(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(hexHash(again))}), ErrNoDemo)
		if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)}); a.Mine || !a.Again || !a.Had || a.Holder != "a:1" || !a.Returns {
			t.Fatalf("%+v", a)
		}
		mine, _ := newKey()
		e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, AgainSHA256: hexHash(mine)})
		refused(t, "a key that came later", ask(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(mine)}), ErrNoDemo)
	}
	refused(t, "a hash that is none", ask(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, AgainSHA256: "0123"}), ErrNoDemo)

	// The pod is gone. Another one has the phone with the first socket that comes, and that is that of the machine.
	e.ago(d.ID, 31*time.Second)
	a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)})
	if !a.Mine || a.Epoch != epoch+1 || !a.Again || !a.Had || a.Before != "a:1" || a.State.State != Running {
		t.Fatalf("%+v", a)
	}
	refused(t, "the old pod wakes up", ask(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, End: DeviceLost}), ErrLost)
	// A pod that stops gives it away at once, and the visitor may be the first one.
	e.hold(d.ID, HoldRequest{Relay: "b:1", Epoch: a.Epoch, Device: true, Release: true})
	if a := e.hold(d.ID, HoldRequest{Relay: "c:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)}); !a.Mine || a.Again || !a.Had || a.Before != "b:1" || a.State.State != Running {
		t.Fatalf("%+v", a)
	}
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	if a := e.hold(d.ID, HoldRequest{Relay: "c:1", As: AsDevice, KeySHA256: hexHash(again)}); a.Mine || a.State.State != Ended || a.State.Reason != EndedByMaker {
		t.Fatalf("%+v", a)
	}
	// Its visitor has pressed "End" in a pod that could not say so, and that has lost the phone since. Nobody else has said it.
	e.hold(foreign.ID, HoldRequest{Relay: "a:1", Epoch: 1, Device: true, Release: true})
	b := e.hold(foreign.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(ofForeign)})
	refused(t, "the old pod says that nobody touches it", ask(foreign.ID, HoldRequest{Relay: "a:1", Epoch: 1, End: Idle}), ErrLost)
	if a := e.state(foreign); a.State != Running {
		t.Errorf("%+v", a)
	}
	for range 2 {
		if a := e.hold(foreign.ID, HoldRequest{Relay: "a:1", Epoch: 1, End: EndedByVisitor}); a.Mine || a.State.State != Ended || a.State.Reason != EndedByVisitor {
			t.Fatalf("%+v", a)
		}
	}
	if a := e.hold(foreign.ID, HoldRequest{Relay: "b:1", Epoch: b.Epoch, Device: true}); a.State.State != Ended {
		t.Errorf("%+v", a)
	}
}

// The key to come back with counts from the hello, also when that and the end of the pod are one call.
func TestHold_StopsAtTheHello(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.round()
	again, _ := newKey()
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))})
	_, err := e.pod().Hold(bg, d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)})
	refused(t, "before the hello", err, ErrNoDemo)
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, AgainSHA256: hexHash(again), Release: true})
	_, err = e.pod().Hold(bg, d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)})
	refused(t, "a pod that has seen no device", err, ErrNoDemo)
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true, AgainSHA256: hexHash(again), Release: true})
	if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)}); !a.Mine || !a.Again {
		t.Errorf("%+v", a)
	}
}

// No pod of demo-gateway could say anything for a day, and then for a year. The phone runs, and its pod may go on.
func TestExpire_DeviceMayComeBack(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	epoch, again := e.phone(d)
	e.ago(d.ID, 24*time.Hour)
	e.round()
	if st := e.state(d); st.State != Running {
		t.Fatalf("%+v", st)
	}
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true}); !a.Mine || a.State.State != Running {
		t.Fatalf("%+v", a)
	}
	e.ago(d.ID, 366*24*time.Hour)
	e.round()
	if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)}); !a.Mine || a.State.State != Running {
		t.Fatalf("%+v", a)
	}
	// Its machine or its Mac is gone: then its order ends.
	e.mac(e.order(d.ID), builds.StatusFailed)
	e.round()
	e.ended(d, DeviceLost)
}

// This service or its database was away for ten minutes. What was open then is still there, however old
// it is: who had it could not say so. Only when he stays silent it ends.
func TestExpire_AfterAnOutage(t *testing.T) {
	e := newEnv(t)
	e.limits.OpenPerSpace, e.limits.Orders, e.limits.settle = 9, 9, time.Hour
	start := func() *Started { _, reference := e.link(maker); return e.start(reference) }
	program := start() // of before: it cannot come back
	e.running(program)
	begins := start()
	e.phone(begins)
	e.sql(`UPDATE build_gateway_demos SET device_at = NULL, picture_at = NULL, status = 'starting' WHERE id = $1`, begins.ID)
	waits := start()
	all := map[*Started]Status{program: Running, begins: Starting, waits: Waiting}
	for d := range all {
		e.ago(d.ID, 20*time.Minute)
	}
	s := e.pod()
	look := func(what string) {
		t.Helper()
		if err := s.expire(bg); err != nil {
			t.Fatal(err)
		}
		for d, want := range all {
			if st := e.state(d); st.State != want {
				t.Errorf("%s: %+v, want %s", what, st, want)
			}
		}
	}
	look("the service has just started")
	s.since = time.Now().Add(-2 * time.Hour)
	gone, cancel := context.WithCancel(bg)
	cancel()
	if err := s.expire(gone); err == nil {
		t.Fatal("the database was not away")
	}
	look("the database is back")
	s.since, s.last = time.Now().Add(-2*time.Hour), time.Now().Add(-16*time.Second)
	look("the round before is long ago")

	s.since = time.Now().Add(-2 * time.Hour)
	if err := s.expire(bg); err != nil {
		t.Fatal(err)
	}
	e.ended(program, Interrupted)
	e.ended(begins, StartFailed)
	e.ended(waits, Left)
	if d := (Limits{}).orDefaults(); d.settle != 2*time.Minute {
		t.Errorf("%+v", d)
	}
}

// The table of the release before gets its column, and a phone that runs keeps running.
func TestSchema_KeyToComeBack(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	epoch := e.running(d)
	e.sql(`ALTER TABLE build_gateway_demos DROP COLUMN again_key_sha256`)
	for range 2 {
		if err := e.pod().EnsureSchema(bg); err != nil {
			t.Fatal(err)
		}
	}
	late, _ := newKey()
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, AgainSHA256: hexHash(late)}); a.State.State != Running || a.Had {
		t.Fatalf("%+v", a)
	}
	_, err := e.pod().Hold(bg, d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(late)})
	refused(t, "a key for a device that has none", err, ErrNoDemo)
}
