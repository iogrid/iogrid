package builds_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

func leased(secs int) builds.SubmitRequest {
	req := validSubmit()
	req.LeaseSecs = secs
	return req
}

// awayStore is a database that is away for a while, as a whole or for the signs of
// customers alone.
type awayStore struct {
	builds.Store
	away, noGet, noUpdate *bool
}

var errRefused = errors.New("connection refused")

func (s awayStore) ListOpen(ctx context.Context) ([]*builds.Build, error) {
	if *s.away {
		return nil, errRefused
	}
	return s.Store.ListOpen(ctx)
}

func (s awayStore) Get(ctx context.Context, workspaceID, id string) (*builds.Build, error) {
	if *s.noGet {
		return nil, errRefused
	}
	return s.Store.Get(ctx, workspaceID, id)
}

func (s awayStore) Update(ctx context.Context, id string, f func(*builds.Build) error) (*builds.Build, error) {
	if *s.noUpdate {
		return nil, errRefused
	}
	return s.Store.Update(ctx, id, f)
}

// watched is a gateway that reconciles every 30 seconds, for as long as d. Every asks,
// if set, the customer asks for the build.
func (e *restartEnv) watched(t *testing.T, gw *builds.Service, id string, d, asks time.Duration) *builds.Build {
	t.Helper()
	for passed := time.Duration(0); passed < d; passed += 30 * time.Second {
		if asks > 0 && passed%asks == 0 {
			if _, err := gw.Ask(bg, "ws-1", id); err != nil {
				t.Fatal(err)
			}
		}
		e.clock.Advance(30 * time.Second)
		if _, err := gw.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
			t.Fatal(err)
		}
	}
	return e.stored(t, id)
}

// The customer of a build disappears while it waits, and while it runs. It is cancelled
// after one and a half times its lease and not before, and it costs what it ran.
func TestLease_CustomerGone(t *testing.T) {
	for _, running := range []bool{false, true} {
		e := newRestartEnv(t)
		gw := e.gateway()
		b := e.submitted(t, leased(300))
		state := workloadclient.State{Status: "queued"}
		if running {
			state = workloadclient.State{Status: "running", ProviderID: "mac-1", StartedAt: e.clock.Now()}
		}
		e.disp.SetState(b.ID, state)
		if got := e.watched(t, gw, b.ID, 40*time.Minute, 4*time.Minute); got.Status.Terminal() || len(e.disp.Cancels()) != 0 {
			t.Fatalf("running=%v: with a customer the build is %s (%s)", running, got.Status, got.StatusNote)
		}
		// The last sign was 4 minutes ago.
		if e.watched(t, gw, b.ID, 3*time.Minute+30*time.Second, 0); len(e.disp.Cancels()) != 0 {
			t.Fatalf("running=%v: cancelled too early", running)
		}
		ended := e.clock.Now().Add(30 * time.Second)
		e.afterCancel = func() { // what workloads-svc makes of it
			state.Status, state.Note, state.FinishedAt = "cancelled", e.cancelReason, e.clock.Now()
			e.disp.SetState(b.ID, state)
		}
		got := e.watched(t, gw, b.ID, 5*time.Minute, 0)
		if got.Status != builds.StatusCancelled || !strings.Contains(got.StatusNote, "no sign of its customer for 5m0s") || !slices.Equal(e.disp.Cancels(), []string{b.ID}) {
			t.Fatalf("running=%v: %s (%s), cancelled %v", running, got.Status, got.StatusNote, e.disp.Cancels())
		}
		if !got.FinishedAt.Equal(ended) {
			t.Errorf("running=%v: it ended at %s, want %s", running, got.FinishedAt, ended)
		}
		if running != (len(e.meter.Events()) == 1) || running && e.meter.Events()[0].BillableMinutes != 44 {
			t.Errorf("running=%v: metered %+v", running, e.meter.Events())
		}
	}
}

// Who says nothing about it, and who gives it up, need not ask.
func TestLease_NoneOrEnded(t *testing.T) {
	e := newRestartEnv(t)
	gw := e.gateway()
	without, ended := e.submitted(t, validSubmit()), e.submitted(t, leased(300))
	for _, b := range []*builds.Build{without, ended} {
		e.disp.SetState(b.ID, workloadclient.State{Status: "queued"})
	}
	if _, err := gw.EndLease(bg, "ws-2", ended.ID); err == nil {
		t.Error("another customer ends the lease")
	}
	if b, err := gw.EndLease(bg, "ws-1", ended.ID); err != nil || b.LeaseSecs != 0 {
		t.Fatalf("%+v, %v", b, err)
	}
	for _, b := range []*builds.Build{without, ended} {
		if got := e.watched(t, gw, b.ID, 3*time.Hour, 0); got.Status.Terminal() || len(e.disp.Cancels()) != 0 {
			t.Errorf("%s (%s)", got.Status, got.StatusNote)
		}
	}
	for _, secs := range []int{-1, 9, 3601} {
		var no *builds.ErrValidation
		if _, err := gw.Submit(bg, "ws-1", "u-1", "free", leased(secs)); !errors.As(err, &no) || no.Field != "lease_secs" {
			t.Errorf("%d seconds: %v", secs, err)
		}
	}
}

// A customer cannot give a sign while we are away, and one that comes in the middle of a
// round counts.
func TestLease_OnlyWhatTheCustomerCanHelp(t *testing.T) {
	e := newRestartEnv(t)
	var away, noGet, noUpdate bool
	e.store = awayStore{e.store, &away, &noGet, &noUpdate}
	b := e.submitted(t, leased(300))
	e.disp.SetState(b.ID, workloadclient.State{Status: "queued"})
	open := func(when string) {
		t.Helper()
		if got := e.stored(t, b.ID); got.Status.Terminal() || len(e.disp.Cancels()) != 0 {
			t.Fatalf("%s: %s (%s)", when, got.Status, got.StatusNote)
		}
	}
	e.clock.Advance(time.Hour) // without any gateway
	gw := e.gateway()
	e.watched(t, gw, b.ID, 4*time.Minute, 0)
	open("4 minutes after a new start")

	away = true
	for range 60 {
		e.clock.Advance(time.Minute)
		if _, err := gw.ReapStale(bg, builds.DefaultStaleTTL); err == nil {
			t.Fatal("the database answers")
		}
	}
	away = false
	e.watched(t, gw, b.ID, 7*time.Minute+30*time.Second, 0)
	open("one and a half times the lease after the database is back")
	e.beforeLookup = func() {
		if _, err := gw.Ask(context.Background(), "ws-1", b.ID); err != nil {
			t.Error(err)
		}
	}
	e.watched(t, gw, b.ID, 30*time.Second, 0)
	open("the customer has asked while the round was under way")

	for what, broken := range map[string]*bool{"their signs are not read": &noGet, "their signs are not written": &noUpdate} {
		*broken = true
		for range 20 {
			e.clock.Advance(30 * time.Second)
			_, _ = gw.Ask(bg, "ws-1", b.ID)
			if _, err := gw.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
				t.Fatal(err)
			}
		}
		*broken = false
		e.watched(t, gw, b.ID, 30*time.Second, 0)
		open(what)
	}
	e.watched(t, gw, b.ID, 30*time.Second, 30*time.Second)
	e.clock.Advance(time.Hour)
	e.watched(t, gw, b.ID, 30*time.Second, 0)
	open("the clock has jumped, or this process stood still")
	e.watched(t, gw, b.ID, 30*time.Second, 30*time.Second)
	e.beforeLookup = func() { e.clock.Advance(time.Hour) }
	e.watched(t, gw, b.ID, 30*time.Second, 0)
	open("the same in the middle of a round")

	e.watched(t, gw, b.ID, 10*time.Minute, time.Minute)
	late := e.submitted(t, leased(300))
	e.disp.SetState(late.ID, workloadclient.State{Status: "queued"})
	if e.watched(t, gw, b.ID, 4*time.Minute, time.Minute); len(e.disp.Cancels()) != 0 {
		t.Fatal("the time before the order counts")
	}
	if _, err := gw.EndLease(bg, "ws-1", late.ID); err != nil {
		t.Fatal(err)
	}

	e.disp.FailLookups(errors.New("502 bad gateway"))
	e.watched(t, gw, b.ID, 10*time.Minute, 0)
	open("workloads-svc does not say what the build does")
	e.disp.FailLookups(nil)
	e.cancelErr = errors.New("502 bad gateway")
	e.watched(t, gw, b.ID, 10*time.Minute, 0)
	open("workloads-svc does not cancel it")
	if _, err := gw.Ask(bg, "ws-1", "none"); !errors.Is(err, builds.ErrNotFound) { // a sign of nobody
		t.Error(err)
	}
	e.cancelErr = nil
	if e.watched(t, gw, b.ID, 30*time.Second, 0); len(e.disp.Cancels()) != 1 {
		t.Fatalf("workloads-svc is back: cancelled %v", e.disp.Cancels())
	}
}

// The tool gives a sign every minute, and while nobody answers it tries every 30 seconds.
// If our edge is away for as long as the lease, no build is lost, whenever that begins.
// With one customer nobody can tell that it was our edge.
func TestLease_BackInTime(t *testing.T) {
	const step, round = 5 * time.Second, 30 * time.Second
	for i := range 36 {
		since, first := time.Duration(i/3)*step, time.Duration(i%3)*10*time.Second // the last sign, and our round
		e := newRestartEnv(t)
		gw := e.gateway()
		b := e.submitted(t, leased(300))
		e.disp.SetState(b.ID, workloadclient.State{Status: "running", ProviderID: "mac-1", StartedAt: e.clock.Now()})
		gone, next := 4*time.Minute+since, time.Duration(0)
		for passed := time.Duration(0); passed < 15*time.Minute; passed += step {
			switch {
			case passed < next:
			case passed > gone && passed < gone+5*time.Minute:
				next = passed + 30*time.Second // nobody hears it
			default:
				next = passed + time.Minute
				if _, err := gw.Ask(bg, "ws-1", b.ID); err != nil {
					t.Fatal(err)
				}
			}
			if passed%round == first {
				if _, err := gw.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
					t.Fatal(err)
				}
			}
			e.clock.Advance(step)
		}
		if got := e.stored(t, b.ID); got.Status.Terminal() || len(e.disp.Cancels()) != 0 {
			t.Errorf("away for 5 minutes from %s after a sign on, rounds at %s: %s (%s)", since, first, got.Status, got.StatusNote)
		}
	}
}

// What other customers do, and what becomes of requests, does not keep a build whose own
// customer is gone.
func TestLease_NotKeptByOthers(t *testing.T) {
	const inTime = 8 * time.Minute // the first round after one and a half times 5 minutes
	gaveUp, cancel := context.WithCancel(bg)
	cancel()
	for _, c := range []struct {
		name string
		// Two others have builds with this lease and ask for them this often.
		lease int
		every time.Duration
		also  func(gw *builds.Service)
		want  time.Duration
	}{
		{"nobody", 0, 0, nil, inTime},
		{"with the tool", 300, time.Minute, nil, inTime},
		{"half an hour, and ask every minute", 1800, time.Minute, nil, inTime},
		{"an hour, and ask every minute", 3600, time.Minute, nil, inTime},
		{"a quarter of an hour, and ask every ten minutes", 900, 10 * time.Minute, nil, inTime},
		{"just in time, always", 900, 15 * time.Minute, nil, inTime},
		{"two minutes late, always", 300, 7 * time.Minute, nil, 20 * time.Minute},
		{"requests that nobody waits for", 0, 0, func(gw *builds.Service) { _, _ = gw.Ask(gaveUp, "ws-9", "none") }, inTime},
	} {
		e := newRestartEnv(t)
		gw := e.gateway()
		order := func(workspace string, secs int) *builds.Build {
			b, err := gw.Submit(bg, workspace, "u-1", "free", leased(secs))
			if err != nil {
				t.Fatal(err)
			}
			e.disp.SetState(b.ID, workloadclient.State{Status: "queued"})
			return b
		}
		// The first round of a process begins all leases anew.
		if _, err := gw.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
			t.Fatal(err)
		}
		left := order("ws-1", 300)
		var others []*builds.Build
		if c.lease != 0 {
			others = []*builds.Build{order("ws-2", c.lease), order("ws-3", c.lease)}
		}
		var ended time.Duration
		for passed := time.Duration(0); passed < time.Hour && ended == 0; passed += 30 * time.Second {
			for _, b := range others {
				if passed%c.every != 0 {
					break
				}
				if _, err := gw.Ask(bg, b.WorkspaceID, b.ID); err != nil {
					t.Fatal(err)
				}
			}
			if c.also != nil {
				c.also(gw)
			}
			e.clock.Advance(30 * time.Second)
			if _, err := gw.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
				t.Fatal(err)
			}
			if len(e.disp.Cancels()) != 0 {
				ended = passed + 30*time.Second
			}
		}
		if ended != c.want || !slices.Equal(e.disp.Cancels(), []string{left.ID}) {
			t.Errorf("%s: cancelled %v after %s, want %s after %s", c.name, e.disp.Cancels(), ended, left.ID, c.want)
		}
	}
}

// A request is a sign also when nobody waits for its answer.
func TestLease_SenderGone(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, leased(300))
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := e.gateway().Ask(ctx, "ws-1", b.ID); err != nil || e.stored(t, b.ID).SeenAt == nil {
		t.Errorf("seen %v, %v", e.stored(t, b.ID).SeenAt, err)
	}
}

// The signs of two customers stop at about the same time: our edge is away. When it is
// back, who does not come back with it is gone. Who had left long before it is not kept,
// and the builds of one customer alone say nothing.
func TestLease_SeveralAtOnce(t *testing.T) {
	e := newRestartEnv(t)
	gw := e.gateway()
	order := func(workspace string) *builds.Build {
		b, err := gw.Submit(bg, workspace, "u-1", "free", leased(300))
		if err != nil {
			t.Fatal(err)
		}
		e.disp.SetState(b.ID, workloadclient.State{Status: "queued"})
		return b
	}
	pass := func(d time.Duration, there ...*builds.Build) (cancelled []string) {
		before := len(e.disp.Cancels())
		for range d / (30 * time.Second) {
			for _, b := range there {
				if _, err := gw.Ask(bg, b.WorkspaceID, b.ID); err != nil {
					t.Fatal(err)
				}
			}
			e.clock.Advance(30 * time.Second)
			if _, err := gw.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
				t.Fatal(err)
			}
			for _, id := range e.disp.Cancels() { // what workloads-svc makes of it
				e.disp.SetState(id, workloadclient.State{Status: "cancelled", FinishedAt: e.clock.Now()})
			}
		}
		return e.disp.Cancels()[before:]
	}
	one, two, left := order("ws-1"), order("ws-2"), order("ws-3")
	// Both are there, and still their last signs may be up to two minutes apart.
	if got := append(pass(2*time.Minute, one, two), pass(2*time.Minute, one)...); len(got) != 0 {
		t.Fatalf("within 4 minutes: %v", got)
	}
	if got := pass(40 * time.Minute); !slices.Equal(got, []string{left.ID}) {
		t.Fatalf("our edge is away: cancelled %v, want %s", got, left.ID)
	}
	if got := pass(7*time.Minute+30*time.Second, one); len(got) != 0 {
		t.Fatalf("our edge is back: cancelled %v too early", got)
	}
	if got := pass(time.Minute, one); !slices.Equal(got, []string{two.ID}) {
		t.Fatalf("our edge is back: cancelled %v, want %s", got, two.ID)
	}
	again, gone := order("ws-1"), order("ws-2")
	if got := pass(4*time.Minute, one, again); len(got) != 0 {
		t.Fatalf("within 4 minutes: %v", got)
	}
	if got := pass(10 * time.Minute); len(got) != 3 {
		t.Fatalf("%s has left, and 4 minutes later the customer of %s and %s: cancelled %v", gone.ID, one.ID, again.ID, got)
	}
}
