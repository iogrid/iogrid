//go:build integration

package ledger

import (
	"context"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

// The version before still books while the next one starts and changes the tables. Here the
// change comes before each single statement of a booking in turn: no booking may fail for it,
// and the change has to come through. It did not when the two took their locks in another order.
func TestTheVersionBeforeBooksWhileTheTablesChange(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	files, err := fs.Glob(store.Migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	// upTo has the migrations whose names are not above this one.
	upTo := func(last string) fs.FS {
		out := fstest.MapFS{}
		for _, name := range files {
			if name[len("migrations/"):] > last {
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
	look := connect(t, nil)

	for _, c := range []struct{ from, to string }{{"0017", "0018"}, {"0018", "0019"}} {
		for stop := 1; ; stop++ {
			if _, err := look.Exec(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
				t.Fatal(err)
			}
			if err := db.MigrateUpFS(t.Context(), dsn, upTo(c.from), "migrations"); err != nil {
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
			l := New(pool, wide)
			ws, mac := l.funded(t, 1000), uuid.New()
			life := func() {
				o := order(ws, 10)
				if _, err := l.Reserve(t.Context(), o); err != nil {
					t.Errorf("%s before statement %d: reserve: %v", c.from, stop, err)
				}
				if _, err := l.Close(t.Context(), o.BuildID, ws, ran(5*time.Minute, mac)); err != nil {
					t.Errorf("%s before statement %d: close: %v", c.from, stop, err)
				}
				if _, err := l.Refund(t.Context(), o.BuildID, who, "a test"); err != nil {
					t.Errorf("%s before statement %d: refund: %v", c.from, stop, err)
				}
			}
			life()

			count := 0
			next = func() {
				if count++; count != stop {
					return
				}
				go func() { came <- db.MigrateUpFS(context.Background(), dsn, upTo(c.to), "migrations") }()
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
				t.Logf("from %s: tried before each of %d statements", c.from, count)
				break
			}
			if err := <-came; err != nil {
				t.Errorf("%s before statement %d: the change: %v", c.from, stop, err)
			}
			life()
			pool.Close()
			if err := db.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
				t.Error(err)
			}
			checkSums(t, look)
		}
	}
}
