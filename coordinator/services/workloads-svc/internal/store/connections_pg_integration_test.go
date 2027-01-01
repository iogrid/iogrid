//go:build integration

package store

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgres_WhenAConnectionBeganAndEnded(t *testing.T) {
	pool, done := newPostgresPool(t)
	defer done()
	wipeAndMigrate(t, pool)
	ctx := t.Context()
	s := NewPostgres(pool).(*pgStore)
	order := func(kind string, status Status) (id, attempt string) {
		t.Helper()
		id, attempt = uuid.NewString(), uuid.NewString()
		if err := s.CreateWorkload(ctx, &Workload{ID: id, WorkspaceID: uuid.NewString(), Type: kind, Status: status}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateAssignment(ctx, &Assignment{ID: attempt, WorkloadID: id, ProviderID: uuid.NewString(), LatestStatus: status}); err != nil {
			t.Fatal(err)
		}
		return id, attempt
	}
	set := func(id, what string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE workloads SET `+what+` WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
	// stands says how the order and its attempt stand, and that both say the same.
	stands := func(what, id, attempt string, want Status, began, ended bool) *Workload {
		t.Helper()
		w, err := s.GetWorkload(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		a, err := s.GetAssignment(ctx, attempt)
		if err != nil {
			t.Fatal(err)
		}
		if w.Status != want || a.LatestStatus != want || w.StartedAt.IsZero() == began || w.FinishedAt.IsZero() == ended {
			t.Errorf("%s: %s, its attempt %s, began %v, ended %v", what, w.Status, a.LatestStatus, w.StartedAt, w.FinishedAt)
		}
		return w
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	knownSince := func(want *time.Time) {
		t.Helper()
		if got, err := s.ConnectionsKnownSince(ctx); err != nil || (got == nil) != (want == nil) || got != nil && !got.Equal(*want) {
			t.Errorf("known since %v, %v, want %v", got, err, want)
		}
	}
	// What the release before has written says nothing about when a connection ended.
	before, _ := order(TypeBandwidth, StatusSucceeded)
	set(before, `started_at = now() - interval '1 day'`)
	knownSince(nil)

	proxy, line := order(TypeBandwidth, StatusDispatched)
	must(s.ConnectionsAreOpen(ctx, []string{line, uuid.NewString()}))
	first := stands("begun", proxy, line, StatusRunning, true, false)
	knownSince(&first.StartedAt)
	must(s.ConnectionsAreOpen(ctx, []string{line}))
	if again := stands("still open", proxy, line, StatusRunning, true, false); !again.StartedAt.Equal(first.StartedAt) {
		t.Errorf("it began at %v, and then at %v", first.StartedAt, again.StartedAt)
	}
	must(s.EndLostConnections(ctx, time.Minute))
	stands("not lost", proxy, line, StatusRunning, true, false)

	// Its pod is gone: it ended when somebody saw it last, not when that was found out.
	set(proxy, `started_at = now() - interval '2 hours', seen_at = now() - interval '1 hour'`)
	must(s.EndLostConnections(ctx, time.Minute))
	lost := stands("lost", proxy, line, StatusSucceeded, true, true)
	if ago := time.Since(lost.FinishedAt); ago < 59*time.Minute || ago > 61*time.Minute {
		t.Errorf("the lost one ended %v ago", ago)
	}
	// The pod had only lost this database.
	must(s.ConnectionsAreOpen(ctx, []string{line}))
	stands("not lost after all", proxy, line, StatusRunning, true, false)
	must(s.ConnectionEnded(ctx, line, true))
	ended := stands("ended", proxy, line, StatusSucceeded, true, true)
	must(s.ConnectionEnded(ctx, line, true))
	if again := stands("ended twice", proxy, line, StatusSucceeded, true, true); !again.FinishedAt.Equal(ended.FinishedAt) {
		t.Errorf("it ended at %v, and then at %v", ended.FinishedAt, again.FinishedAt)
	}

	never, one := order(TypeBandwidth, StatusDispatched)
	must(s.ConnectionEnded(ctx, one, false))
	stands("never begun", never, one, StatusSucceeded, false, true)

	// It was used, and this database was away when it began.
	unsaid, two := order(TypeBandwidth, StatusDispatched)
	must(s.ConnectionEnded(ctx, two, true))
	if w := stands("begun, and nobody wrote it down", unsaid, two, StatusSucceeded, true, true); !w.StartedAt.Equal(w.SubmittedAt) {
		t.Errorf("it began at %v, ordered at %v", w.StartedAt, w.SubmittedAt)
	}

	// One of the release before, which says nothing, and what is no connection, are left as they are.
	old, oldLine := order(TypeBandwidth, StatusDispatched)
	build, attempt := order("ios_build", StatusDispatched)
	must(s.ConnectionsAreOpen(ctx, []string{attempt}))
	must(s.ConnectionEnded(ctx, attempt, true))
	must(s.EndLostConnections(ctx, 0))
	stands("the release before", old, oldLine, StatusDispatched, false, false)
	stands("a build", build, attempt, StatusDispatched, false, false)

	// A customer has gone: his orders are cancelled, whatever still runs. The connection ended when it was open last.
	gone, last := order(TypeBandwidth, StatusCancelled)
	set(gone, `finished_at = now() - interval '2 hours'`)
	must(s.ConnectionsAreOpen(ctx, []string{last}))
	must(s.ConnectionEnded(ctx, last, true))
	if w := stands("cancelled", gone, last, StatusCancelled, true, true); time.Since(w.FinishedAt) > time.Minute {
		t.Errorf("a cancelled one that is still open ended at %v", w.FinishedAt)
	}
}
