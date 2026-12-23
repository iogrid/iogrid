package dispatcher

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// freshStore returns an empty store and a function that opens it once more, as
// another replica does. With the integration tag it is Postgres, so that every
// test in this file also runs on that (builds_pg_integration_test.go).
var freshStore = func(*testing.T) (store.Store, func() store.Store) {
	st := store.NewInMemory()
	return st, func() store.Store { return st }
}

// buildEnv is one store shared by any number of workloads-svc replicas, all on
// the same clock. A restart is simply a new replica.
type buildEnv struct {
	t       *testing.T
	st      store.Store
	open    func() store.Store
	elapsed time.Duration
}

func newBuildEnv(t *testing.T) *buildEnv {
	st, open := freshStore(t)
	return &buildEnv{t: t, st: st, open: open}
}

func (e *buildEnv) replica(macs ...string) *D {
	d := New(e.open(), nil)
	d.now = func() time.Time { return time.Now().UTC().Add(e.elapsed) }
	for _, id := range macs {
		connectMac(d, id)
	}
	return d
}

func connectMac(d *D, id string) {
	d.Register(&Connection{
		ProviderID: id,
		Snapshot: scheduler.ProviderSnapshot{
			ID: id, Status: "active", State: "SCHEDULER_STATE_ACTIVE",
			SupportedTypes: []string{store.TypeIOSBuild}, IOSBuildEnabled: true, Platform: "macos",
		},
		Send: func(*Assignment) error { return nil },
	})
}

func (e *buildEnv) submit(d *D) *store.Workload {
	e.t.Helper()
	w := &store.Workload{
		ID: uuid.NewString(), Type: store.TypeIOSBuild, SubmittedAt: d.now(),
		IOSBuild: &store.IOSBuildSpec{RepoURL: "https://example.com/app.git", BuildCommand: "make"},
	}
	if err := e.st.CreateWorkload(context.Background(), w); err != nil {
		e.t.Fatal(err)
	}
	_, _ = d.TryAssign(context.Background(), w)
	return w
}

func (e *buildEnv) sweep(d *D) {
	e.t.Helper()
	if err := d.Sweep(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *buildEnv) poll(mac string) []*store.Assignment {
	e.t.Helper()
	got, err := e.st.DeliverAssignments(context.Background(), mac)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func (e *buildEnv) want(w *store.Workload, status store.Status) *store.Workload {
	e.t.Helper()
	got, err := e.st.GetWorkload(context.Background(), w.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if got.Status != status {
		e.t.Fatalf("build is %q, want %q (result %+v)", got.Status, status, got.Result)
	}
	return got
}

// wantOneLiveAttempt fails if two providers could run the build at once.
func (e *buildEnv) wantOneLiveAttempt(w *store.Workload) *store.Assignment {
	e.t.Helper()
	all, _ := e.st.AssignmentsForWorkload(context.Background(), w.ID)
	var live []*store.Assignment
	for _, a := range all {
		if !a.LatestStatus.Terminal() {
			live = append(live, a)
		}
	}
	if len(live) != 1 {
		e.t.Fatalf("%d live attempts of %d, want exactly 1", len(live), len(all))
	}
	return live[0]
}

// The provider keeps building while workloads-svc is replaced, then reports.
func TestBuild_ContinuesAcrossRestart(t *testing.T) {
	e := newBuildEnv(t)
	ctx := context.Background()
	d := e.replica("mac-1")
	w := e.submit(d)
	a := e.poll("mac-1")[0]
	if err := d.Report(ctx, w.ID, a.ID, store.StatusRunning, "", nil); err != nil {
		t.Fatal(err)
	}

	d2 := e.replica("mac-2") // a new process, and another Mac is the first to connect
	e.elapsed = 10 * time.Minute
	e.sweep(d2)
	e.want(w, store.StatusRunning)
	if got := e.wantOneLiveAttempt(w); got.ID != a.ID {
		t.Fatal("the running build was dispatched again")
	}
	if err := d2.Report(ctx, w.ID, a.ID, store.StatusSucceeded, "", &store.Result{}); err != nil {
		t.Fatal(err)
	}
	if got := e.want(w, store.StatusSucceeded); got.Result.Abandoned || got.StartedAt.IsZero() {
		t.Fatalf("result %+v, started %v", got.Result, got.StartedAt)
	}
}

// Submitted while no Mac is connected (they reconnect after a restart): the
// build waits, and is refused with a reason if none ever comes.
func TestBuild_WaitsForProvider(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	placed, never := e.submit(d), (*store.Workload)(nil)
	e.want(placed, store.StatusQueued)
	e.elapsed = time.Minute
	connectMac(d, "mac-1")
	e.sweep(d)
	e.want(placed, store.StatusDispatched)
	if got := e.poll("mac-1"); len(got) != 1 {
		t.Fatalf("mac-1 collects %d builds, want 1", len(got))
	}

	d = e.replica()
	never = e.submit(d)
	e.sweep(d)
	e.elapsed += PlaceWithin - time.Second
	e.sweep(d)
	e.want(never, store.StatusQueued)
	e.elapsed += time.Second
	e.sweep(d)
	got := e.want(never, store.StatusRejected)
	if !got.Result.Abandoned || !strings.Contains(got.Result.Note, "no Mac provider") || !got.StartedAt.IsZero() {
		t.Fatalf("result %+v", got.Result)
	}
}

// Dispatched to a Mac that went away before it collected the build: another one
// gets it, and the first can no longer collect it.
func TestBuild_UncollectedMovesToAnotherProvider(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica("mac-gone")
	w := e.submit(d)
	stays := func(d *D, why string) {
		t.Helper()
		e.sweep(d)
		if a := e.wantOneLiveAttempt(w); a.ProviderID != "mac-gone" {
			t.Fatalf("moved to %s %s", a.ProviderID, why)
		}
	}
	e.sweep(d)
	e.elapsed = DefaultAttemptTimeout + time.Second
	stays(d, "although no other Mac is connected")
	e.elapsed = 2 * SweepInterval
	connectMac(d, "mac-2")
	stays(d, "before its deadline")
	e.elapsed = DefaultAttemptTimeout + time.Second
	stays(e.replica("mac-2"), "by a replica that has just started: the Mac may be about to poll")
	e.sweep(d)
	if a := e.wantOneLiveAttempt(w); a.ProviderID != "mac-2" {
		t.Fatalf("still with %s", a.ProviderID)
	}
	if got := e.poll("mac-gone"); len(got) != 0 {
		t.Fatal("two providers can collect the same build")
	}
	if got := e.poll("mac-2"); len(got) != 1 {
		t.Fatalf("mac-2 collects %d builds, want 1", len(got))
	}
}

// A Mac that has collected the build may be running it, whatever it reported.
// It never goes to a second one; if the Mac stays away, the build fails.
func TestBuild_CollectedNeverMovesAndFailsWhenProviderIsGone(t *testing.T) {
	for _, running := range []bool{false, true} {
		e := newBuildEnv(t)
		ctx := context.Background()
		d := e.replica("mac-1")
		w := e.submit(d)
		a := e.poll("mac-1")[0]
		if running {
			if err := d.Report(ctx, w.ID, a.ID, store.StatusRunning, "", nil); err != nil {
				t.Fatal(err)
			}
		}
		connectMac(d, "mac-2")
		e.sweep(d)
		for e.elapsed < ProviderSilentLimit-time.Minute {
			e.elapsed += time.Minute
			e.sweep(d)
			if got := e.wantOneLiveAttempt(w); got.ID != a.ID {
				t.Fatalf("running=%v: collected build was given to %s", running, got.ProviderID)
			}
		}
		e.elapsed += time.Minute
		e.sweep(d)
		got := e.want(w, store.StatusFailed)
		if !got.Result.Abandoned || !strings.Contains(got.Result.Note, "lost contact") {
			t.Fatalf("result %+v", got.Result)
		}

		// It comes back after all: refused, the recorded outcome stands.
		if err := d.Report(ctx, w.ID, a.ID, store.StatusSucceeded, "", &store.Result{}); !errors.Is(err, store.ErrInvalidState) {
			t.Fatalf("late report: err = %v, want ErrInvalidState", err)
		}
		if got := e.want(w, store.StatusFailed); !got.Result.Abandoned {
			t.Fatal("late report replaced the result")
		}
	}
}

// The Mac polls on, but its daemon restarted and forgot the build.
func TestBuild_TimesOutWhenLiveProviderNeverReports(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica("mac-1")
	w := e.submit(d)
	a := e.poll("mac-1")[0]
	if err := d.Report(context.Background(), w.ID, a.ID, store.StatusRunning, "", nil); err != nil {
		t.Fatal(err)
	}
	e.sweep(d)
	for _, step := range []struct {
		at   time.Duration
		want store.Status
	}{{MaxBuildTime - time.Minute, store.StatusRunning}, {MaxBuildTime + time.Minute, store.StatusTimedOut}} {
		e.elapsed = step.at
		_ = e.st.UpdateAttempt(context.Background(), w.ID, a.ID, func(_ *store.Workload, a *store.Assignment) (*store.Assignment, error) {
			a.LastSeenAt = d.now()
			return a, nil
		})
		e.sweep(d)
		e.want(w, step.want)
	}
}

// After an outage every "last seen" is old. The providers get the time to
// report before anything is given up.
func TestBuild_NothingGivenUpRightAfterRestart(t *testing.T) {
	e := newBuildEnv(t)
	ctx := context.Background()
	d := e.replica("mac-1")
	w := e.submit(d)
	a := e.poll("mac-1")[0]
	if err := d.Report(ctx, w.ID, a.ID, store.StatusRunning, "", nil); err != nil {
		t.Fatal(err)
	}
	e.elapsed = 2 * time.Hour // workloads-svc was away
	d = e.replica()
	e.sweep(d)
	e.elapsed += RestartGrace - time.Second
	e.sweep(d)
	e.want(w, store.StatusRunning)
	if err := d.Report(ctx, w.ID, a.ID, store.StatusSucceeded, "", &store.Result{}); err != nil {
		t.Fatalf("report after the outage: %v", err)
	}
	e.sweep(d)
	e.want(w, store.StatusSucceeded)
}

// The "running" report got lost: the start is when the Mac collected the build,
// otherwise the build could not be billed. A repeated final report is fine.
func TestBuild_ReportWithoutRunning(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica("mac-1")
	w := e.submit(d)
	a := e.poll("mac-1")[0]
	e.elapsed = 7 * time.Minute
	for i := 0; i < 2; i++ {
		if err := d.Report(context.Background(), w.ID, a.ID, store.StatusSucceeded, "", &store.Result{}); err != nil {
			t.Fatalf("report %d: %v", i+1, err)
		}
		e.elapsed += time.Minute
	}
	got := e.want(w, store.StatusSucceeded)
	if took := got.FinishedAt.Sub(got.StartedAt).Round(time.Minute); took != 7*time.Minute {
		t.Fatalf("build took %s, want 7m", took)
	}
}

// The poll gets in between Sweep's decision to move a build and the move.
func TestBuild_ReleaseLosesAgainstPoll(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica("mac-1")
	w := e.submit(d)
	a := e.poll("mac-1")[0]
	if err := d.releaseBuild(context.Background(), w.ID, a.ID, "late"); !errors.Is(err, errUnchanged) {
		t.Fatalf("a collected build was released: %v", err)
	}
	e.wantOneLiveAttempt(w)
}

// Many replicas place, move and collect the same builds at the same time. Half
// of the builds are with a Mac that went away, half have no provider yet.
func TestBuild_ConcurrentReplicasNeverDoubleDispatch(t *testing.T) {
	e := newBuildEnv(t)
	d0, none := e.replica("mac-gone"), e.replica()
	var builds []*store.Workload
	for i := 0; i < 10; i++ {
		builds = append(builds, e.submit(d0), e.submit(none))
	}
	macs := []string{"mac-1", "mac-2", "mac-3", "mac-4", "mac-5"}
	var replicas []*D
	for _, m := range macs {
		d := e.replica(m)
		e.sweep(d)
		replicas = append(replicas, d)
	}
	e.elapsed = DefaultAttemptTimeout + time.Second

	collected := make([][]*store.Assignment, len(macs)+1)
	var wg sync.WaitGroup
	for i, d := range replicas {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for n := 0; n < 20; n++ {
				_ = d.Sweep(context.Background())
			}
		}()
		go func() {
			defer wg.Done()
			for n := 0; n < 20; n++ {
				got, _ := e.st.DeliverAssignments(context.Background(), macs[i])
				collected[i] = append(collected[i], got...)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		collected[len(macs)], _ = e.st.DeliverAssignments(context.Background(), "mac-gone")
	}()
	wg.Wait()

	holder := map[string]string{}
	for _, got := range collected {
		for _, a := range got {
			if other, ok := holder[a.WorkloadID]; ok && other != a.ProviderID {
				t.Fatalf("build %s was collected by %s and %s", a.WorkloadID, other, a.ProviderID)
			}
			holder[a.WorkloadID] = a.ProviderID
		}
	}
	for i, w := range builds {
		e.wantOneLiveAttempt(w)
		// The second kind had no attempt to take back, so it has only one.
		if all, _ := e.st.AssignmentsForWorkload(context.Background(), w.ID); len(all) > 2-i%2 {
			t.Errorf("build %d was dispatched %d times", i, len(all))
		}
	}
}

// The gateway submits a build again when it cannot tell whether it did.
func TestBuild_SecondSubmitKeepsTheAttempt(t *testing.T) {
	e := newBuildEnv(t)
	w := e.submit(e.replica("mac-1"))
	first := e.wantOneLiveAttempt(w)
	got, err := e.replica("mac-2").TryAssign(context.Background(), w)
	if err != nil || got.ID != first.ID || got.ProviderID != "mac-1" {
		t.Fatalf("second submit: %+v, %v; want attempt %s", got, err, first.ID)
	}
	e.wantOneLiveAttempt(w)
}

func TestBuild_CancelledIsNotCollected(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica("mac-1")
	w := e.submit(d)
	if err := e.st.CancelWorkload(context.Background(), w.ID, "customer"); err != nil {
		t.Fatal(err)
	}
	if got := e.poll("mac-1"); len(got) != 0 {
		t.Fatal("a cancelled build is still handed out")
	}
	e.elapsed = time.Hour
	e.sweep(d)
	e.want(w, store.StatusCancelled)
}

// Whatever ended the attempt of a build, and however little of that reached the
// build itself, no other Mac gets it. (Before, each of these ran a second time.)
func TestBuild_EndedAttemptIsNeverDispatchedAgain(t *testing.T) {
	for _, tc := range []struct {
		build, attempt store.Status
		collected      bool
	}{
		{store.StatusRunning, store.StatusSucceeded, true},
		{store.StatusRunning, store.StatusFailed, true},
		{store.StatusDispatched, store.StatusSucceeded, false}, // collected from a pod of the previous release
		{store.StatusDispatched, store.StatusRejected, true},
		{store.StatusDispatched, store.StatusRejected, false},
		{store.StatusQueued, store.StatusTimedOut, false},
		{store.StatusQueued, store.StatusRejected, true},
	} {
		e := newBuildEnv(t)
		ctx := context.Background()
		w := e.submit(e.replica("mac-1"))
		a := e.wantOneLiveAttempt(w)
		seen := a.CreatedAt.Add(4 * time.Minute)
		if err := e.st.UpdateAttempt(ctx, w.ID, a.ID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
			w.Status, w.StartedAt = tc.build, a.CreatedAt
			a.LatestStatus = tc.attempt
			if tc.collected {
				a.DeliveredAt, a.LastSeenAt = a.CreatedAt, seen
			}
			return a, nil
		}); err != nil {
			t.Fatal(err)
		}
		e.elapsed = time.Minute
		d := e.replica("mac-1", "mac-2")
		_, _ = d.TryAssign(ctx, w) // the build-gateway submits it once more
		e.sweep(d)
		e.sweep(d)
		got := e.want(w, tc.attempt)
		if all, _ := e.st.AssignmentsForWorkload(ctx, w.ID); len(all) != 1 {
			t.Errorf("%+v: %d attempts, want 1", tc, len(all))
		}
		if len(e.poll("mac-1"))+len(e.poll("mac-2")) != 0 {
			t.Errorf("%+v: handed to a Mac again", tc)
		}
		// Settled for the time it was really there, or not at all.
		if got.Result == nil || got.Result.Abandoned == tc.collected || (tc.collected && !got.FinishedAt.Equal(seen)) {
			t.Errorf("%+v: finished %v, result %+v", tc, got.FinishedAt, got.Result)
		}
	}
}

// A build that is marked as dispatched but has no attempt at all: it is unknown
// who has it, so it is not placed, but it ends.
func TestBuild_DispatchedWithoutAttemptIsNotPlaced(t *testing.T) {
	e := newBuildEnv(t)
	w := e.submit(e.replica())
	if err := e.st.UpdateWorkloadStatus(context.Background(), w.ID, store.StatusDispatched, ""); err != nil {
		t.Fatal(err)
	}
	d := e.replica("mac-1")
	e.elapsed = time.Minute
	e.sweep(d)
	if all, _ := e.st.AssignmentsForWorkload(context.Background(), w.ID); len(all) != 0 {
		t.Fatalf("%d attempts, want none", len(all))
	}
	e.elapsed = PlaceWithin + time.Second
	e.sweep(d)
	e.want(w, store.StatusRejected)
}

// One replica takes a build back, another one with a slower clock places it. The
// new attempt has to be the one that counts.
func TestBuild_PlacedByReplicaWithSlowerClock(t *testing.T) {
	e := newBuildEnv(t)
	fast, slow := e.replica(), e.replica("mac-2")
	fast.now = func() time.Time { return time.Now().UTC().Add(e.elapsed + 3*time.Second) }
	connectMac(fast, "mac-1")
	fast.ConnectionByProviderID("mac-1").Send = func(*Assignment) error { return errors.New("stream closed") }
	w := e.submit(fast)
	e.want(w, store.StatusQueued)
	if _, err := slow.TryAssign(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	e.elapsed = 20 * time.Second
	e.sweep(slow)
	e.want(w, store.StatusDispatched)
	if a := e.wantOneLiveAttempt(w); a.ProviderID != "mac-2" {
		t.Fatalf("live attempt is with %s", a.ProviderID)
	}
}

// Declining is for a build that has not started.
func TestBuild_RunningCannotBeDeclined(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica("mac-1", "mac-2")
	w := e.submit(d)
	a := e.wantOneLiveAttempt(w)
	e.poll(a.ProviderID)
	if err := d.Report(context.Background(), w.ID, a.ID, store.StatusRunning, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Report(context.Background(), w.ID, a.ID, store.StatusRejected, "busy", nil); !errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("err = %v, want ErrInvalidState", err)
	}
	e.elapsed = time.Minute
	e.sweep(d)
	if got := e.wantOneLiveAttempt(w); got.ID != a.ID || got.LatestStatus != store.StatusRunning {
		t.Fatalf("live attempt = %+v", got)
	}
}

// The provider reports the very status that the sweep has already written. That is
// no repetition of an accepted report: the build stays given up, and unpaid.
func TestBuild_GivenUpIsNotConfirmedByLateReport(t *testing.T) {
	for _, tc := range []struct {
		after time.Duration
		polls bool // the Mac is still there, only the build is not
		want  store.Status
	}{
		{ProviderSilentLimit, false, store.StatusFailed},
		{MaxBuildTime, true, store.StatusTimedOut},
	} {
		e := newBuildEnv(t)
		ctx := context.Background()
		d := e.replica("mac-1")
		w := e.submit(d)
		a := e.poll("mac-1")[0]
		if err := d.Report(ctx, w.ID, a.ID, store.StatusRunning, "", nil); err != nil {
			t.Fatal(err)
		}
		e.sweep(d)
		e.elapsed = tc.after + time.Minute
		if tc.polls {
			if err := e.st.UpdateAttempt(ctx, w.ID, a.ID, func(_ *store.Workload, a *store.Assignment) (*store.Assignment, error) {
				a.LastSeenAt = d.now()
				return a, nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		e.sweep(d)
		e.want(w, tc.want)
		if err := d.Report(ctx, w.ID, a.ID, tc.want, "", &store.Result{ExitCode: 65}); !errors.Is(err, store.ErrInvalidState) {
			t.Fatalf("late %q: err = %v, want ErrInvalidState", tc.want, err)
		}
		if got := e.want(w, tc.want); !got.Result.Abandoned || got.Result.ExitCode != -1 {
			t.Fatalf("late %q replaced the result: %+v", tc.want, got.Result)
		}
	}
}

// An attempt taken back from mac-1 is stored as rejected. If mac-1 then declines
// it, that must not end the build, which mac-2 has by now. A Mac that has really
// declined its attempt may repeat that.
func TestBuild_ReleasedAttemptCannotBeDeclined(t *testing.T) {
	e := newBuildEnv(t)
	ctx := context.Background()
	d := e.replica("mac-1")
	w := e.submit(d)
	first := e.wantOneLiveAttempt(w)
	if err := d.releaseBuild(ctx, w.ID, first.ID, "late"); err != nil {
		t.Fatal(err)
	}
	d2 := e.replica("mac-2")
	if _, err := d2.TryAssign(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := d.Report(ctx, w.ID, first.ID, store.StatusRejected, "busy", nil); !errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("declining a released attempt: err = %v, want ErrInvalidState", err)
	}
	e.want(w, store.StatusDispatched)
	second := e.wantOneLiveAttempt(w)
	if second.ProviderID != "mac-2" {
		t.Fatalf("live attempt is with %s", second.ProviderID)
	}
	for i := 0; i < 2; i++ {
		if err := d2.Report(ctx, w.ID, second.ID, store.StatusRejected, "busy", nil); err != nil {
			t.Fatalf("mac-2 declines, report %d: %v", i+1, err)
		}
	}
	e.want(w, store.StatusRejected)
}
