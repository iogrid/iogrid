//go:build integration

package mailnews

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // the driver of db.MigrateUpFS

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// The looks read the tables as billing-svc fills them. Their keys to other tables are left out here.
//
// DATABASE_URL must name a throwaway database.
func TestLooks(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sql(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	if err := db.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	sql(`CREATE TABLE a (LIKE earning INCLUDING DEFAULTS INCLUDING GENERATED); DROP TABLE earning CASCADE; ALTER TABLE a RENAME TO earning`)
	sql(`CREATE TABLE b (LIKE ping_money INCLUDING ALL); DROP TABLE ping_money CASCADE; ALTER TABLE b RENAME TO ping_money`)

	ann, bob, eve, own := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	earns := func(owner, by uuid.UUID, charged int64, ago string) {
		t.Helper()
		sql(`INSERT INTO earning (build_id, workspace_id, provider_id, owner_user_id, ordered_by, charged, share, network, closed_at, payable_from, minutes)
			VALUES (gen_random_uuid()::text, gen_random_uuid(), gen_random_uuid(), $1, $2, $3, 85, 'devnet', now() - $4::text::interval, now(), 1)`, owner, by, charged, ago)
	}
	earns(ann, eve, 5_000_000_000, "3 minutes") // 85 percent of it are hers
	earns(ann, eve, 5_000_000, "2 minutes")
	earns(bob, eve, 5_000_000_000, "2 minutes") // not his first
	earns(bob, eve, 5_000_000_000, "3 days")
	earns(eve, ann, 1_000_000, "2 minutes") // almost nothing so far
	earns(own, own, 5_000_000_000, "2 minutes")

	ws := uuid.New()
	pays := func(id string, credit int64, state, took, ago string) {
		t.Helper()
		sql(`INSERT INTO ping_money (id, shop, receipt, payment_id, reference, buyer, token, decimals, amount, quantity, outside, payer_check, received_at, changed_at, state, workspace_id, done_at, credit)
			VALUES ($1, 1, true, 'p', 'r', $1, 'USD', 2, 100, 1, 'x', 'clear', now() - $4::text::interval - $3::text::interval, now(), $2,
			CASE WHEN $2 = 'booked' THEN $5::uuid END, CASE WHEN $2 = 'booked' THEN now() - $4::text::interval END, $6)`, id, state, took, ago, ws, credit)
	}
	pays("slow", 100_000_000_000, "booked", "26 minutes 40 seconds", "1 minute")
	pays("quick", 100_000_000_000, "booked", "50 seconds", "1 minute")
	pays("long ago", 100_000_000_000, "booked", "26 minutes", "2 days")
	pays("not here yet", 0, "operator", "26 minutes", "1 minute")

	for want, look := range map[string]news.Look{
		fmt.Sprintf("first %s of %s: 4.25 GRID, 0 minutes", ann, ann): first(pool),
		fmt.Sprintf("paid slow of %s: 100 GRID, 26 minutes", ws):      paid(pool),
	} {
		events, err := look(t.Context())
		if err != nil {
			t.Error(err)
		}
		var got []string
		for _, e := range events {
			whose := e.User
			if whose == uuid.Nil {
				whose = e.Workspace
			}
			got = append(got, fmt.Sprintf("%s %s of %s: %s GRID, %d minutes", e.Kind, e.Name, whose, e.Facts.GRID, e.Facts.Minutes))
		}
		if strings.Join(got, "; ") != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestGrid(t *testing.T) {
	for amount, want := range map[int64]string{100_000_000_000: "100", 4_250_000_000: "4.25", 4_259_999_999: "4.25", 10_000_000: "0.01", 1_500_000_000: "1.50"} {
		if got := grid(amount); got != want {
			t.Errorf("%d is %s, want %s", amount, got, want)
		}
	}
}
