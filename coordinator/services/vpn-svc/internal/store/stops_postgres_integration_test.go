//go:build integration

package store

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// Who is stopped is on no list of a computer any more, also not with a session that was being made at that moment. That
// ends an open connection: a computer asks once a minute for all that it carries.
func TestPostgresStops(t *testing.T) {
	pool, cleanup := newPostgresFixture(t)
	defer cleanup()
	p, stops, ctx := &Postgres{pool: pool}, NewStops(pool), t.Context()
	mac, his, other, ada, bob := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	seedProviderRow(t, ctx, p, mac)
	open := func(customer uuid.UUID, key, computerKey string) uuid.UUID {
		id := seedBoundSessionRow(t, ctx, p, mac, key, computerKey, time.Now().UTC())
		if _, err := pool.Exec(ctx, `UPDATE vpn_sessions SET customer_id = $1 WHERE id = $2`, customer, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	carried := func(of uuid.UUID) (n int) {
		t.Helper()
		for _, list := range []func() ([]*Session, error){
			func() ([]*Session, error) { return p.ListAssignedSessions(ctx, mac) },
			func() ([]*Session, error) { return p.ListBoundSessions(ctx, mac) },
		} {
			all, err := list()
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range all {
				if s.CustomerID == of {
					n++
				}
			}
		}
		return n
	}
	running, waiting := open(his, "his-one", "k"), open(his, "his-two", "")
	open(other, "of-another", "k")
	if n := carried(his); n != 3 { // the one that waits is on both lists
		t.Fatalf("%d of his before the stop, want 3", n)
	}

	if is, err := stops.Of(ctx, his); err != nil || is != nil {
		t.Fatalf("stopped before it was: %v, %v", is, err)
	}
	for call, reason := range []string{"spam", "spam, again"} {
		if before, err := stops.Stop(ctx, his, ada, reason); err != nil || before != (call > 0) {
			t.Fatalf("stop %d: before is %v, %v", call+1, before, err)
		}
		if is, err := stops.Of(ctx, his); err != nil || is == nil || is.Reason != reason || time.Since(is.At) > time.Minute {
			t.Fatalf("stop %d: %+v, %v", call+1, is, err)
		}
	}
	for _, id := range []uuid.UUID{running, waiting} {
		if s, err := p.GetSession(ctx, id); err != nil || s.TerminatedAt == nil || s.ExitReason != ExitReasonStopped {
			t.Errorf("a session goes on: %+v, %v", s, err)
		}
	}
	late := open(his, "his-late", "")
	if n := carried(his); n != 0 {
		t.Errorf("a computer still hears of %d of his sessions", n)
	}
	if n := carried(other); n != 1 {
		t.Errorf("a computer hears of %d sessions of somebody else, want 1", n)
	}

	for call, want := range []bool{true, false} {
		if before, err := stops.Lift(ctx, his, bob); err != nil || before != want {
			t.Fatalf("lift %d: before is %v, %v", call+1, before, err)
		}
	}
	if is, err := stops.Of(ctx, his); err != nil || is != nil {
		t.Errorf("still stopped after it was lifted: %+v, %v", is, err)
	}
	// Who did it, when and why can be said for ever: the first by its new reason, the second by whoever has lifted it.
	kept, err := stops.All(ctx, his)
	if err != nil || len(kept) != 2 {
		t.Fatalf("kept: %+v, %v", kept, err)
	}
	for i, want := range []struct {
		reason string
		by     uuid.UUID
	}{{"spam, again", bob}, {"spam", ada}} {
		if k := kept[i]; k.Reason != want.reason || k.By != ada || k.Ended == nil || k.Ended.Before(k.At) || k.EndedBy == nil || *k.EndedBy != want.by {
			t.Errorf("stop %d: %+v", i, k)
		}
	}
	if s, err := p.GetSession(ctx, late); err != nil || s.TerminatedAt == nil {
		t.Errorf("what came during the stop lives again: %+v, %v", s, err)
	}
	open(his, "his-new", "k")
	if n := carried(his); n != 1 {
		t.Errorf("%d of his after it was lifted, want 1", n)
	}
}
