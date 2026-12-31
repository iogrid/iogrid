package dispatcher

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

func (e *buildEnv) remove(mac string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.trusted[mac] = Trust{Removed: true}
}

func TestRelease_TakesEverythingAtOnce(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.BuildsPerMac = 2
	var told []string
	d.Tell = func(_ context.Context, buildID, providerID, status, note string, exitCode int32) error {
		told = append(told, buildID+" "+providerID+" "+status)
		return errors.New("the build-gateway is away") // that keeps nothing
	}
	two := newMac("mac-1")
	two.MaxBuilds = 2
	phone, build := e.submit(d, "demo=true"), e.submit(d)
	d.DemosWait = DemosWaitNever
	got := e.poll(d, two)
	if len(got) != 2 {
		t.Fatalf("mac-1 gets %+v, want the phone and the build", got)
	}
	var ofPhone, ofBuild *store.Assignment
	for _, h := range got {
		if h.Build.ID == phone.ID {
			ofPhone = h.Attempt
		} else {
			ofBuild = h.Attempt
		}
		e.report(d, h.Attempt, store.StatusRunning)
	}
	// Somebody else's phone is not touched.
	other := e.submit(d, "demo=true")
	e.report(d, e.take(d, "mac-2", other), store.StatusRunning)

	if err := d.Release(bg, "mac-1"); !errors.Is(err, ErrNotRemoved) {
		t.Fatalf("its owner still has it: %v", err)
	}
	e.want(phone, store.StatusRunning)
	e.trustErr = errors.New("away")
	if err := d.Release(bg, "mac-1"); err == nil || errors.Is(err, ErrNotRemoved) {
		t.Fatalf("nobody can say whether it is removed: %v", err)
	}
	e.want(phone, store.StatusRunning)
	e.trustErr = nil

	e.elapsed += 7 * time.Minute
	e.remove("mac-1")
	if err := d.Release(bg, "mac-1"); err != nil {
		t.Fatal(err)
	}
	// The phone: over, and its minutes are paid.
	w := e.want(phone, store.StatusFailed)
	if w.Result.Abandoned || w.StartedAt.IsZero() || w.FinishedAt.Sub(w.StartedAt) < 7*time.Minute || w.FinishedAt.Sub(w.StartedAt) > 8*time.Minute {
		t.Errorf("the phone: %v to %v, %+v", w.StartedAt, w.FinishedAt, w.Result)
	}
	if last := e.attempts(phone); len(last) != 1 || last[0].ProviderID != "mac-1" || !strings.Contains(w.Result.Note, "owner") {
		t.Errorf("who had it: %+v, %q", last, w.Result.Note)
	}
	if want := phone.ID + " mac-1 failed"; len(told) != 1 || told[0] != want {
		t.Errorf("told %q, want %q", told, want)
	}
	// The build waits for another Mac, for the one time that it may.
	if w := e.want(build, store.StatusQueued); w.GivenBack != 1 {
		t.Errorf("given back %d times", w.GivenBack)
	}
	e.want(other, store.StatusRunning)

	// What the Mac says after that changes nothing, and it gets nothing.
	for _, a := range []*store.Assignment{ofPhone, ofBuild} {
		if err := d.Report(bg, a.WorkloadID, a.ID, store.StatusSucceeded, "", nil); !errors.Is(err, store.ErrInvalidState) {
			t.Errorf("a late report: %v, want ErrInvalidState", err)
		}
	}
	active, handovers, err := d.Poll(bg, two)
	if err != nil || len(active)+len(handovers) != 0 {
		t.Errorf("its next poll: %v, %v, %v", active, handovers, err)
	}
	e.take(d, "mac-3", build)
}

func TestRelease_WhatHasNotBegunGoesToAnotherMac(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	phone := e.submit(d, "demo=true")
	e.take(d, "mac-1", phone)
	e.remove("mac-1")
	// The call of gateway-bff got lost: the next poll does the same.
	e.nothing(d, "mac-1")
	if w := e.want(phone, store.StatusQueued); w.GivenBack != 0 || !w.StartedAt.IsZero() {
		t.Errorf("the phone that has not begun: %+v", w)
	}
	e.take(d, "mac-2", phone)
}

// It came back once before. Nobody pays for a build that did not get to its end.
func TestRelease_SecondReturnOfABuildEndsItFree(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	a := e.take(d, "mac-1", w)
	e.report(d, a, store.StatusRunning)
	e.giveBack(d, a, true)
	a = e.take(d, "mac-2", w)
	e.report(d, a, store.StatusRunning)
	e.remove("mac-2")
	if err := d.Release(bg, "mac-2"); err != nil {
		t.Fatal(err)
	}
	if got := e.want(w, store.StatusFailed); !got.Result.Abandoned {
		t.Errorf("%+v", got.Result)
	}
}

func TestDrop_NoNewTraffic(t *testing.T) {
	d := newBuildEnv(t).replica()
	old, home := &Connection{ProviderID: "mac-1"}, &Connection{ProviderID: "mac-1"}
	d.Register(old)
	d.Register(home)
	d.Drop(old) // an older stream takes nothing from the newer one
	if d.ConnectionByProviderID("mac-1") != home {
		t.Fatal("the newer stream is gone")
	}
	d.Drop(home)
	d.Drop(home)
	for _, c := range []*Connection{old, home} {
		select {
		case <-c.Dropped():
		default:
			t.Error("a dropped stream does not know it")
		}
	}
	if d.ConnectionByProviderID("mac-1") != nil {
		t.Error("it still gets traffic")
	}
	d.UnregisterConn(home) // what its handler does at the end
}

func (e *buildEnv) mustHave(mac string, cut bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.trusted[mac] = Trust{MustHave: "0.1.8", Cut: cut}
}

// Without the version that it has to have a Mac gets nothing, whatever its program says.
func TestMustHave_NothingNew(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	two := newMac("mac-1")
	two.MaxBuilds, d.BuildsPerMac = 2, 2
	runs, begins := e.submit(d), e.submit(d)
	for _, h := range e.poll(d, two) {
		if h.Build.ID == runs.ID {
			e.report(d, h.Attempt, store.StatusRunning)
		}
	}
	later := e.submit(d)
	e.mustHave("mac-1", false)
	e.nothing(d, "mac-1")
	e.want(runs, store.StatusRunning) // its customer is not cut off
	if w := e.want(begins, store.StatusQueued); w.GivenBack != 0 {
		t.Errorf("the one that has not begun: %+v", w)
	}
	if _, why, err := d.Waiting(bg, later); err != nil || !strings.Contains(why, "being prepared") {
		t.Errorf("a customer reads %q, %v", why, err)
	}
	e.take(d, "mac-2", begins)

	// At once: then also what runs goes to another Mac.
	e.mustHave("mac-1", true)
	e.nothing(d, "mac-1")
	if w := e.want(runs, store.StatusQueued); w.GivenBack != 1 {
		t.Errorf("the one that ran: %+v", w)
	}
}

// A Mac that its owner has paused on the website gets nothing new, whatever its program says, and
// what runs there goes to its end. A version that it must have at once stands above that.
func TestPaused_NothingNew(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	two := newMac("mac-1")
	two.MaxBuilds, d.BuildsPerMac = 2, 2
	runs, begins := e.submit(d), e.submit(d)
	for _, h := range e.poll(d, two) {
		if h.Build.ID == runs.ID {
			e.report(d, h.Attempt, store.StatusRunning)
		}
	}
	home := &Connection{ProviderID: "mac-1"}
	d.Register(home)
	is := func(t Trust) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.trusted["mac-1"] = t
	}
	is(Trust{Paused: true})
	e.nothing(d, "mac-1")
	e.want(runs, store.StatusRunning) // its customer is not cut off
	if w := e.want(begins, store.StatusQueued); w.GivenBack != 0 {
		t.Errorf("the one that has not begun: %+v", w)
	}
	if macs, err := d.Store.Macs(bg, d.now().Add(-time.Hour)); err != nil || len(macs) != 1 || !strings.HasPrefix(macs[0].CannotBuild, "you have paused") {
		t.Errorf("its owner reads %+v, %v", macs, err)
	}
	if stays := d.Check(bg, home); !stays || !home.NothingNew {
		t.Errorf("its stream stays: %v, and gets nothing new: %v", stays, home.NothingNew)
	}
	if stays, takesNew := d.Allowed(bg, "mac-1"); !stays || takesNew {
		t.Errorf("a new stream: %v %v", stays, takesNew)
	}
	is(Trust{Paused: true, MustHave: "0.1.8", Cut: true})
	e.nothing(d, "mac-1")
	if w := e.want(runs, store.StatusQueued); w.GivenBack != 1 {
		t.Errorf("the one that ran, with a version that comes at once: %+v", w)
	}
	is(Trust{})
	if got := e.poll(d, two); len(got) != 2 {
		t.Errorf("it goes on: %+v", got)
	}
}

// providers-svc does not answer, and the program of the Mac has started again, so it says nothing of a
// pause by itself: what held the Mac back goes on to do so, and nothing else is remembered.
func TestTrust_WhatWasSaidLast(t *testing.T) {
	for name, back := range map[string]Trust{
		"paused":          {Paused: true, Trusted: true, OwnerUserID: "sam"},
		"stopped":         {Held: true, Trusted: true, OwnerUserID: "sam"},
		"needs a version": {MustHave: "0.1.8", Trusted: true, OwnerUserID: "sam"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			is := func(t Trust, err error) {
				e.mu.Lock()
				defer e.mu.Unlock()
				e.trusted["mac-1"], e.trustErr = t, err
			}
			away := errors.New("away")
			w := e.submit(d)
			is(back, nil)
			e.nothing(d, "mac-1")

			is(Trust{}, away)
			e.elapsed += 24 * time.Hour
			e.nothing(d, "mac-1")
			e.want(w, store.StatusQueued)
			if stays, takesNew := d.Allowed(bg, "mac-1"); !stays || takesNew {
				t.Errorf("a new stream stays: %v, and gets new traffic: %v", stays, takesNew)
			}
			if got, err := d.trust(bg, "mac-1"); err == nil || got.Trusted || got.OwnerUserID != "" {
				t.Errorf("what lets a Mac do more is never remembered: %+v, %v", got, err)
			}

			// The first answer counts at once, and from then on it is the last one.
			is(Trust{}, nil)
			if _, takesNew := d.Allowed(bg, "mac-1"); !takesNew {
				t.Error("it goes on, and gets no new traffic")
			}
			is(Trust{}, away)
			if stays, takesNew := d.Allowed(bg, "mac-1"); !stays || !takesNew {
				t.Errorf("away again: %v %v", stays, takesNew)
			}
			e.take(d, "mac-1", w)

			// A service that has just started has heard nothing yet.
			is(back, nil)
			e.nothing(d, "mac-1")
			is(Trust{}, away)
			if _, takesNew := e.replica().Allowed(bg, "mac-1"); !takesNew {
				t.Error("a new replica holds a machine back that it knows nothing of")
			}
		})
	}
}

func TestCheck_AStreamWithNothingNew(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	home := &Connection{ProviderID: "mac-1"}
	d.Register(home)
	see := func(when string, stays, candidate bool) {
		t.Helper()
		if got := d.Check(bg, home); got != stays {
			t.Errorf("%s: it stays: %v", when, got)
		}
		if got := len(d.SnapshotAll()) == 1; got != candidate {
			t.Errorf("%s: it gets new traffic: %v", when, got)
		}
	}
	see("as always", true, true)
	e.mustHave("mac-1", false)
	see("it needs a version", true, false)
	if d.ConnectionByProviderID("mac-1") != home {
		t.Error("its open tunnels have no way back")
	}
	if stays, takesNew := d.Allowed(bg, "mac-1"); !stays || takesNew {
		t.Errorf("a new stream: %v %v", stays, takesNew)
	}
	e.trustErr = errors.New("away")
	see("nobody can say it", true, false)
	e.trustErr = nil
	e.mustHave("mac-1", true)
	see("at once", false, false)
}

// The stream of the program from before ends when the machine was set up again, and the new program has only what it
// has said itself.
func TestCheck_TheMachineWasSetUpAgain(t *testing.T) {
	for how, end := range map[string]func(e *buildEnv, d *D, old *Connection){
		"its next check": func(e *buildEnv, d *D, old *Connection) {
			if d.Check(bg, old) {
				t.Error("it stays")
			}
		},
		"the stream of the new one": func(_ *buildEnv, d *D, _ *Connection) {
			if stays, _ := d.Allowed(bg, "mac-1"); !stays {
				t.Error("the new program gets no stream")
			}
		},
		"the first question of the new one": func(e *buildEnv, d *D, _ *Connection) { e.poll(d, newMac("mac-1")) },
	} {
		t.Run(how, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			old := &Connection{ProviderID: "mac-1", Snapshot: scheduler.ProviderSnapshot{IOSBuildEnabled: true, GPUEnabled: true, SupportedTypes: []string{"gpu", "ios_build"}}}
			d.Register(old)
			e.mu.Lock()
			e.trusted["mac-1"] = Trust{SetUpAt: time.Now().UTC().Add(time.Millisecond)}
			e.mu.Unlock()
			time.Sleep(2 * time.Millisecond)
			end(e, d, old)
			select {
			case <-old.Dropped():
			default:
				t.Error("the stream of the program from before is open")
			}
			next := &Connection{ProviderID: "mac-1"}
			d.Register(next)
			if next.Snapshot.IOSBuildEnabled || next.Snapshot.GPUEnabled || len(next.Snapshot.SupportedTypes) > 0 {
				t.Errorf("the new program has what the old one could do: %+v", next.Snapshot)
			}
			if !d.Check(bg, next) {
				t.Error("the new program loses its stream")
			}
		})
	}
	// One that a cache has let in with the old key after that: only its key tells it apart.
	e := newBuildEnv(t)
	d := e.replica()
	counts := true
	late := &Connection{ProviderID: "mac-1", Snapshot: scheduler.ProviderSnapshot{GPUEnabled: true}, Counts: func(context.Context) bool { return counts }}
	d.Register(late)
	if stays, _ := d.Allowed(bg, "mac-1"); !stays || !d.Check(bg, late) || d.ConnectionByProviderID("mac-1") != late {
		t.Error("a stream whose key counts ends")
	}
	counts = false
	if stays, _ := d.Allowed(bg, "mac-1"); !stays || d.ConnectionByProviderID("mac-1") != nil {
		t.Error("the stream of the old key stays beside the new one")
	}
	if d.Check(bg, late) {
		t.Error("it stays at its next check")
	}
}

// A program asks for builds and for programs in two questions. After the machine was set up again the new one has asked
// one of them, and nothing goes there for what only the one before has asked.
func TestPoll_TheMachineWasSetUpAgain(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	programs := e.computer("mac-1", "ada")
	e.poll(d, newMac("mac-1"))
	takes := func(when string, builds bool) {
		t.Helper()
		e.poll(d, programs)
		m, err := e.st.Mac(bg, "mac-1")
		if err != nil || m.Takes(store.PlatformIOS) != builds || !m.Takes(store.PlatformProgram) {
			t.Errorf("%s: it takes %q, %v; builds: want %v", when, m.Platforms, err, builds)
		}
	}
	takes("both questions of one program", true)
	time.Sleep(2 * time.Millisecond)
	e.mu.Lock()
	again := e.trusted["mac-1"]
	again.SetUpAt = time.Now().UTC()
	e.trusted["mac-1"] = again
	e.mu.Unlock()
	time.Sleep(2 * time.Millisecond)
	takes("set up again, and it has not asked for builds", false)
	e.poll(d, newMac("mac-1"))
	takes("it has asked for builds too", true)
}

// A computer with a program is taken out: the program goes on elsewhere, and where the computer was is
// forgotten. It is so whether gateway-bff says it or the computer asks once more, and not before.
func TestRemoved_ItsPlaceIsForgotten(t *testing.T) {
	for name, tell := range map[string]func(d *D, m store.Mac) error{
		"gateway-bff says it": func(d *D, m store.Mac) error { return d.Release(bg, m.ProviderID) },
		"the computer asks":   func(d *D, m store.Mac) error { _, _, err := d.Poll(bg, m); return err },
	} {
		t.Run(name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.programs()
			m := e.computer("pc", "ada")
			w := e.run(d, "p", 1, 1, nil)
			e.stage(d, e.hands(d, m, w), "ready")
			has := func(address, country string, hours int) {
				t.Helper()
				got, err := e.st.Mac(bg, "pc")
				if err != nil || got.Address != address || got.Country != country {
					t.Errorf("%q in %q, %v; want %q in %q", got.Address, got.Country, err, address, country)
				}
				if h, err := e.st.HoursThere(bg, []string{"pc"}, d.now().Add(-2*time.Hour)); err != nil || h["pc"] != hours {
					t.Errorf("%v hours, %v; want %d", h, err, hours)
				}
			}
			if err := d.Release(bg, "pc"); !errors.Is(err, ErrNotRemoved) {
				t.Fatal(err)
			}
			has("home of pc", "DE", 1)
			e.remove("pc")
			for range 2 {
				if err := tell(d, m); err != nil {
					t.Fatal(err)
				}
				has("", "", 0)
			}
			if st := e.now(w).Status; st == store.StatusRunning {
				t.Errorf("the program is %s", st)
			}
		})
	}
}

// A Mac is set up again and polls under the same id (#1075). What the program from before had is nobody's: the build
// waits for its next Mac, the phone ends. What the new program gets stays, also with the next polls.
func TestPoll_AfterTheMacWasSetUpAgain(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.BuildsPerMac, d.DemosWait = 2, DemosWaitNever
	two := newMac("mac-1")
	two.MaxBuilds = 2
	phone, build := e.submit(d, "demo=true"), e.submit(d)
	before := e.poll(d, two)
	if len(before) != 2 {
		t.Fatalf("mac-1 gets %+v, want the phone and the build", before)
	}
	for _, h := range before {
		e.report(d, h.Attempt, store.StatusRunning)
	}
	other := e.submit(d)
	e.report(d, e.take(d, "mac-2", other), store.StatusRunning)

	e.elapsed += time.Minute
	e.mu.Lock()
	e.trusted["mac-1"] = Trust{SetUpAt: d.now()}
	e.mu.Unlock()
	e.elapsed += time.Second
	active, handovers, err := d.Poll(bg, two)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range before {
		if slices.Contains(active, h.Attempt.ID) {
			t.Error("the new program is told of what the one before had")
		}
		if err := d.Report(bg, h.Build.ID, h.Attempt.ID, store.StatusSucceeded, "", nil); !errors.Is(err, store.ErrInvalidState) {
			t.Errorf("a late report of the program from before: %v", err)
		}
	}
	if w := e.want(phone, store.StatusFailed); !strings.Contains(w.Result.Note, "set up again") {
		t.Errorf("the phone: %q", w.Result.Note)
	}
	if w, err := e.st.GetWorkload(bg, build.ID); err != nil || w.GivenBack != 1 || w.Status == store.StatusFailed {
		t.Errorf("the build: %+v, %v", w, err)
	}
	e.want(other, store.StatusRunning)

	// Whatever it gets from now on is its own.
	if len(handovers) == 0 {
		e.elapsed += WaitAgain
		handovers = e.poll(d, two)
	}
	if len(handovers) != 1 || handovers[0].Build.ID != build.ID {
		t.Fatalf("the new program gets %+v, want the build", handovers)
	}
	e.report(d, handovers[0].Attempt, store.StatusRunning)
	for range 3 {
		e.elapsed += 10 * time.Second
		if active, _, err := d.Poll(bg, two); err != nil || !slices.Contains(active, handovers[0].Attempt.ID) {
			t.Errorf("the new program loses what it got: %v, %v", active, err)
		}
	}
	e.want(build, store.StatusRunning)
}

// A computer that an administrator has stopped gets nothing new. A build and a program that ends by itself go to
// their end there; one that stays for as long as its customer wants goes to another computer, and the owner's own stays.
func TestHeld_NothingNew(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	m := e.androidMac("a", 1, 32<<10)
	m.Platforms = append(m.Platforms, store.PlatformProgram)
	m.Address, m.Program = "home", store.Offer{Processor: "amd64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}
	is := func(t Trust) {
		t.Trusted, t.OwnerUserID, t.Programs = true, "owner a", new(true)
		e.trusted["a"] = t
	}
	is(Trust{})
	stays := e.run(d, "p", 1, 1, nil)
	e.stage(d, e.hands(d, m, stays), store.StageReady)
	ends := e.run(d, "q", 1, 1, func(w *store.Workload) { w.Program.EndsAfterSecs = 3600 })
	e.stage(d, e.hands(d, m, ends), store.StageReady)
	own := e.run(d, "r", 1, 1, func(w *store.Workload) { w.SubmittedByUserID = "owner a" })
	e.stage(d, e.hands(d, m, own), store.StageReady)
	build := e.submit(d)
	e.report(d, e.hands(d, m, build), store.StatusRunning)

	is(Trust{Held: true})
	e.trustErr = errors.New("away")
	e.hands(d, m)
	if got := e.now(stays); got.Status != store.StatusRunning {
		t.Errorf("without an answer: %s", got.Status)
	}
	e.trustErr = nil
	next := e.submit(d)
	e.hands(d, m)
	if got := e.now(stays); got.Status != store.StatusFailed || got.Result.Failure != failureGone || got.Result.Note != "ioGrid has stopped its computer" {
		t.Errorf("the one that stays: %s, %+v", got.Status, got.Result)
	}
	for what, w := range map[string]*store.Workload{"the one that ends": ends, "the owner's own": own, "the build": build} {
		if got := e.now(w); got.Status != store.StatusRunning {
			t.Errorf("%s: %s, %+v", what, got.Status, got.Result)
		}
	}
	e.want(next, store.StatusQueued)
	if known, err := e.st.Mac(bg, "a"); err != nil || !strings.HasPrefix(known.CannotBuild, "ioGrid has stopped") {
		t.Errorf("its owner reads %+v, %v", known, err)
	}
}
