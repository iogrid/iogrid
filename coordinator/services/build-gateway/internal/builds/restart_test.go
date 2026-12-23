package builds_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/gridsettle"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/metering"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/webhook"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// restartEnv is what outlives a gateway pod: the database, workloads-svc, and
// billing. gateway() is a freshly started pod.
type restartEnv struct {
	clock *fakeClock
	store *store.InMemory
	disp  *workloadclient.InMemory
	mu    sync.Mutex
	paid  []gridsettle.BuildSettleInput
	meter *metering.InMemory
}

func (e *restartEnv) SettleBuild(_ context.Context, in gridsettle.BuildSettleInput) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.paid = append(e.paid, in)
	return nil
}

func newRestartEnv() *restartEnv {
	clock := newClock(time.Date(2026, 6, 24, 14, 0, 0, 0, time.UTC))
	return &restartEnv{
		clock: clock, store: store.NewInMemory(clock.Now),
		disp: workloadclient.NewInMemory(clock.Now), meter: metering.NewInMemory(),
	}
}

func (e *restartEnv) gateway() *builds.Service {
	return builds.NewService(builds.Options{
		Store: e.store, Dispatcher: e.disp, Storage: s3artifact.NewInMemory(e.clock.Now, ""),
		Webhooks: webhook.NewRecorder(), Metering: e.meter, GridSettle: e, Now: e.clock.Now,
		Wallets: fixedWallet{"customer"}, ProviderWallets: fixedProviderWallet{"provider"},
	})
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
	e := newRestartEnv()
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
	if len(e.paid) != 1 || len(e.meter.Events()) != 1 {
		t.Fatalf("settled %d times, metered %d times, want once each", len(e.paid), len(e.meter.Events()))
	}
	if e.paid[0].ProviderWallet != "provider" || e.paid[0].AttemptID != b.ProviderAttemptID {
		t.Fatalf("settled %+v", e.paid[0])
	}
}

func TestRestart_MissedOutcomeIsBilledByProviderTime(t *testing.T) {
	e := newRestartEnv()
	b := e.submit(t)
	started := e.clock.Now().Add(time.Minute)
	e.clock.Advance(50 * time.Minute)
	e.disp.SetState(b.ID, workloadclient.State{
		Status: "succeeded", ProviderID: "mac-1", StartedAt: started, FinishedAt: started.Add(7 * time.Minute),
	})
	e.reconcile(t, b.ID)
	want := gridsettle.BillableToAtomic(7, gridsettle.DefaultRatePerMinuteAtomic)
	if len(e.paid) != 1 || e.paid[0].ConsumedAtomic != want {
		t.Fatalf("settled %+v, want one settlement of 7 minutes", e.paid)
	}
}

// Only the "running" report got lost; the final one is pushed as usual.
func TestRestart_FinalPushWithoutRunningIsStillBilled(t *testing.T) {
	e := newRestartEnv()
	b := e.submit(t)
	started := e.clock.Now()
	e.clock.Advance(5 * time.Minute)
	e.disp.SetState(b.ID, workloadclient.State{Status: "failed", ProviderID: "mac-1", StartedAt: started})
	if _, err := e.gateway().UpdateStatus(context.Background(), b.ID, builds.StatusFailed, "", "mac-1", 65); err != nil {
		t.Fatal(err)
	}
	want := gridsettle.BillableToAtomic(5, gridsettle.DefaultRatePerMinuteAtomic)
	if len(e.paid) != 1 || e.paid[0].ConsumedAtomic != want {
		t.Fatalf("settled %+v, want one settlement of 5 minutes", e.paid)
	}
}

// The gateway stopped after storing the build, before or after dispatching it.
func TestRestart_QueuedBuildIsSubmittedAgain(t *testing.T) {
	for _, known := range []bool{false, true} {
		e := newRestartEnv()
		ctx := context.Background()
		b := &builds.Build{
			ID: "0123456789abcdef0123456789abcdef", WorkspaceID: "ws-1", SubmittedByUserID: "u-1",
			GitURL: "https://github.com/example/app.git", GitRef: "main", XcodeVersion: "16.2",
			BuildCommand: "make", ArtifactBucket: "bkt", ArtifactPrefix: "pre/",
		}
		if err := e.store.Create(ctx, b); err != nil {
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
			subs[0].BuildCommand != "make" || subs[0].TartImage == "" || subs[0].ArtifactPrefix != "pre/" {
			t.Fatalf("known=%v: submissions = %+v", known, subs)
		}
	}
}

// billing-svc refuses an empty attempt id, so it must never be sent.
func TestRestart_SettlesWithoutAttemptID(t *testing.T) {
	e := newRestartEnv()
	const id = "0123456789abcdef0123456789abcdef"
	if err := e.store.Create(context.Background(), &builds.Build{ID: id, WorkspaceID: "ws-1", CustomerWallet: "customer"}); err != nil {
		t.Fatal(err)
	}
	e.disp.SetState(id, workloadclient.State{Status: "succeeded", StartedAt: e.clock.Now(), FinishedAt: e.clock.Now().Add(time.Minute)})
	e.reconcile(t, id)
	if len(e.paid) != 1 || e.paid[0].AttemptID != id {
		t.Fatalf("settled %+v", e.paid)
	}
}

// workloads-svc is still on the build, or cannot be asked: the gateway's own
// TTL (60m, less than a build may take) must not fail it.
func TestRestart_LiveBuildIsNotReaped(t *testing.T) {
	e := newRestartEnv()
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
	// Bounded all the same.
	e.clock.Advance(3 * time.Hour)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusFailed {
		t.Fatalf("build = %s, want failed", got.Status)
	}
}

// Given up without a report from the provider: the customer sees why, nobody is
// paid, and a report that arrives later changes neither.
func TestRestart_AbandonedBuildIsNeverPaid(t *testing.T) {
	tracked := workloadclient.State{Status: "failed", Note: "lost contact with the provider", ExitCode: -1, Abandoned: true}
	for name, state := range map[string]*workloadclient.State{"by workloads-svc": &tracked, "by the gateway": nil} {
		e := newRestartEnv()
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
		if len(e.paid) != 0 || len(e.meter.Events()) != 0 {
			t.Fatalf("%s: paid %+v, metered %+v", name, e.paid, e.meter.Events())
		}
	}
}

// #811 holds for the read-back too, and such a build still ends.
func TestRestart_SchedulerPausedIsNotAdopted(t *testing.T) {
	e := newRestartEnv()
	b := e.submit(t)
	e.disp.SetState(b.ID, workloadclient.State{Status: "rejected", Note: "scheduler_paused", ExitCode: -1})
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusDispatched {
		t.Fatalf("build = %s, want dispatched", got.Status)
	}
	e.clock.Advance(4 * time.Hour)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusFailed {
		t.Fatalf("build = %s, want failed", got.Status)
	}
}

// A Submit that failed may have arrived. The customer is told "rejected", so no
// provider may pick it up.
func TestSubmit_RejectedBuildIsWithdrawn(t *testing.T) {
	e := newRestartEnv()
	e.disp.FailNextSubmit(context.DeadlineExceeded)
	b := e.submit(t)
	if b.Status != builds.StatusRejected {
		t.Fatalf("build = %s", b.Status)
	}
	if c := e.disp.Cancels(); len(c) != 1 || c[0] != b.ID {
		t.Fatalf("cancels = %v, want %s", c, b.ID)
	}
}
