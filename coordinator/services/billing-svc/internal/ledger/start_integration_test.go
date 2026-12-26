//go:build integration

package ledger

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

// eachStatement is called with each statement before it goes to the database.
type eachStatement func()

func (f eachStatement) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	f()
	return ctx
}
func (eachStatement) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// upTo has the migrations before the one that begins so.
func upTo(t *testing.T, next string) fs.FS {
	t.Helper()
	files, err := fs.Glob(store.Migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	for _, name := range files {
		if name >= "migrations/"+next {
			continue
		}
		text, err := store.Migrations.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = &fstest.MapFile{Data: text}
	}
	return out
}

// beforeParts books a phone with the statements of the version before 0019, in their order.
// They are written down here because today's know the columns of 0019, and because the locks
// that they take one after the other are what a migration can come across.
type beforeParts struct{ *Ledger }

func (l beforeParts) hold(ctx context.Context, q querier, b string) (h Hold, err error) {
	err = q.QueryRow(ctx, `
		SELECT h.build_id, h.workspace_id, h.api_key, h.price, h.reserved_minutes, h.charged_minutes,
		       h.provider_id, h.reason, h.created_at, h.closed_at, h.first_minutes, h.slice,
		       EXISTS (SELECT 1 FROM credit_entry e WHERE e.kind = 'refund' AND e.reference = h.build_id)
		  FROM credit_hold h WHERE h.build_id = $1`, b).Scan(&h.BuildID, &h.WorkspaceID, &h.APIKey, &h.Price,
		&h.ReservedMinutes, &h.ChargedMinutes, &h.ProviderID, &h.Reason, &h.CreatedAt, &h.ClosedAt, &h.FirstMinutes, &h.Slice, &h.Refunded)
	return h, err
}

func (l beforeParts) reserve(ctx context.Context, ws uuid.UUID, b string) error {
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		var price int64
		if err := tx.QueryRow(ctx, `SELECT amount FROM price WHERE item = 'ios_build_minute'`).Scan(&price); err != nil {
			return nil, err
		}
		if _, err := l.hold(ctx, tx, b); !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		var open int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM credit_hold WHERE workspace_id = $1 AND reserved_minutes > 0
			   AND (closed_at IS NULL OR closed_at > now() - interval '24 hours')`, ws).Scan(&open); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO credit_hold (build_id, workspace_id, api_key, price, reserved_minutes, first_minutes)
			VALUES ($1, $2, 'ci', $3, 10, 10)`, b, ws, price); err != nil {
			return nil, err
		}
		if err := post(ctx, tx, entry{ws, "reserve", b, -10 * price, 10 * price, buildGateway, ""}); err != nil {
			return nil, err
		}
		_, err := l.hold(ctx, tx, b)
		return nil, err
	})
}

func (l beforeParts) extend(ctx context.Context, ws uuid.UUID, b string) error {
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		h, err := l.hold(ctx, tx, b)
		if err != nil {
			return nil, err
		}
		var frozen, revoked bool
		if err := tx.QueryRow(ctx, `
			SELECT frozen_at IS NOT NULL, NOT EXISTS (SELECT 1 FROM api_key WHERE revoked_at IS NULL)
			  FROM credit_account WHERE workspace_id = $1`, ws).Scan(&frozen, &revoked); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE credit_hold SET reserved_minutes = reserved_minutes + 10, slice = 1, renewed_at = clock_timestamp()
			 WHERE build_id = $1`, b); err != nil {
			return nil, err
		}
		if err := move(ctx, tx, ws, -10*h.Price, 10*h.Price); err != nil {
			return nil, err
		}
		_, err = l.hold(ctx, tx, b)
		return nil, err
	})
}

func (l beforeParts) close(ctx context.Context, ws uuid.UUID, b string, minutes int, mac, owner, person uuid.UUID) error {
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		h, err := l.hold(ctx, tx, b)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE credit_hold SET closed_at = clock_timestamp(), charged_minutes = $2, provider_id = $3 WHERE build_id = $1`,
			b, minutes, mac); err != nil {
			return nil, err
		}
		if err := move(ctx, tx, ws, h.grown(), -h.grown()); err != nil {
			return nil, err
		}
		booked := h.Reserved() - h.grown()
		if err := post(ctx, tx, entry{ws, "close", b, booked - h.Price*int64(minutes), -booked, buildGateway, ""}); err != nil {
			return nil, err
		}
		if _, err := l.hold(ctx, tx, b); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO earning (build_id, workspace_id, provider_id, owner_user_id, ordered_by,
			                     charged, share, network, closed_at, payable_from)
			SELECT build_id, workspace_id, provider_id, $2, $3, price * charged_minutes, 85, 'devnet', closed_at, closed_at
			  FROM credit_hold WHERE build_id = $1
			    ON CONFLICT (build_id) DO NOTHING`, b, owner, person); err != nil {
			return nil, err
		}
		return nil, tx.QueryRow(ctx, `
			UPDATE earning SET owner_user_id = coalesce(owner_user_id, $2), ordered_by = coalesce(ordered_by, $3)
			 WHERE build_id = $1 RETURNING owner_user_id, ordered_by`, b, owner, person).Scan(&owner, &person)
	})
}

func (l beforeParts) refund(ctx context.Context, ws uuid.UUID, b string) error {
	if _, err := l.hold(ctx, l.pool, b); err != nil {
		return err
	}
	return l.locked(ctx, ws, func(tx pgx.Tx, _ account) (*Refusal, error) {
		h, err := l.hold(ctx, tx, b)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM earning WHERE build_id = $1 FOR UPDATE`, b); err != nil {
			return nil, err
		}
		var taken bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM owner_payout_item WHERE build_id = $1 AND held)`, b).Scan(&taken); err != nil {
			return nil, err
		}
		return nil, post(ctx, tx, entry{ws, "refund", b, h.Charged(), 0, who, "a test"})
	})
}

// The version before still books while the next one starts and changes the tables. Here the
// change comes before each single statement of a booking in turn, and it has to come through.
// It did not when the two took their locks in another order. No booking may fail for 0017 and
// 0018. After 0019 the version before cannot close a build that is charged, because it does
// not know the parts of an earning: then nothing of the close stays, and the new one does it.
func TestTheVersionBeforeBooksWhileTheTablesChange(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	look := connect(t, nil)

	for _, c := range []struct{ change, after string }{{"0017", "0018"}, {"0018", "0019"}, {"0019", "0020"}} {
		tookOver := 0
		for stop := 1; ; stop++ {
			if _, err := look.Exec(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
				t.Fatal(err)
			}
			if err := db.MigrateUpFS(t.Context(), dsn, upTo(t, c.change), "migrations"); err != nil {
				t.Fatal(err)
			}

			// One connection, which knows each statement already.
			cfg, err := pgxpool.ParseConfig(dsn)
			if err != nil {
				t.Fatal(err)
			}
			next, came := func() {}, make(chan error, 1)
			cfg.MaxConns, cfg.ConnConfig.Tracer = 1, eachStatement(func() { next() })
			pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			l := beforeParts{New(pool, wide)}
			ws, mac, owner, person := l.funded(t, 1000), uuid.New(), uuid.New(), uuid.New()
			var changing bool
			var open []string
			life := func() {
				b := build()
				if err := l.reserve(t.Context(), ws, b); err != nil {
					t.Errorf("%s before statement %d: reserve: %v", c.change, stop, err)
				}
				if err := l.extend(t.Context(), ws, b); err != nil {
					t.Errorf("%s before statement %d: slice: %v", c.change, stop, err)
				}
				if err := l.close(t.Context(), ws, b, 5, mac, owner, person); err != nil {
					// 42P10: no build has only one earning any more.
					var pg *pgconn.PgError
					if c.change != "0019" || !changing || !errors.As(err, &pg) || pg.Code != "42P10" {
						t.Errorf("%s before statement %d: close: %v", c.change, stop, err)
					}
					open = append(open, b)
					return
				}
				if err := l.refund(t.Context(), ws, b); err != nil {
					t.Errorf("%s before statement %d: refund: %v", c.change, stop, err)
				}
			}
			life()

			count := 0
			next = func() {
				if count++; count != stop {
					return
				}
				changing = true
				go func() { came <- db.MigrateUpFS(context.Background(), dsn, upTo(t, c.after), "migrations") }()
				for { // until the change waits for this booking, or is through
					var waits bool
					if err := look.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
						WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waits); err != nil {
						t.Errorf("nobody looked: %v", err)
						return
					}
					if waits {
						return
					}
					select {
					case err := <-came:
						came <- err
						return
					case <-time.After(2 * time.Millisecond):
					}
				}
			}
			life()
			next = func() {}
			if count < stop {
				pool.Close()
				t.Logf("%s: tried before each of %d statements, the new version closed %d builds", c.change, count, tookOver)
				if count < 40 || (tookOver > 0) != (c.change == "0019") {
					t.Error("that is not what this test is for")
				}
				break
			}
			if err := <-came; err != nil {
				t.Errorf("%s before statement %d: the change: %v", c.change, stop, err)
			}
			life()
			pool.Close()
			if err := db.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
				t.Error(err)
			}
			now := New(look, wide)
			for _, b := range open {
				tookOver++
				h, err := now.Close(t.Context(), b, ws, ranFor(5*time.Minute, mac, owner, person))
				if err != nil || h.ChargedMinutes != 5 {
					t.Errorf("%s before statement %d: the new version closes it: %+v, %v", c.change, stop, h, err)
				}
			}
			if n := now.count(t, `credit_hold WHERE closed_at IS NULL`); n != 0 {
				t.Errorf("%s before statement %d: %d builds are open", c.change, stop, n)
			}
			checkSums(t, look)
		}
	}
}
