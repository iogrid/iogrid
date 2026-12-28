//go:build integration

package proof

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	pdb "github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/room"
)

// The same rules on a real Postgres, and what is deleted. It needs a throwaway database in DATABASE_URL.
func TestRecords_Postgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := t.Context()
	for range 2 { // two replicas, one after the other
		if err := pdb.Apply(ctx, dsn); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := store.NewPostgres(pool)
	computer := func(t *testing.T) string {
		t.Helper()
		p := &store.Provider{OwnerUserID: uuid.NewString(), PublicKey: []byte(uuid.NewString())}
		if err := st.CreateProvider(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	records := NewPostgres(pool)
	testRecords(t, records, computer)

	t.Run("a proof and a refusal stand beside each other", func(t *testing.T) {
		mine, now := computer(t), time.Unix(1_800_000_000, 0).UTC()
		if err := records.Shown(ctx, mine, "made-up", shown{room.Sealed, "0.1.10"}, now); err != nil {
			t.Fatal(err)
		}
		if err := records.Refused(ctx, mine, "made-up", "the protection is off", now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		var level, version, why string
		var at, refusedAt time.Time
		if err := pool.QueryRow(ctx, `SELECT level, version, shown_at, refused_why, refused_at FROM proofs WHERE provider_id = $1`, mine).
			Scan(&level, &version, &at, &why, &refusedAt); err != nil {
			t.Fatal(err)
		}
		if level != "sealed" || version != "0.1.10" || !at.Equal(now) || why != "the protection is off" || !refusedAt.Equal(now.Add(time.Minute)) {
			t.Error(level, version, at, why, refusedAt)
		}
		// The table itself takes no other level.
		if err := records.Shown(ctx, mine, "made-up", shown{room.Standard, "0.1.10"}, now); err == nil {
			t.Error("a proof of the level standard was written down")
		}
	})

	t.Run("what is old goes away", func(t *testing.T) {
		mine, now := computer(t), time.Unix(1_900_000_000, 0).UTC()
		old, young := newID(), newID()
		pass := func(run string, at time.Time) room.Pass {
			return room.Pass{Order: anOrder, Run: run, Room: roomKey, Level: room.Standard, Version: "0.1.10", From: at, Until: at.Add(room.Longest)}
		}
		for run, at := range map[string]time.Time{old: now.Add(-kept - 11*time.Minute), young: now.Add(-kept)} {
			if err := records.Keep(ctx, mine, pass(run, at)); err != nil {
				t.Fatal(err)
			}
			if err := records.Challenge(ctx, mine, run, [32]byte{1}, at); err != nil {
				t.Fatal(err)
			}
		}
		if err := records.Keep(ctx, mine, pass(newID(), now)); err != nil {
			t.Fatal(err)
		}
		if err := records.Challenge(ctx, mine, newID(), [32]byte{1}, now); err != nil {
			t.Fatal(err)
		}
		var rooms, challenges int
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM rooms WHERE provider_id = $1), (SELECT count(*) FROM room_challenges WHERE provider_id = $1)`, mine).
			Scan(&rooms, &challenges); err != nil {
			t.Fatal(err)
		}
		if rooms != 2 || challenges != 1 {
			t.Errorf("%d rooms and %d challenges are left, want 2 and 1", rooms, challenges)
		}
	})
}
