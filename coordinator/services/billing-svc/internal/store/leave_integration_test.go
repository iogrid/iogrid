//go:build integration

package store

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// Of an account that is deleted no key works and no label is left; a card that is charged on is seen.
func TestCloseAccount(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := context.Background()
	if err := shareddb.MigrateUpFS(ctx, dsn, Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := New(pool)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+sql, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	user, other, mine, theirs := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for who, ws := range map[uuid.UUID]uuid.UUID{user: mine, other: theirs} {
		if err := s.InsertApiKey(ctx, ApiKey{WorkspaceID: ws, Label: "zoe's laptop", KeyHash: uuid.NewString(), Tier: "free"}); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO payout_methods (user_id, kind, destination_address) VALUES ($1, 'CASH_USDC', 'a wallet')`, who)
	}
	const works = `api_key WHERE workspace_id = $1 AND revoked_at IS NULL AND label <> ''`
	for range 2 {
		if err := s.CloseAccount(ctx, user, []uuid.UUID{mine}); err != nil {
			t.Fatal(err)
		}
		if n := count(works, mine) + count(`api_key WHERE workspace_id = $1 AND label <> ''`, mine) + count(`payout_methods WHERE user_id = $1`, user); n != 0 {
			t.Errorf("%d rows still know them", n)
		}
	}
	if count(works, theirs) != 1 || count(`payout_methods WHERE user_id = $1`, other) != 1 {
		t.Error("somebody else has lost something")
	}

	runs := func(want bool, when string) {
		t.Helper()
		if got, err := s.SubscriptionRuns(ctx, []uuid.UUID{mine}); err != nil || got != want {
			t.Errorf("%s: %t, %v", when, got, err)
		}
	}
	runs(false, "without one")
	exec(`INSERT INTO subscription (workspace_id, stripe_subscription_id, status, tier, stripe_customer_id) VALUES ($1, $2, 'active', '', '')`, theirs, uuid.NewString())
	runs(false, "somebody else's")
	exec(`INSERT INTO subscription (workspace_id, stripe_subscription_id, status, tier, stripe_customer_id) VALUES ($1, $2, 'past_due', '', '')`, mine, uuid.NewString())
	runs(true, "a card that failed is tried again")
	exec(`UPDATE subscription SET canceled_at = now() WHERE workspace_id = $1`, mine)
	runs(false, "cancelled to the end of the month")
	exec(`UPDATE subscription SET canceled_at = NULL, status = 'canceled' WHERE workspace_id = $1`, mine)
	runs(false, "over")
}
