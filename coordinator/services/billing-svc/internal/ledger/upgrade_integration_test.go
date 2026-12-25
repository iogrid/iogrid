//go:build integration

package ledger

import (
	"context"
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

// wholeBuilds are the migrations before 0019, when an earning was a whole build.
func wholeBuilds(t *testing.T) fs.FS {
	t.Helper()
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
	return until
}

// Migration 0019 finds builds that were charged, refunded and paid as a whole: each becomes
// part 0 of itself, and what was in a payout is still in it.
func TestEarningsOfWholeBuildsBecomePartNought(t *testing.T) {
	l := migrated(t, wide, wholeBuilds(t))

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
	_, err := l.Refund(t.Context(), builds["paid"], who, "too late")
	refused(t, err, AlreadyPaidOut, "")
	if h, err := l.Refund(t.Context(), builds["refunded"], who, "again"); err != nil || h.RefundedAmount != 10*minutePrice {
		t.Errorf("a refund from before: %+v, %v", h, err)
	}
	if _, err := l.Refund(t.Context(), builds["returned"], who, "our fault"); err != nil {
		t.Error(err)
	}
	l.approved(t, owner, builds["free"])
	l.shows(t, owner, Sum{2, owners(20)}, map[string]Sum{Paid: {1, owners(10)}, InPayout: {1, owners(10)}, Refunded: {2, owners(20)}})

	// There is no way back that would make what is paid look unpaid.
	file, err := fs.ReadFile(store.Migrations, "migrations/0019_earning_slices.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, down, _ := strings.Cut(string(file), "-- +goose Down")
	_, err = l.pool.Exec(t.Context(), down)
	says(t, err, "0019 is not taken back")
}

// The new version starts and migrates while the old one goes on: builds are closed, owners look
// at their page, payouts are approved and read, the books are checked. Each of them takes the
// tables in an order of its own. Nobody may end in a deadlock, and what fails after the
// migration fails because the old version does not know the parts.
func TestTheMoveToPartsUnderTraffic(t *testing.T) {
	before := wholeBuilds(t)
	l := migrated(t, wide, before)
	var closed, seen atomic.Int64
	for range 10 {
		var moving atomic.Bool
		l.exec(t, `DROP SCHEMA public CASCADE`)
		l.exec(t, `CREATE SCHEMA public`)
		migrate(t, before)
		l.pool.Reset()

		ctx, stop := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		traffic := func(counted *atomic.Int64, work func(context.Context) error) {
			wg.Go(func() {
				for ctx.Err() == nil {
					err := work(context.Background())
					var pg *pgconn.PgError
					switch {
					case err == nil:
						counted.Add(1)
					case errors.As(err, &pg) && pg.Code == "40P01":
						t.Errorf("a deadlock: %v", err)
						return
					case !moving.Load():
						t.Errorf("before the migration: %v", err)
						return
					}
					time.Sleep(rand.N(10 * time.Millisecond))
				}
			})
		}
		owner := uuid.New()
		for range 6 {
			ws := uuid.New()
			traffic(&closed, func(ctx context.Context) error { return l.closedBefore0019(ctx, ws, owner) })
		}
		read := func(sql string) {
			traffic(&seen, func(ctx context.Context) error {
				_, err := l.pool.Exec(ctx, sql)
				return err
			})
		}
		read(`SELECT count(*) FROM earning_now e JOIN credit_hold h USING (build_id)`)
		read(`SELECT count(*) FROM credit_hold h LEFT JOIN earning e USING (build_id)`)
		read(`SELECT count(*) FROM owner_payout_item i JOIN earning e USING (build_id) JOIN credit_hold h USING (build_id)`)
		traffic(&seen, func(ctx context.Context) error {
			return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `SELECT count(*) FROM owner_payout`)
				if err == nil {
					_, err = tx.Exec(ctx, `SELECT count(*) FROM earning_now`)
				}
				return err
			})
		})

		time.Sleep(100 * time.Millisecond)
		moving.Store(true)
		err := db.MigrateUpFS(t.Context(), os.Getenv("DATABASE_URL"), store.Migrations, "migrations")
		time.Sleep(20 * time.Millisecond)
		stop()
		wg.Wait()
		if err != nil {
			t.Fatalf("the migration: %v", err)
		}
		checkSums(t, l.pool)
	}
	if closed.Load() < 100 || seen.Load() < 100 {
		t.Errorf("there was no traffic: %d builds closed, %d looks", closed.Load(), seen.Load())
	}
}

// closedBefore0019 reserves and closes one build as the version before the parts did it.
func (l *Ledger) closedBefore0019(ctx context.Context, ws, owner uuid.UUID) error {
	b, sum := strings.ReplaceAll(uuid.NewString(), "-", ""), 10*minutePrice
	if err := l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		if err := post(ctx, tx, entry{ws, "grant", b, sum, 0, "a test", "a test"}); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO credit_hold (build_id, workspace_id, price, first_minutes, reserved_minutes) VALUES ($1, $2, $3, 10, 10)`,
			b, ws, minutePrice); err != nil {
			return nil, err
		}
		return nil, post(ctx, tx, entry{ws, "reserve", b, -sum, sum, "a test", "a test"})
	}); err != nil {
		return err
	}
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		if _, err := tx.Exec(ctx, `
			UPDATE credit_hold SET closed_at = clock_timestamp(), charged_minutes = 10, provider_id = gen_random_uuid() WHERE build_id = $1`, b); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO earning (build_id, workspace_id, provider_id, owner_user_id, ordered_by, charged, share, network, closed_at, payable_from)
			SELECT build_id, workspace_id, provider_id, $2, gen_random_uuid(), 10 * price, 85, 'devnet', closed_at, closed_at
			  FROM credit_hold WHERE build_id = $1`, b, owner); err != nil {
			return nil, err
		}
		return nil, post(ctx, tx, entry{ws, "close", b, 0, -sum, "a test", "a test"})
	})
}
