//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

func TestPgStore_EndOwner(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testEndOwner(t, NewPostgres(pool))
}

// Every table that knows an owner has forgotten them afterwards, also one that is added later.
func TestPgStore_NothingIsLeftOfAnOwner(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, s := context.Background(), NewPostgres(pool)
	owner, _, machines := leaver(t, s)
	mac := machines[0]
	mac.Capabilities.IOSBuildEnabled = true
	if err := s.UpdateProvider(ctx, mac); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AskForCheck(ctx, mac.ID, owner, "2026-12-26"); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendAuditEvent(ctx, AuditEvent{ProviderID: mac.ID, Kind: "EVENT_KIND_SCHEDULER_TRANSITION", OccurredAt: time.Now(),
		Metadata: map[string]string{"by": owner}}); err != nil {
		t.Fatal(err)
	}
	marks := []string{"zoe", "192.0.2.7", owner}
	nobody := map[string]string{
		"ai_listeners":     "the number of a computer and what an operator has chosen for it; EndOwner deletes it all the same",
		"earnings_entries": "the number of a computer and what it did",
		"held_computers":   "the key of a computer that an administrator has stopped, and why; it stays, so that the computer cannot come back under another account",
		"programs":         "the number of a computer and its version",
		"program_orders":   "what an operator has ordered for computers",
		"proofs":           "the last proof a computer showed of itself, by its provider id; EndOwner deletes it with the computer",
		"room_challenges":  "what a proof must cover, by the computer's provider id; EndOwner deletes it with the computer",
		"rooms":            "one room per run, by the computer's provider id; no customer, no content; EndOwner deletes it with the computer",
	}
	erasetest.Knows(t, pool, nobody, marks...)
	if _, err := s.(Leaver).EndOwner(ctx, owner); err != nil {
		t.Fatal(err)
	}
	erasetest.Forgotten(t, pool, map[string]string{
		"providers":    owner + " so that a program which still runs there stays refused, and what it earned has its owner",
		"build_checks": owner + " who had asked for the check of a computer that ran the builds of others",
		"audit_events": owner + " who gave the computer back",
	}, marks...)
}
