package builds_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/metering"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/webhook"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// newRestartStore returns an empty store. With the integration tag it is
// Postgres, so that every test here also runs on that
// (restart_pg_integration_test.go).
var newRestartStore = func(_ *testing.T, now func() time.Time) builds.Store {
	return ctxStore{store.NewInMemory(now)}
}

// ctxStore refuses to work for a request that has ended, as Postgres does.
type ctxStore struct{ builds.Store }

func (s ctxStore) Get(ctx context.Context, workspaceID, id string) (*builds.Build, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.Store.Get(ctx, workspaceID, id)
}

func (s ctxStore) GetByIDInternal(ctx context.Context, id string) (*builds.Build, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.Store.GetByIDInternal(ctx, id)
}

func (s ctxStore) Update(ctx context.Context, id string, mutator func(*builds.Build) error) (*builds.Build, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.Store.Update(ctx, id, mutator)
}

// unreadableStore is a database that fails to read a build.
type unreadableStore struct{ builds.Store }

func (unreadableStore) GetByIDInternal(context.Context, string) (*builds.Build, error) {
	return nil, errors.New("connection reset")
}

// restartEnv is what outlives a gateway pod: the database, workloads-svc, and
// billing. gateway() is a freshly started pod.
type restartEnv struct {
	clock  *fakeClock
	store  builds.Store
	disp   *workloadclient.InMemory
	files  *s3artifact.InMemory
	limits builds.Limits
	// android switches builds for Android on.
	android bool
	credit  *credittest.Ledger
	// owner is what providers-svc says about a Mac.
	owner func(ctx context.Context, mac string) (string, error)
	meter *metering.InMemory
	// away is what the demos say about the time in which nobody could use a phone.
	away func(from, to time.Time) (time.Duration, error)
	// shown is what they say about when it was there for whoever opened it. Without it, that is at once.
	shown func() (from, until *time.Time)
	// shownOf is the same for one of several.
	shownOf func(id string) (from, until *time.Time)
	// Called once, just before or after workloads-svc gets the next such call.
	beforeSubmit, afterSubmit, beforeLookup, afterCancel func()
	cancelErr                                            error
	cancelReason                                         string
}

// wantCharged checks what a build has cost: minutes for its Mac, once, and that both sides
// say the same. 0 is a build that ended free. The minutes of a charged one are counted; if that
// was said several times, it is the same event, which counts once by its key.
func (e *restartEnv) wantCharged(t *testing.T, id string, minutes int) {
	t.Helper()
	b, err := e.store.GetByIDInternal(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	h := e.credit.Hold(id)
	if h == nil || h.Open || h.Changes != 2 || h.ChargedMinutes != minutes || h.Charged != credittest.Price*credit.Amount(minutes) {
		t.Fatalf("billing-svc has %+v, want %d minutes charged once", h, minutes)
	}
	if b.Hold == nil || b.Hold.Open || b.Hold.Hold != h.Hold || b.SettleDue != nil {
		t.Fatalf("the build has %+v (due %v), billing-svc %+v", b.Hold, b.SettleDue, h.Hold)
	}
	var counted []metering.Event
	for _, ev := range e.meter.Events() {
		if ev.BuildID == id && !slices.Contains(counted, ev) {
			counted = append(counted, ev)
		}
	}
	if minutes == 0 && (len(counted) != 0 || h.ProviderID != "") {
		t.Fatalf("a free build: counted %+v, paid to %q", counted, h.ProviderID)
	}
	if minutes != 0 && (len(counted) != 1 || int(counted[0].BillableMinutes) != minutes || h.ProviderID != b.ProviderID) {
		t.Fatalf("counted %+v and paid to %q, want %d minutes of %s once", counted, h.ProviderID, minutes, b.ProviderID)
	}
}

// restartDispatcher is workloads-svc with the hooks of restartEnv.
type restartDispatcher struct {
	*workloadclient.InMemory
	e *restartEnv
}

func hook(f *func()) {
	if h := *f; h != nil {
		*f = nil // once
		h()
	}
}

func (d restartDispatcher) Submit(ctx context.Context, req workloadclient.SubmitRequest) (workloadclient.SubmitResponse, error) {
	hook(&d.e.beforeSubmit)
	if err := ctx.Err(); err != nil {
		return workloadclient.SubmitResponse{}, err
	}
	resp, err := d.InMemory.Submit(ctx, req)
	hook(&d.e.afterSubmit)
	if cerr := ctx.Err(); cerr != nil {
		return workloadclient.SubmitResponse{}, cerr // it arrived, the answer did not
	}
	return resp, err
}

func (d restartDispatcher) Lookup(ctx context.Context, id string) (workloadclient.State, error) {
	hook(&d.e.beforeLookup)
	return d.InMemory.Lookup(ctx, id)
}

func (d restartDispatcher) Cancel(ctx context.Context, id, reason string) error {
	if err := errors.Join(d.e.cancelErr, ctx.Err()); err != nil {
		return err
	}
	d.e.cancelReason = reason
	defer hook(&d.e.afterCancel)
	return d.InMemory.Cancel(ctx, id, reason)
}

func newRestartEnv(t *testing.T) *restartEnv {
	clock := newClock(time.Date(2026, 6, 24, 14, 0, 0, 0, time.UTC))
	ledger := credittest.New()
	ledger.Clock(clock.Now)
	return &restartEnv{
		clock: clock, store: newRestartStore(t, clock.Now),
		disp: workloadclient.NewInMemory(clock.Now), meter: metering.NewInMemory(), files: s3artifact.NewInMemory(),
		credit: ledger,
		limits: builds.Limits{Source: 1 << 20, Result: 1 << 20},
	}
}

func (e *restartEnv) gateway() *builds.Service {
	s := builds.NewService(builds.Options{
		Store: e.store, Dispatcher: restartDispatcher{e.disp, e}, Storage: e.files,
		Webhooks: webhook.NewRecorder(), Metering: e.meter, Credit: e.credit, Owner: e.owner, Now: e.clock.Now,
		Sealer: testSealer, Limits: e.limits, Android: e.android,
	})
	s.AskAboutPhones(restartPhones{e})
	return s
}

type restartPhones struct{ e *restartEnv }

func (p restartPhones) Shown(ctx context.Context, id string) (from, until *time.Time, err error) {
	if p.e.shownOf != nil {
		from, until = p.e.shownOf(id)
		return from, until, nil
	}
	if p.e.shown != nil {
		from, until = p.e.shown()
		return from, until, nil
	}
	b, err := p.e.store.GetByIDInternal(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return b.StartedAt, nil, nil
}

func (p restartPhones) Away(_ context.Context, _ string, from, to time.Time) (time.Duration, error) {
	if p.e.away == nil {
		return 0, nil
	}
	return p.e.away(from, to)
}

const queuedID = "0123456789abcdef0123456789abcdef"

// queued stores a build that no gateway got to dispatch.
func (e *restartEnv) queued(t *testing.T) {
	t.Helper()
	hold, err := e.credit.Reserve(context.Background(), credit.Order{BuildID: queuedID, WorkspaceID: "ws-1", APIKey: "key-1", TimeoutSecs: 3600})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.Create(context.Background(), &builds.Build{
		ID: queuedID, WorkspaceID: "ws-1", SubmittedByUserID: "u-1", Hold: &builds.Hold{Open: true, Hold: *hold, APIKey: "key-1"},
		GitURL: "https://github.com/example/app.git", GitRef: "main", XcodeVersion: "16.2", BuildCommand: "make",
	}, 1); err != nil {
		t.Fatal(err)
	}
}

// finished runs a build of 7 minutes on mac-1 to its end.
func (e *restartEnv) finished(t *testing.T) *builds.Build {
	t.Helper()
	b := e.submit(t)
	for _, st := range []builds.Status{builds.StatusRunning, builds.StatusSucceeded} {
		if _, err := e.gateway().UpdateStatus(context.Background(), b.ID, st, "", "mac-1", 0); err != nil {
			t.Fatal(err)
		}
		if st == builds.StatusRunning {
			e.clock.Advance(7 * time.Minute)
		}
	}
	return b
}

func (e *restartEnv) submit(t *testing.T) *builds.Build {
	t.Helper()
	b, err := e.gateway().Submit(context.Background(), "ws-1", "u-1", "free", validSubmit())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// reconcile runs one round on a new pod and returns the build afterwards.
func (e *restartEnv) reconcile(t *testing.T, id string) *builds.Build {
	t.Helper()
	if _, err := e.gateway().ReapStale(context.Background(), builds.DefaultStaleTTL); err != nil {
		t.Fatal(err)
	}
	b, err := e.store.GetByIDInternal(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The whole build happened while the gateway was away: it is caught up on and
// paid by the time it really ran, once, however many pods and pushes report it.
func TestRestart_MissedOutcomeSettlesOnce(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	started := e.clock.Now().Add(time.Minute)
	e.clock.Advance(20 * time.Minute)
	e.disp.SetState(b.ID, workloadclient.State{
		Status: "succeeded", ProviderID: "mac-1", StartedAt: started, FinishedAt: started.Add(7 * time.Minute),
	})

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		pod := e.gateway()
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = pod.ReapStale(context.Background(), builds.DefaultStaleTTL) }()
		go func() {
			defer wg.Done()
			_, _ = pod.UpdateStatus(context.Background(), b.ID, builds.StatusSucceeded, "", "mac-1", 0)
		}()
	}
	wg.Wait()

	got := e.reconcile(t, b.ID)
	if got.Status != builds.StatusSucceeded || got.ProviderID != "mac-1" || !got.StartedAt.Equal(started) {
		t.Fatalf("build = %+v", got)
	}
	e.wantCharged(t, b.ID, 7)
}

func TestRestart_MissedOutcomeIsBilledByProviderTime(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	started := e.clock.Now().Add(time.Minute)
	e.clock.Advance(50 * time.Minute)
	e.disp.SetState(b.ID, workloadclient.State{
		Status: "succeeded", ProviderID: "mac-1", StartedAt: started, FinishedAt: started.Add(7 * time.Minute),
	})
	e.reconcile(t, b.ID)
	e.wantCharged(t, b.ID, 7)
}

// Only the "running" report got lost; the final one is pushed as usual.
func TestRestart_FinalPushWithoutRunningIsStillBilled(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	started := e.clock.Now()
	e.clock.Advance(5 * time.Minute)
	e.disp.SetState(b.ID, workloadclient.State{Status: "failed", ProviderID: "mac-1", StartedAt: started})
	if _, err := e.gateway().UpdateStatus(context.Background(), b.ID, builds.StatusFailed, "", "mac-1", 65); err != nil {
		t.Fatal(err)
	}
	e.wantCharged(t, b.ID, 5)
}

// The "running" report got lost, and at the final push the start cannot be looked
// up, or the build cannot be read. Recorded now, the build would never be paid. So
// the push is refused, and the next reconcile takes the outcome over.
func TestRestart_FinalPushWithoutStartIsNotLost(t *testing.T) {
	for _, st := range []builds.Status{
		builds.StatusSucceeded, builds.StatusFailed, builds.StatusTimedOut, builds.StatusCancelled,
	} {
		for _, dbAway := range []bool{false, true} {
			e := newRestartEnv(t)
			ctx := context.Background()
			b := e.submit(t)
			started := e.clock.Now()
			e.clock.Advance(20 * time.Minute)
			e.disp.SetState(b.ID, workloadclient.State{
				Status: string(st), ProviderID: "mac-1", StartedAt: started, FinishedAt: e.clock.Now(),
			})
			db := e.store
			if dbAway {
				e.store = unreadableStore{db}
			} else {
				e.disp.FailLookups(errors.New("502 bad gateway"))
			}
			if _, err := e.gateway().UpdateStatus(ctx, b.ID, st, "", "mac-1", 0); err == nil {
				t.Fatalf("%s, database away=%v: the push was accepted without a start time", st, dbAway)
			}
			e.store = db
			if got, err := e.store.GetByIDInternal(ctx, b.ID); err != nil || got.Status != builds.StatusDispatched {
				t.Fatalf("%s: build = %+v, %v; want it still dispatched", st, got, err)
			}
			e.reconcile(t, b.ID)
			e.disp.FailLookups(nil)
			for i := 0; i < 3; i++ {
				got := e.reconcile(t, b.ID)
				if got.Status != st || got.StartedAt == nil || got.SettledAt == nil || got.SettleDue != nil {
					t.Fatalf("%s, database away=%v: build = %+v", st, dbAway, got)
				}
				// The Mac repeats its report.
				if _, err := e.gateway().UpdateStatus(ctx, b.ID, st, "", "mac-1", 0); err != nil {
					t.Fatal(err)
				}
				e.clock.Advance(2 * time.Minute)
			}
			e.wantCharged(t, b.ID, 20)
		}
	}
}

// A build that the previous release dispatched is unknown to workloads-svc under
// this id. Nothing can be read back, so the push has to count as it is.
func TestRestart_FinalPushForUnknownBuildEndsIt(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	got, err := e.gateway().UpdateStatus(context.Background(), b.ID, builds.StatusSucceeded, "", "mac-1", 0)
	if err != nil || got.Status != builds.StatusSucceeded {
		t.Fatalf("build = %+v, %v; want succeeded", got, err)
	}
}

// The gateway stopped after storing the build, before or after dispatching it.
func TestRestart_QueuedBuildIsSubmittedAgain(t *testing.T) {
	for _, known := range []bool{false, true} {
		e := newRestartEnv(t)
		ctx := context.Background()
		b := &builds.Build{
			ID: "0123456789abcdef0123456789abcdef", WorkspaceID: "ws-1", SubmittedByUserID: "u-1",
			GitURL: "https://github.com/example/app.git", GitRef: "main", XcodeVersion: "16.2",
			BuildCommand: "make",
		}
		if err := e.store.Create(ctx, b, 1); err != nil {
			t.Fatal(err)
		}
		if known {
			e.disp.SetState(b.ID, workloadclient.State{Status: "dispatched"})
		}
		if e.reconcile(t, b.ID); len(e.disp.Submissions()) != 0 {
			t.Fatal("submitted again while the first Submit may still be under way")
		}
		e.clock.Advance(2 * time.Minute)
		got := e.reconcile(t, b.ID)
		if got.Status != builds.StatusDispatched || got.ProviderAttemptID == "" {
			t.Fatalf("known=%v: build = %+v", known, got)
		}
		subs := e.disp.Submissions()
		if len(subs) != 1 || subs[0].BuildID != b.ID || subs[0].GitURL != b.GitURL || subs[0].GitRef != "main" ||
			subs[0].BuildCommand != "make" || subs[0].TartImage == "" {
			t.Fatalf("known=%v: submissions = %+v", known, subs)
		}
	}
}

// workloads-svc is still on the build, or cannot be asked: the gateway's own
// TTL (60m, less than a build may take) must not fail it.
func TestRestart_LiveBuildIsNotReaped(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	e.disp.SetState(b.ID, workloadclient.State{Status: "running", ProviderID: "mac-1", StartedAt: e.clock.Now()})
	e.clock.Advance(70 * time.Minute)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusRunning || got.ProviderID != "mac-1" {
		t.Fatalf("build = %+v, want running on mac-1", got)
	}
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusRunning {
		t.Fatalf("a build that is running was ended: %s (%s)", got.Status, got.StatusNote)
	}
	e.disp.FailLookups(errors.New("unavailable"))
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusRunning {
		t.Fatalf("ended because workloads-svc was away: %s (%s)", got.Status, got.StatusNote)
	}
	// Bounded all the same, but only when workloads-svc has given it up too (8h).
	e.clock.Advance(8 * time.Hour)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusRunning {
		t.Fatalf("ended before workloads-svc does: %s (%s)", got.Status, got.StatusNote)
	}
	e.clock.Advance(time.Hour)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusFailed {
		t.Fatalf("build = %s, want failed", got.Status)
	}
}

// Given up without a report from the provider: the customer sees why, nobody is
// paid, and a report that arrives later changes neither.
func TestRestart_AbandonedBuildIsNeverPaid(t *testing.T) {
	tracked := workloadclient.State{Status: "failed", Note: "lost contact with the provider", ExitCode: -1, Abandoned: true}
	for name, state := range map[string]*workloadclient.State{"by workloads-svc": &tracked, "by the gateway": nil} {
		e := newRestartEnv(t)
		ctx := context.Background()
		b := e.submit(t)
		if _, err := e.gateway().UpdateStatus(ctx, b.ID, builds.StatusRunning, "", "mac-1", 0); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(2 * time.Hour)
		if state != nil {
			e.disp.SetState(b.ID, *state)
		}
		got := e.reconcile(t, b.ID)
		if got.Status != builds.StatusFailed || got.StatusNote == "" {
			t.Fatalf("%s: build = %s (%q)", name, got.Status, got.StatusNote)
		}
		if state != nil && !strings.Contains(got.StatusNote, "lost contact") {
			t.Fatalf("%s: note = %q", name, got.StatusNote)
		}
		if _, err := e.gateway().UpdateStatus(ctx, b.ID, builds.StatusSucceeded, "", "mac-1", 0); !errors.Is(err, builds.ErrInvalidTransition) {
			t.Fatalf("%s: late report: err = %v, want ErrInvalidTransition", name, err)
		}
		e.clock.Advance(time.Hour)
		if got := e.reconcile(t, b.ID); got.SettleDue != nil || got.SettledAt == nil || got.WithdrawDue {
			t.Fatalf("%s: not finished with: %+v", name, got)
		}
		e.wantCharged(t, b.ID, 0)
	}
}

// #811 holds for the read-back too, and such a build still ends.
func TestRestart_SchedulerPausedIsNotAdopted(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submit(t)
	e.disp.SetState(b.ID, workloadclient.State{Status: "rejected", Note: "scheduler_paused", ExitCode: -1})
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusDispatched {
		t.Fatalf("build = %s, want dispatched", got.Status)
	}
	e.clock.Advance(11 * time.Hour)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusFailed {
		t.Fatalf("build = %s, want failed", got.Status)
	}
}

// workloads-svc is being updated, or slow, just when a build is handed over. That used
// to end the build, also after an upload of an hour, and the customer read the address
// that was called.
func TestSubmit_WorkloadsAwayKeepsTheBuild(t *testing.T) {
	for _, away := range []error{errors.New("dial tcp 10.0.0.7:8080: connect: connection refused"), context.DeadlineExceeded} {
		for _, req := range []builds.SubmitRequest{validSubmit(), uploadRequest()} {
			e := newRestartEnv(t)
			e.disp.FailNextSubmit(away)
			b := e.submitted(t, req)
			if req.Source == builds.SourceUpload {
				var err error
				if b, err = e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("code"), -1, strings.NewReader("code")); err != nil {
					t.Fatal(err)
				}
			}
			v := e.gateway().Views(bg, b)[0]
			if v.Status != builds.StatusQueued || v.WaitingReason == "" || strings.Contains(v.WaitingReason+v.StatusNote, "10.0.0.7") {
				t.Fatalf("%v: build = %s, %q, %q", away, v.Status, v.WaitingReason, v.StatusNote)
			}
			if !errors.Is(away, context.DeadlineExceeded) { // it is not just slow
				e.disp.FailLookups(away)
				e.clock.Advance(10 * time.Hour)
				if got := e.reconcile(t, b.ID); got.Status != builds.StatusQueued {
					t.Fatalf("while it is away the build is %s (%q)", got.Status, got.StatusNote)
				}
				e.disp.FailLookups(nil)
			}
			e.clock.Advance(2 * time.Minute)
			if got := e.reconcile(t, b.ID); got.Status != builds.StatusDispatched || len(e.disp.Submissions()) != 1 {
				t.Fatalf("%v: build = %s (%q), %d submissions", away, got.Status, got.StatusNote, len(e.disp.Submissions()))
			}
		}
	}
}

// Taken back all the same: the customer is told "rejected", so no provider may pick
// it up.
func TestSubmit_RejectedBuildIsWithdrawn(t *testing.T) {
	e := newRestartEnv(t)
	e.disp.FailNextSubmit(workloadclient.ErrRefused)
	b := e.submit(t)
	if b.Status != builds.StatusRejected {
		t.Fatalf("build = %s", b.Status)
	}
	if c := e.disp.Cancels(); len(c) != 1 || c[0] != b.ID {
		t.Fatalf("cancels = %v, want %s", c, b.ID)
	}
}

// The customer gives up waiting while workloads-svc hangs, before or after it has
// got the submission, and submits again later. They never learned the id of the
// first build, so it must not run: only the second one does.
func TestSubmit_ClientGoneEndsBuild(t *testing.T) {
	for _, arrived := range []bool{false, true} {
		e := newRestartEnv(t)
		ctx, hangUp := context.WithCancel(context.Background())
		first := 0
		if arrived {
			first = 1
			e.afterSubmit = hangUp
		} else {
			e.beforeSubmit = hangUp
		}
		gone, err := e.gateway().Submit(ctx, "ws-1", "u-1", "free", validSubmit())
		if err != nil {
			t.Fatalf("arrived=%v: %v", arrived, err)
		}
		got, err := e.store.GetByIDInternal(context.Background(), gone.ID)
		if err != nil || got.Status != builds.StatusRejected || got.FinishedAt == nil {
			t.Fatalf("arrived=%v: build = %+v, %v; want rejected", arrived, got, err)
		}
		// It is taken back at once if it is there, else once it can no longer come.
		if c := e.disp.Cancels(); len(c) != 1 || c[0] != gone.ID || got.WithdrawDue == arrived {
			t.Fatalf("arrived=%v: cancels = %v, withdrawal outstanding = %v", arrived, c, got.WithdrawDue)
		}
		again := e.submit(t)
		for i := 0; i < 3; i++ {
			e.clock.Advance(2 * time.Minute)
			if got := e.reconcile(t, gone.ID); got.Status != builds.StatusRejected || got.WithdrawDue {
				t.Fatalf("arrived=%v: build = %s, withdrawal outstanding = %v", arrived, got.Status, got.WithdrawDue)
			}
		}
		if subs := e.disp.Submissions(); len(subs) != first+1 || subs[first].BuildID != again.ID {
			t.Fatalf("arrived=%v: submissions = %+v, want only %s besides", arrived, subs, again.ID)
		}
	}
}

// wantCancelled checks that the build is cancelled for good: whatever happens
// from here on, no provider gets it and nobody is paid.
func (e *restartEnv) wantCancelled(t *testing.T, submissions int) {
	t.Helper()
	for i := 0; i < 4; i++ {
		got := e.reconcile(t, queuedID)
		if got.Status != builds.StatusCancelled || got.FinishedAt == nil {
			t.Fatalf("build = %s (%s), want cancelled", got.Status, got.StatusNote)
		}
		if n := len(e.disp.Submissions()); n != submissions {
			t.Fatalf("%d submissions, want %d", n, submissions)
		}
		e.clock.Advance(2 * time.Minute)
	}
	e.wantCharged(t, queuedID, 0)
	if open, err := e.store.ListOpen(context.Background()); err != nil || len(open) != 0 {
		t.Fatalf("still open: %+v, %v", open, err)
	}
}

// The customer cancels a build that no gateway has dispatched yet. Before, the
// next reconcile submitted it, and it was run and settled.
func TestCancel_QueuedBuildIsNeverSubmitted(t *testing.T) {
	e := newRestartEnv(t)
	e.queued(t)
	b, err := e.gateway().Cancel(context.Background(), "ws-1", queuedID, "customer")
	if err != nil || b.Status != builds.StatusCancelled || !strings.Contains(b.StatusNote, "customer") {
		t.Fatalf("cancel: %+v, %v", b, err)
	}
	if _, err := e.gateway().Cancel(context.Background(), "ws-1", queuedID, "customer"); !errors.Is(err, workloadclient.ErrAlreadyTerminal) {
		t.Fatalf("second cancel: %v, want ErrAlreadyTerminal", err)
	}
	if got := e.reconcile(t, queuedID); !got.WithdrawDue {
		t.Fatal("a submission that is still under way would go unnoticed")
	}
	e.clock.Advance(2 * time.Minute)
	e.wantCancelled(t, 0)
}

// The cancellation comes after the reconcile has read the build and before it
// submits it.
func TestCancel_DuringReconcile(t *testing.T) {
	e := newRestartEnv(t)
	e.queued(t)
	e.clock.Advance(2 * time.Minute)
	e.beforeLookup = func() {
		if _, err := e.gateway().Cancel(context.Background(), "ws-1", queuedID, "customer"); err != nil {
			t.Error(err)
		}
	}
	e.wantCancelled(t, 0)
}

// The cancellation overtakes a submission that is already on its way to
// workloads-svc. It arrives there, so it has to be taken back, also if
// workloads-svc cannot be reached just then.
func TestCancel_OvertakesSubmission(t *testing.T) {
	for _, down := range []bool{false, true} {
		e := newRestartEnv(t)
		e.queued(t)
		e.clock.Advance(2 * time.Minute)
		e.beforeSubmit = func() {
			if _, err := e.gateway().Cancel(context.Background(), "ws-1", queuedID, "customer"); err != nil {
				t.Error(err)
			}
			if down {
				e.cancelErr = errors.New("unavailable")
			}
		}
		if got := e.reconcile(t, queuedID); got.Status != builds.StatusCancelled || got.WithdrawDue != down {
			t.Fatalf("down=%v: build = %s, withdrawal outstanding = %v", down, got.Status, got.WithdrawDue)
		}
		e.cancelErr = nil
		e.wantCancelled(t, 1)
		// Twice before the submission arrived, once after.
		if n := len(e.disp.Cancels()); n != 3 {
			t.Fatalf("down=%v: workloads-svc was told %d times, want 3", down, n)
		}
	}
}

// The submission arrives, and is noted, between the two steps of Cancel.
func TestCancel_SubmissionArrivesMeanwhile(t *testing.T) {
	e := newRestartEnv(t)
	e.queued(t)
	e.clock.Advance(2 * time.Minute)
	e.afterCancel = func() { e.reconcile(t, queuedID) }
	b, err := e.gateway().Cancel(context.Background(), "ws-1", queuedID, "customer")
	if err != nil || b.Status != builds.StatusCancelled {
		t.Fatalf("cancel: %+v, %v", b, err)
	}
	if n := len(e.disp.Cancels()); n != 2 {
		t.Fatalf("workloads-svc was told %d times by now, want 2: a Mac could start the build", n)
	}
	e.wantCancelled(t, 1)
}

// A rejected build is withdrawn, however long that takes.
func TestSubmit_WithdrawalIsRetried(t *testing.T) {
	e := newRestartEnv(t)
	e.disp.FailNextSubmit(workloadclient.ErrRefused)
	e.cancelErr = errors.New("unavailable")
	b := e.submit(t)
	for i := 0; i < 3; i++ {
		e.clock.Advance(time.Hour)
		if got := e.reconcile(t, b.ID); got.Status != builds.StatusRejected || !got.WithdrawDue {
			t.Fatalf("build = %s, withdrawal outstanding = %v", got.Status, got.WithdrawDue)
		}
	}
	e.cancelErr = nil
	if got := e.reconcile(t, b.ID); got.WithdrawDue || len(e.disp.Cancels()) != 1 {
		t.Fatalf("withdrawal outstanding = %v, cancels = %v", got.WithdrawDue, e.disp.Cancels())
	}
}

// billing-svc is away when the build ends, or its answer gets lost. The charge is repeated
// until it is accepted, always with the same numbers, and counts once.
func TestCharge_IsRetriedUntilAccepted(t *testing.T) {
	for _, arrives := range []bool{false, true} {
		e := newRestartEnv(t)
		e.credit.Lose(func(step, _ string, done bool) error {
			if step == credittest.Close && done == arrives {
				return errors.New("connection reset")
			}
			return nil
		})
		b := e.finished(t)
		if n := e.credit.Calls(credittest.Close); n != 1 {
			t.Fatalf("asked %d times at the end of the build, want 1", n)
		}
		e.reconcile(t, b.ID)
		if n := e.credit.Calls(credittest.Close); n != 1 {
			t.Fatal("tried again at once")
		}
		for i := 2; i <= 4; i++ {
			e.clock.Advance(time.Minute)
			got := e.reconcile(t, b.ID)
			if n := e.credit.Calls(credittest.Close); got.SettleDue == nil || got.SettledAt != nil || !got.Hold.Open || n != i {
				t.Fatalf("round %d: due %v, settled %v, credit %+v, %d tries", i, got.SettleDue, got.SettledAt, got.Hold, n)
			}
		}
		e.credit.Lose(nil)
		e.clock.Advance(time.Minute)

		// Several replicas do this at once: one of them asks.
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			pod := e.gateway()
			wg.Add(1)
			go func() { defer wg.Done(); _, _ = pod.ReapStale(context.Background(), 0) }()
		}
		wg.Wait()
		for i := 0; i < 3; i++ {
			if got := e.reconcile(t, b.ID); got.SettleDue != nil || got.SettledAt == nil || got.Status != builds.StatusSucceeded {
				t.Fatalf("build = %+v", got)
			}
			e.clock.Advance(time.Hour)
		}
		if n := e.credit.Calls(credittest.Close); n != 5 {
			t.Fatalf("%d tries, want 5", n)
		}
		e.wantCharged(t, b.ID, 7)
		if a := e.credit.Alarms(); len(a) != 0 {
			t.Fatalf("alarms: %v", a)
		}
	}
}
