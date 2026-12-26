package builds_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
)

func (e *restartEnv) runningOn(t *testing.T, owner string, macs ...string) []builds.Running {
	t.Helper()
	got, err := e.gateway().RunningOn(bg, owner, macs)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The owner reads a phone from its first minute on, long before the first slice names him, and each
// minute the same figure that the customer's balance goes down by. A slice changes nothing in it.
func TestRunningOn_APhoneMinuteByMinute(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id := e.phoneOf(t, buyer)
	for minute := 1; minute <= 14; minute++ {
		e.goesOn(t, id, 30*time.Second)
		want := []builds.Running{{BuildID: id, ProviderID: "mac-1", Phone: true, Minutes: minute, Charged: credit.Amount(minute) * credittest.Price}}
		if got := e.runningOn(t, macOwner, "mac-0", "mac-1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("minute %d: %+v, want %+v", minute, got, want)
		}
		if used := e.balance(t).Used; used != want[0].Charged {
			t.Fatalf("minute %d: the customer has used %s", minute, used)
		}
		e.goesOn(t, id, 30*time.Second)
	}
	if e.stored(t, id).Hold.EarnedMinutes == 0 {
		t.Fatal("no slice was booked in between")
	}
	for _, macs := range [][]string{{"mac-2"}, nil} {
		if got := e.runningOn(t, macOwner, macs...); len(got) != 0 {
			t.Errorf("on the Macs %q: %+v", macs, got)
		}
	}
	e.report(t, id, builds.StatusSucceeded, 0)
	if got := e.runningOn(t, macOwner, "mac-1"); len(got) != 0 {
		t.Errorf("it has ended: %+v", got)
	}
}

// A phone that has not shown its first picture yet runs on his Mac, and no minute of it counts.
func TestRunningOn_BeforeTheFirstPicture(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id := e.phoneOf(t, buyer)
	var first *time.Time
	e.shown = func() (from, until *time.Time) { return first, nil }
	e.clock.Advance(90 * time.Second)
	want := builds.Running{BuildID: id, ProviderID: "mac-1", Phone: true}
	if got := e.runningOn(t, macOwner, "mac-1"); !reflect.DeepEqual(got, []builds.Running{want}) {
		t.Fatalf("before it: %+v, want %+v", got, want)
	}
	now := e.clock.Now()
	first = &now
	e.clock.Advance(90 * time.Second)
	want.Minutes, want.Charged = 2, 2*credittest.Price
	if got := e.runningOn(t, macOwner, "mac-1"); !reflect.DeepEqual(got, []builds.Running{want}) {
		t.Fatalf("after it: %+v, want %+v", got, want)
	}
}

// What he orders himself runs for nothing, before and after the first slice has learned that.
func TestRunningOn_HisOwnMac(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(buyer)
	e.credit.Grant("ws-1", 100*credittest.Price)
	id := e.phoneOf(t, buyer)
	for _, minute := range []int{3, 20} {
		e.runs(t, id, time.Duration(minute)*time.Minute-30*time.Second)
		want := []builds.Running{{BuildID: id, ProviderID: "mac-1", Phone: true, Minutes: minute, Own: true}}
		if got := e.runningOn(t, buyer, "mac-1"); !reflect.DeepEqual(got, want) {
			t.Errorf("minute %d: %+v, want %+v", minute, got, want)
		}
	}
}

// Two Macs at once, one with a build and one with a phone whose line was away for a while.
func TestRunningOn_TwoMacs(t *testing.T) {
	e := newRestartEnv(t)
	e.owned(macOwner)
	e.credit.Grant("ws-1", 1000*credittest.Price)
	phone := e.phoneOf(t, buyer)
	e.lineAway(time.Minute, 3*time.Minute)
	build := e.submit(t)
	if _, err := e.gateway().UpdateStatus(bg, build.ID, builds.StatusRunning, "", "mac-2", 0); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(4*time.Minute + 30*time.Second)
	got := map[string]builds.Running{}
	for _, r := range e.runningOn(t, macOwner, "mac-1", "mac-2") {
		got[r.BuildID] = r
	}
	want := map[string]builds.Running{
		phone:    {BuildID: phone, ProviderID: "mac-1", Phone: true, Minutes: 3, Charged: 3 * credittest.Price},
		build.ID: {BuildID: build.ID, ProviderID: "mac-2", Minutes: 5, Charged: 5 * credittest.Price},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}
