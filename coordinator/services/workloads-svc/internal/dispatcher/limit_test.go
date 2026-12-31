package dispatcher

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// limits is what providers-svc says of each machine.
type limits struct {
	of   map[string]providerauth.Limit
	away error
}

func (l *limits) on(d *D) *D {
	d.Limit = func(_ context.Context, id string) (providerauth.Limit, error) { return l.of[id], l.away }
	return d
}

var buildsOnly = providerauth.Limit{providerauth.KindIOSBuild}

// A Mac that offers everything gets of the queue only what its limit allows.
func TestLimit_OfTheQueue(t *testing.T) {
	e := newBuildEnv(t)
	l := &limits{of: map[string]providerauth.Limit{"a": buildsOnly}}
	d := l.on(e.programs())
	m := e.androidMac("a", 3, 32<<10)
	m.Platforms = []string{store.PlatformIOS, store.PlatformAndroid, store.PlatformProgram}
	m.Address, m.Program = "home", store.Offer{Processor: "amd64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}
	d.BuildsPerMac = 3
	e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "owner a"}

	android := e.android(d, 4096, nil)
	program := e.run(d, "p", 1, 1, nil)
	own := e.run(d, "q", 1, 1, func(w *store.Workload) { w.SubmittedByUserID = "owner a" })
	phone := e.submit(d)
	e.hands(d, m, phone)

	// It asks for its programs alone, and that leaves no trace.
	before, err := e.st.Mac(bg, "a")
	if err != nil || slices.Contains(before.Platforms, store.PlatformProgram) || slices.Contains(before.Platforms, store.PlatformAndroid) {
		t.Fatalf("the others see it as %+v, %v", before, err)
	}
	alone := m
	alone.Platforms = []string{store.PlatformProgram}
	if active, got, err := d.Poll(bg, alone); err != nil || len(active) != 0 || len(got) != 0 {
		t.Errorf("for programs alone: %v, %+v, %v", active, got, err)
	}
	if after, err := e.st.Mac(bg, "a"); err != nil || !after.ProgramPollAt.Equal(before.ProgramPollAt) || !slices.Equal(after.Platforms, before.Platforms) {
		t.Errorf("after that the others see it as %+v, %v", after, err)
	}
	for name, w := range map[string]*store.Workload{"the build for Android": android, "the program": program, "the program of its owner": own} {
		if got := e.now(w); got.Status != store.StatusQueued {
			t.Errorf("%s: %s", name, got.Status)
		}
	}

	// Nobody can say what it may do: then it gets nothing, and nothing is taken from it.
	l.away = errors.New("away")
	if _, got, err := d.Poll(bg, m); err == nil {
		t.Errorf("without an answer it gets %+v", got)
	}
	e.want(phone, store.StatusDispatched)
}

// A Mac that has work already is paired once more, with a limit. What runs in a build goes to its end; a
// program has none, so it is taken away, also the one of the owner himself.
func TestLimit_OfAMacThatHasWork(t *testing.T) {
	e := newBuildEnv(t)
	l := &limits{of: map[string]providerauth.Limit{}}
	d := l.on(e.programs())
	m := e.androidMac("a", 2, 32<<10)
	m.Platforms = []string{store.PlatformIOS, store.PlatformAndroid, store.PlatformProgram}
	m.Address, m.Program = "home", store.Offer{Processor: "amd64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}
	d.BuildsPerMac = 2
	e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "owner a"}
	theirs := e.run(d, "p", 1, 1, nil)
	e.stage(d, e.hands(d, m, theirs), store.StageReady)
	own := e.run(d, "q", 1, 1, func(w *store.Workload) { w.SubmittedByUserID = "owner a" })
	e.stage(d, e.hands(d, m, own), store.StageReady)
	runs := e.android(d, 4096, nil)
	e.report(d, e.hands(d, m, runs), store.StatusRunning)
	begins := e.android(d, 4096, nil)
	e.hands(d, m, begins) // handed over, and not begun

	l.of["a"] = buildsOnly
	e.hands(d, m)
	for _, w := range []*store.Workload{theirs, own} {
		if got := e.now(w); got.Status != store.StatusFailed || got.Result.Failure != failureGone {
			t.Errorf("the program %s: %s, %+v", w.Program.ProgramID, got.Status, got.Result)
		}
	}
	e.want(runs, store.StatusRunning)
	e.want(begins, store.StatusQueued)
	e.hands(d, m, e.submit(d))
}

// "Builds and nothing else": a phone that a person opens is no build, for the iPhone and for Android. It goes to
// another Mac, and nobody waits for one that never gets it.
func TestLimit_OfPhonesForPeople(t *testing.T) {
	e := newBuildEnv(t)
	l := &limits{of: map[string]providerauth.Limit{"a": {providerauth.KindIOSBuild, providerauth.KindAndroidBuild}}}
	d := l.on(e.programs())
	d.BuildsPerMac = 4
	mac := func(id string) store.Mac {
		m := e.androidMac(id, 4, 64<<10)
		m.Platforms = []string{store.PlatformIOS, store.PlatformAndroid}
		e.trusted[id] = Trust{Trusted: true, OwnerUserID: "owner " + id}
		return m
	}
	a, b := mac("a"), mac("b")
	iphone, android := e.submit(d, "demo=true"), e.android(d, 4096, demo)
	if !iphone.Demo() || !android.Demo() {
		t.Fatal("they are no phones")
	}
	e.hands(d, a)
	for _, w := range []*store.Workload{iphone, android} {
		if none, err := d.NoneCan(bg, w); err != nil || !none {
			t.Errorf("with that Mac alone: %v, %v", none, err)
		}
		if kind, err := d.KindThatCould(bg, w); err != nil || kind != "" {
			t.Errorf("%q could run it, %v", kind, err)
		}
	}
	if _, why, err := d.Waiting(bg, iphone); err != nil || why != "the connected Macs take no iPhones that somebody opens" {
		t.Errorf("it waits because %q, %v", why, err)
	}
	build := e.submit(d)
	e.hands(d, a, build)
	if _, got, err := d.Poll(bg, b); err != nil || len(got) != 2 || !got[0].Build.Demo() || !got[1].Build.Demo() {
		t.Errorf("another Mac gets %+v, %v", got, err)
	}
}

// The limit is laid on a Mac that has phones: one that has not begun waits for another Mac, and one in use ends. Who
// looks at it hears that at once. A build beside them goes to its end.
func TestLimit_OfAMacThatHasPhones(t *testing.T) {
	e := newBuildEnv(t)
	l := &limits{of: map[string]providerauth.Limit{}}
	d := l.on(e.programs())
	d.BuildsPerMac = 4
	var told []string
	d.Tell = func(_ context.Context, id, mac, status, why string, _ int32) error {
		told = append(told, id+" on "+mac+" "+status+": "+why)
		return nil
	}
	m := e.androidMac("a", 4, 64<<10)
	e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "owner a"}
	android, iphone, build := e.android(d, 4096, demo), e.submit(d, "demo=true"), e.submit(d)
	attempts := map[string]*store.Assignment{}
	for _, h := range e.poll(d, m) {
		attempts[h.Build.ID] = h.Attempt
	}
	if len(attempts) != 3 {
		t.Fatalf("it gets %v", attempts)
	}
	e.report(d, attempts[android.ID], store.StatusRunning)
	e.report(d, attempts[build.ID], store.StatusRunning)

	l.of["a"] = buildsOnly
	for range 3 {
		e.elapsed += 10 * time.Second
		active, got, err := d.Poll(bg, m)
		if err != nil || len(got) != 0 || !slices.Equal(active, []string{attempts[build.ID].ID}) {
			t.Fatalf("it has %v and gets %+v, %v", active, got, err)
		}
	}
	e.want(android, store.StatusFailed)
	e.want(iphone, store.StatusQueued)
	e.want(build, store.StatusRunning)
	if want := e.now(android).Labels["build_id"] + " on a failed: the machine is not for phones any more"; !slices.Equal(told, []string{want}) {
		t.Errorf("told: %q, want %q", told, want)
	}
}

// The proxy picks among the machines that are connected. What a limited one says when it connects, says once
// more, or says over a second stream does not make it one of them.
func TestLimit_OfTheProxy(t *testing.T) {
	everything := func(id string) scheduler.ProviderSnapshot {
		return scheduler.ProviderSnapshot{ID: id, Status: "active", Platform: "macos", SupportedTypes: slices.Clone(providerauth.AllKinds), GPUEnabled: true}
	}
	l := &limits{of: map[string]providerauth.Limit{"mac": buildsOnly}}
	d := l.on(New(store.NewInMemory(), nil))
	join := func(id string) *Connection {
		c := &Connection{ProviderID: id, Snapshot: everything(id), Limit: d.LimitNow(bg, id), Send: func(*Assignment) error { return nil }}
		d.Register(c)
		return c
	}
	can := func(when string, want ...string) {
		t.Helper()
		all := d.SnapshotAll()
		if len(all) != 1 || !slices.Equal(all[0].SupportedTypes, want) {
			t.Errorf("%s: %+v, want %v", when, all, want)
		}
		for _, kind := range []string{store.TypeBandwidth, store.TypeDocker, store.TypeGPU} {
			picked := d.Scheduler.PickCandidates(all, scheduler.WorkloadRequest{Type: kind}, 5)
			if (len(picked) == 1) != slices.Contains(want, kind) {
				t.Errorf("%s, for %s: %+v", when, kind, picked)
			}
		}
	}
	first := join("mac")
	can("it connects", providerauth.KindIOSBuild)
	d.UpdateSnapshot(first, everything("mac"))
	can("it says it once more", providerauth.KindIOSBuild)
	second := join("mac")
	can("a second stream", providerauth.KindIOSBuild)
	d.UpdateSnapshot(second, everything("mac"))
	can("a second stream says it once more", providerauth.KindIOSBuild)
	if !slices.Equal(second.Snapshot.SupportedTypes, providerauth.AllKinds) {
		t.Error("the limit has changed what the machine said")
	}

	l.of["mac"] = providerauth.Limit{providerauth.KindBandwidth}
	if !d.Check(bg, second) {
		t.Error("the stream ends")
	}
	can("another limit since then", providerauth.KindBandwidth)
	l.away = errors.New("away")
	d.Check(bg, second)
	can("nobody can say it now", providerauth.KindBandwidth)
	third := join("mac")
	can("it connects while nobody can say it")
	l.away = nil
	d.Check(bg, third)
	can("somebody can", providerauth.KindBandwidth)
}

// A Mac that is there for builds alone, and that an administrator has stopped: while he says so it gets nothing, and
// after that what its limit allows. The stop does not end the limit, and the limit does not get around the stop.
func TestLimit_OfAMacThatIsStopped(t *testing.T) {
	e := newBuildEnv(t)
	l := &limits{of: map[string]providerauth.Limit{"a": buildsOnly}}
	d := l.on(e.programs())
	m := e.androidMac("a", 3, 32<<10)
	m.Platforms = []string{store.PlatformIOS, store.PlatformAndroid, store.PlatformProgram}
	m.Address, m.Program = "home", store.Offer{Processor: "amd64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}
	d.BuildsPerMac = 3
	stopped := func(is bool) {
		e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "owner a", Programs: new(true), Held: is}
	}
	stopped(false)
	runs := e.submit(d)
	e.report(d, e.hands(d, m, runs), store.StatusRunning)

	stopped(true)
	phone, android := e.submit(d), e.android(d, 4096, nil)
	program := e.run(d, "p", 1, 1, nil)
	own := e.run(d, "q", 1, 1, func(w *store.Workload) { w.SubmittedByUserID = "owner a" })
	e.hands(d, m)
	for _, w := range []*store.Workload{phone, android, program, own} {
		if got := e.now(w); got.Status != store.StatusQueued {
			t.Errorf("while it is stopped: %s", got.Status)
		}
	}
	e.want(runs, store.StatusRunning)

	stopped(false)
	e.hands(d, m, phone)
	for _, w := range []*store.Workload{android, program, own} {
		if got := e.now(w); got.Status != store.StatusQueued {
			t.Errorf("after that: %s", got.Status)
		}
	}
}
