//go:build integration

package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

func TestPgStore_EndOwner(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testEndOwner(t, NewPostgres(pool))
}

// theirFile looks at what an owner gets who asks what is kept about them: every table, and nothing of the owner beside.
func theirFile(t *testing.T, pool *pgxpool.Pool, owner string, mac *Provider) {
	t.Helper()
	erasetest.Shows(t, pool, keptOf, map[string]string{"program_orders": "what an operator has ordered for computers"}, "providers.old_key_seen_at")

	other, _, others := leaver(t, NewPostgres(pool))
	operator := uuid.NewString()
	for sql, args := range map[string][]any{
		`INSERT INTO held_computers VALUES ($1, now(), $2, 'It is broken', $3)`:                                         {mac.PublicKey, operator, mac.ID},
		`INSERT INTO programs (provider_id, version) VALUES ($1, '0.1.0') ON CONFLICT DO NOTHING`:                       {mac.ID},
		`INSERT INTO earnings_entries (provider_id, workload_type, micros) VALUES ($1, 'ios-build', 5)`:                 {mac.ID},
		`INSERT INTO programs_before (provider_id, ended_at, public_key, earned) VALUES ($1, now(), '\x7a6f65', true)`:  {mac.ID},
		`INSERT INTO proofs (provider_id, level) VALUES ($1, 'sealed')`:                                                 {mac.ID},
		`INSERT INTO room_challenges VALUES ($1, 'run-1', '\x7a6f65', now())`:                                           {mac.ID},
		`INSERT INTO rooms VALUES ('run-1', $1, 'order-of-another', '\x7a6f65', 'sealed', true, '0.1.0', now(), now())`: {mac.ID},
		`INSERT INTO audit_events (provider_id, kind, occurred_at, customer_display_name, destination_summary)
			VALUES ($1, 'x', now(), 'Another customer', 'somewhere.example')`: {mac.ID},
		`UPDATE build_checks SET answered_at = now(), answer = true, answered_by = $2 WHERE provider_id = $1`: {mac.ID, operator},
	} {
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	file := erasetest.Found(t, pool, keptOf, kept.Person{ID: uuid.MustParse(owner)}, other, operator, "Another customer", "somewhere.example", "order-of-another")
	for _, mark := range []string{"zoe's one", "zoeville", "zoenet", "192.0.2.7", "It is broken"} {
		if !strings.Contains(file, mark) {
			t.Errorf("%q is not in the file", mark)
		}
	}
	// The computer was somebody else's when it was stopped, or nobody has noted whose it was.
	for _, as := range []any{others[0].ID, nil} {
		if _, err := pool.Exec(t.Context(), `UPDATE held_computers SET provider_id = $1`, as); err != nil {
			t.Fatal(err)
		}
		if file := erasetest.Found(t, pool, keptOf, kept.Person{ID: uuid.MustParse(owner)}, "It is broken"); !strings.Contains(file, "held_at") {
			t.Errorf("the owner does not read that it is stopped: %s", file)
		}
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM held_computers`); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPostgres(pool).(Leaver).EndOwner(t.Context(), other); err != nil {
		t.Fatal(err)
	}
}

// Every table that knows an owner has forgotten them afterwards, also one that is added later.
func TestPgStore_NothingIsLeftOfAnOwner(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, s := context.Background(), NewPostgres(pool)
	owner, _, machines := leaver(t, s)
	mac := machines[0]
	mac.Capabilities.IOSBuildEnabled = true
	if err := put(ctx, s, mac); err != nil {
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
		"programs_before":  "the number of a computer and until when what it had earned was good; EndOwner empties the key",
		"program_orders":   "what an operator has ordered for computers",
		"proofs":           "the last proof a computer showed of itself, by its provider id; EndOwner deletes it with the computer",
		"room_challenges":  "what a proof must cover, by the computer's provider id; EndOwner deletes it with the computer",
		"rooms":            "one room per run, by the computer's provider id; no customer, no content; EndOwner deletes it with the computer",
	}
	erasetest.Knows(t, pool, nobody, marks...)
	theirFile(t, pool, owner, mac)
	if _, err := s.(Leaver).EndOwner(ctx, owner); err != nil {
		t.Fatal(err)
	}
	erasetest.Forgotten(t, pool, map[string]string{
		"providers":    owner + " so that a program which still runs there stays refused, and what it earned has its owner",
		"build_checks": owner + " who had asked for the check of a computer that ran the builds of others",
		"audit_events": owner + " who gave the computer back",
	}, marks...)
}
