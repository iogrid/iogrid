//go:build integration

package ledger

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

// Migration 0019 finds builds that were charged, refunded and paid as a whole: each becomes
// part 0 of itself, and what was in a payout is still in it.
func TestEarningsOfWholeBuildsBecomePartNought(t *testing.T) {
	files, err := fs.Glob(store.Migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	until := fstest.MapFS{}
	for _, name := range files {
		body, err := fs.ReadFile(store.Migrations, name)
		if err != nil {
			t.Fatal(err)
		}
		if name < "migrations/0019" {
			until[name] = &fstest.MapFile{Data: body}
		}
	}
	if len(until) == len(files) {
		t.Fatal("there is no migration 0019")
	}
	l := migrated(t, wide, until)

	ws, mac, owner := uuid.New(), uuid.New(), uuid.New()
	builds := map[string]string{"free": build(), "paid": build(), "returned": build(), "refunded": build()}
	l.around(t, `INSERT INTO credit_account (workspace_id, available) VALUES ($1, $2)`, ws, 70*minutePrice)
	l.around(t, `INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why, created_at)
		VALUES ($1, 'grant', gen_random_uuid(), $2, 0, 'a test', 'a test', now())`, ws, 100*minutePrice)
	for name, b := range builds {
		l.around(t, `INSERT INTO credit_hold (build_id, workspace_id, price, first_minutes, reserved_minutes, charged_minutes, provider_id, closed_at)
			VALUES ($1, $2, $3, 20, 20, 10, $4, now() - interval '2 days')`, b, ws, minutePrice, mac)
		l.around(t, `INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why, created_at)
			VALUES ($1, 'reserve', $2, -20 * $3::bigint, 20 * $3::bigint, 'a test', 'a test', now()), ($1, 'close', $2, 10 * $3::bigint, -20 * $3::bigint, 'a test', 'a test', now())`,
			ws, b, minutePrice)
		l.around(t, `INSERT INTO earning (build_id, workspace_id, provider_id, owner_user_id, ordered_by, charged, share, network, closed_at, payable_from, reversed_at)
			SELECT build_id, workspace_id, provider_id, $2, gen_random_uuid(), 10 * price, 85, 'devnet', closed_at, closed_at,
			       CASE WHEN $3 THEN now() END FROM credit_hold WHERE build_id = $1`, b, owner, name == "refunded")
	}
	l.around(t, `INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why, created_at)
		VALUES ($1, 'refund', $2, $3, 0, 'a test', 'a test', now())`, ws, builds["refunded"], 10*minutePrice)
	paid := uuid.New()
	l.around(t, `INSERT INTO owner_payout (id, owner_user_id, day, wallet, amount, network, paid_at, signature)
		VALUES ($1, $2, '2000-01-01', 'a wallet', $3, 'devnet', now(), 'the transfer')`, paid, owner, owners(10))
	l.around(t, `INSERT INTO owner_payout_item (payout_id, build_id, amount) VALUES ($1, $2, $3)`, paid, builds["paid"], owners(10))
	back := uuid.New()
	l.around(t, `INSERT INTO owner_payout (id, owner_user_id, day, wallet, amount, network, returned_at, return_reason)
		VALUES ($1, $2, '2000-01-02', 'a wallet', $3, 'devnet', now(), 'a test')`, back, owner, owners(10))
	l.around(t, `INSERT INTO owner_payout_item (payout_id, build_id, amount, held) VALUES ($1, $2, $3, false)`, back, builds["returned"], owners(10))

	migrate(t, store.Migrations)
	l.pool.Reset() // its connections know the rows of the old tables
	if n := l.count(t, `earning WHERE part = 0 AND minutes = 10`); n != 4 {
		t.Errorf("%d earnings of 10 minutes in one part, want 4", n)
	}
	want := map[string]Sum{Paid: {1, owners(10)}, Payable: {2, owners(20)}, Refunded: {1, owners(10)}}
	l.shows(t, owner, Sum{3, owners(30)}, want)

	// What is paid is paid also under the new key, and the rest goes on.
	if _, err := l.payOut(t.Context(), owner, builds["paid"]); err == nil {
		t.Error("a build that was paid before the migration was paid again")
	}
	_, err = l.Refund(t.Context(), builds["paid"], who, "too late")
	refused(t, err, AlreadyPaidOut, "")
	if h, err := l.Refund(t.Context(), builds["refunded"], who, "again"); err != nil || h.RefundedAmount != 10*minutePrice {
		t.Errorf("a refund from before: %+v, %v", h, err)
	}
	if _, err := l.Refund(t.Context(), builds["returned"], who, "our fault"); err != nil {
		t.Error(err)
	}
	l.approved(t, owner, builds["free"])
	l.shows(t, owner, Sum{2, owners(20)}, map[string]Sum{Paid: {1, owners(10)}, InPayout: {1, owners(10)}, Refunded: {2, owners(20)}})
}
