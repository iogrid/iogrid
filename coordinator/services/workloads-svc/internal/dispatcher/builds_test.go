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

// buildEnv is one store shared by any number of workloads-svc replicas, all on
// the same clock. A restart is simply a new replica.
type buildEnv struct {
	t       *testing.T
	st      store.Store
	elapsed time.Duration
}

func newBuildEnv(t *testing.T) *buildEnv { return &buildEnv{t: t, st: store.NewInMemory()} }

func (e *buildEnv) replica(macs ...string) *D {
	d := New(e.st, nil)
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
	connectMac(d, "mac-2")
	e.sweep(d)
	if a := e.wantOneLiveAttempt(w); a.ProviderID != "mac-gone" {
		t.Fatalf("moved before its deadline, to %s", a.ProviderID)
	}
	e.elapsed = DefaultAttemptTimeout + time.Second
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

// Many replicas place, move and collect the same builds at the same time.
func TestBuild_ConcurrentReplicasNeverDoubleDispatch(t *testing.T) {
	e := newBuildEnv(t)
	d0 := e.replica("mac-gone")
	var builds []*store.Workload
	for i := 0; i < 20; i++ {
		builds = append(builds, e.submit(d0))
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
	for _, w := range builds {
		e.wantOneLiveAttempt(w)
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
