//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

func holdStore(t *testing.T) (*Postgres, string) {
	t.Helper()
	s := NewPostgres(testPool(t), time.Now)
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, fmt.Sprintf("hold-%d-", time.Now().UnixNano())
}

// A pod of the release before this one runs beside the new one during a roll-out, and it
// writes builds back that have credit. It knows only the first three columns.
func TestHold_AnOldPodDoesNotLoseIt(t *testing.T) {
	s, name := holdStore(t)
	b := &builds.Build{ID: name + "a", WorkspaceID: name, Status: builds.StatusRunning, Hold: &builds.Hold{
		Open: true, Hold: credit.Hold{Reserved: credit.Grid, ReservedMinutes: 2}, APIKey: "key-1",
	}}
	if err := s.Create(t.Context(), b, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(t.Context(), `
UPDATE build_gateway_builds
   SET status = 'succeeded', record = record || jsonb_build_object('status', 'succeeded', 'finished_at', $2::text), job = job
 WHERE id = $1`, b.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetByIDInternal(t.Context(), b.ID)
	if err != nil || got.Status != builds.StatusSucceeded || got.Hold == nil || *got.Hold != *b.Hold {
		t.Fatalf("read back: %+v, %v", got, err)
	}
	// It has ended and nobody closed it, so the round has to find it, and its row stays.
	open, err := s.ListOpen(t.Context())
	if err != nil || !slices.ContainsFunc(open, func(o *builds.Build) bool { return o.ID == b.ID }) {
		t.Fatalf("not found among %d, %v", len(open), err)
	}
	expired := func() bool {
		t.Helper()
		old, err := s.ListExpired(t.Context(), time.Now().Add(time.Hour), 1000)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(old, func(o *builds.Build) bool { return o.ID == b.ID })
	}
	if expired() {
		t.Error("what it needs for its charge would be deleted")
	}
	if _, err := s.Update(t.Context(), b.ID, func(c *builds.Build) error { c.Hold.Open = false; return nil }); err != nil {
		t.Fatal(err)
	}
	open, err = s.ListOpen(t.Context())
	if err != nil || slices.ContainsFunc(open, func(o *builds.Build) bool { return o.ID == b.ID }) {
		t.Errorf("closed, and still asked about: %v", err)
	}
	if !expired() {
		t.Error("kept for ever")
	}
}

// A refused order leaves nothing: no build, no secret and no key.
func TestHold_RemoveUnpaid(t *testing.T) {
	s, name := holdStore(t)
	for _, status := range []builds.Status{builds.StatusAwaitingCredit, builds.StatusQueued} {
		b := &builds.Build{ID: name + string(status), WorkspaceID: name, Status: status}
		b.HasSecrets, b.SealedSecrets = true, []byte("sealed")
		b.Order = &builds.Order{Key: string(status), Fingerprint: []byte("f")}
		if err := s.Create(t.Context(), b, 5); err != nil {
			t.Fatal(err)
		}
		if err := s.RemoveUnpaid(t.Context(), b.ID); err != nil {
			t.Fatal(err)
		}
		var rows int
		if err := s.pool.QueryRow(t.Context(), `
SELECT (SELECT count(*) FROM build_gateway_builds WHERE id = $1)
     + (SELECT count(*) FROM build_gateway_secrets WHERE build_id = $1)
     + (SELECT count(*) FROM build_gateway_orders WHERE build_id = $1)`, b.ID).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		// One that got its credit meanwhile is a build, and stays.
		if want := map[builds.Status]int{builds.StatusAwaitingCredit: 0, builds.StatusQueued: 3}[status]; rows != want {
			t.Errorf("%s: %d rows left, want %d", status, rows, want)
		}
	}
	if err := s.RemoveUnpaid(context.Background(), name+"nobody"); err != nil {
		t.Errorf("one that is gone already: %v", err)
	}
	if _, err := s.GetByIDInternal(t.Context(), name+string(builds.StatusAwaitingCredit)); !errors.Is(err, builds.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}
