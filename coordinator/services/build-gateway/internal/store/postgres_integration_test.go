//go:build integration

package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:55434/build_gateway_test?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err == nil {
		t.Cleanup(pool.Close)
		err = pool.Ping(ctx)
	}
	if err != nil {
		t.Skipf("no PostgreSQL: %v", err)
	}
	return pool
}

// The autoscaler starts several pods at once.
func TestEnsureSchema_ThreePodsAtOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin := testPool(t)
	for range 10 {
		name := fmt.Sprintf("pods_%d", time.Now().UnixNano())
		if _, err := admin.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
			t.Fatal(err)
		}
		cfg := admin.Config()
		cfg.ConnConfig.RuntimeParams["search_path"] = name
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		s := NewPostgres(pool, nil)
		for _, when := range []string{"without any table", "with all tables"} {
			started := make(chan error, 3)
			for range cap(started) {
				go func() { started <- s.EnsureSchema(ctx) }()
			}
			for range cap(started) {
				if err := <-started; err != nil {
					t.Errorf("%s: %v", when, err)
				}
			}
		}
		pool.Close()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Fatal(err)
		}
	}
}

// Orders of one customer and files of all that come at the same moment, on several pods:
// each has to see those before it, or the limit does not hold.
func TestLimits_OneAfterTheOther(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := NewPostgres(testPool(t), nil)
	if err := s.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	// atOnce calls try 40 times and returns how often it was not refused.
	atOnce := func(refusal error, try func(n int) error) (taken int) {
		t.Helper()
		begin, done := make(chan struct{}), make(chan error)
		for n := range 40 {
			go func() { <-begin; done <- try(n) }()
		}
		close(begin)
		for range 40 {
			if err := <-done; err == nil {
				taken++
			} else if !errors.Is(err, refusal) {
				t.Error(err)
			}
		}
		return taken
	}
	for round := range 5 {
		name := fmt.Sprintf("limits-%d-%d", time.Now().UnixNano(), round)
		if n := atOnce(builds.ErrTooManyBuilds, func(n int) error {
			return s.Create(ctx, &builds.Build{ID: fmt.Sprint(name, "-", n), WorkspaceID: name}, 5)
		}); n != 5 {
			t.Errorf("%d builds taken, 5 allowed", n)
		}
		if n := atOnce(builds.ErrStoreFull, func(n int) error {
			f := builds.StoredFile{Key: fmt.Sprint(name, "/", n), Place: fmt.Sprint(n), BuildID: name, WorkspaceID: name, Bytes: 100}
			return s.Reserve(ctx, f, func(with builds.Usage) error {
				time.Sleep(5 * time.Millisecond) // time for the others to look as well
				if with.Customer > 1000 {
					return builds.ErrStoreFull
				}
				return nil
			})
		}); n != 10 {
			t.Errorf("%d files taken, there is room for 10", n)
		}
		if err := s.Release(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
}

// A key that is a day old finds no build any more, and its row does not stay for ever.
func TestForgetOrders(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	now := time.Now()
	s := NewPostgres(testPool(t), func() time.Time { return now })
	if err := s.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("orders-%d", now.UnixNano())
	order := func(key string) {
		t.Helper()
		b := &builds.Build{ID: name + key, WorkspaceID: name}
		b.Order = &builds.Order{Key: key, Fingerprint: []byte("f")}
		if err := s.Create(ctx, b, 5); err != nil {
			t.Fatal(err)
		}
	}
	order("old")
	now = now.Add(23 * time.Hour)
	order("new")
	now = now.Add(time.Hour)
	if err := s.ForgetOrders(ctx); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := s.pool.QueryRow(ctx, `SELECT string_agg(key, ' ') FROM build_gateway_orders WHERE workspace_id = $1`, name).Scan(&left); err != nil || left != "new" {
		t.Errorf("left: %q, %v", left, err)
	}
}

// The free time of the phones of one workspace that ended in a day. The two stores say the same.
func TestAwayBefore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pg := NewPostgres(testPool(t), nil)
	if err := pg.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	name := fmt.Sprintf("away-%d", now.UnixNano())
	ended := func(ago time.Duration) *time.Time { at := now.Add(-ago); return &at }
	for of, s := range map[string]builds.Store{"PostgreSQL": pg, "memory": NewInMemory(nil)} {
		for i, b := range []builds.Build{
			{FinishedAt: ended(0), Hold: &builds.Hold{AwaySeconds: new(1)}},
			{FinishedAt: ended(24*time.Hour - time.Second), Hold: &builds.Hold{AwaySeconds: new(20)}},
			{FinishedAt: ended(24 * time.Hour), Hold: &builds.Hold{AwaySeconds: new(300)}},
			{FinishedAt: ended(-time.Second), Hold: &builds.Hold{AwaySeconds: new(4000)}},
			{FinishedAt: ended(time.Hour), Hold: &builds.Hold{AwaySeconds: new(50000)}, WorkspaceID: name + "-other"},
			{FinishedAt: ended(time.Hour), Hold: &builds.Hold{AwaySeconds: new(600000), End: builds.EndOwn}}, // free anyway
			{FinishedAt: ended(time.Hour), Hold: &builds.Hold{}},
			{FinishedAt: ended(time.Hour)},
			{Status: builds.StatusRunning, Hold: &builds.Hold{Open: true}},
		} {
			b.ID, b.SubmittedAt = fmt.Sprint(name, "-", i), now.Add(-30*time.Hour)
			b.WorkspaceID, b.Status = cmp.Or(b.WorkspaceID, name), cmp.Or(b.Status, builds.StatusSucceeded)
			if err := s.Create(ctx, &b, 100); err != nil {
				t.Fatal(err)
			}
		}
		if away, err := s.AwayBefore(ctx, name, now.Add(-24*time.Hour), now); err != nil || away != 21*time.Second {
			t.Errorf("%s: %s, %v", of, away, err)
		}
		if away, err := s.AwayBefore(ctx, name+"-nobody", now.Add(-24*time.Hour), now); err != nil || away != 0 {
			t.Errorf("%s, a workspace without a phone: %s, %v", of, away, err)
		}
	}
}

// Orders that arrive while a workspace is closed: each is there when Close returns, for its caller
// to end, or it is refused. None comes later, and no key of an order stays.
func TestClose_WhileOrdersArrive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := NewPostgres(testPool(t), nil)
	if err := s.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("closing-%d", time.Now().UnixNano())
	order := func(workspace string, n int) error {
		return s.Create(ctx, &builds.Build{ID: fmt.Sprintf("%s-%d", workspace, n), WorkspaceID: workspace,
			Job: builds.Job{Order: &builds.Order{Key: fmt.Sprint(n), Fingerprint: []byte("f")}}}, 1000)
	}
	count := func(table, workspace string) (n int) {
		t.Helper()
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE workspace_id = $1`, workspace).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var all sync.WaitGroup
	var taken atomic.Int64
	for n := range 40 {
		all.Go(func() {
			switch err := order(name, n); {
			case err == nil:
				taken.Add(1)
			case !errors.Is(err, builds.ErrWorkspaceClosed):
				t.Error(err)
			}
		})
	}
	if err := errors.Join(order(name+"-other", 0), s.Close(ctx, name)); err != nil {
		t.Fatal(err)
	}
	there := count("build_gateway_builds", name)
	all.Wait()
	if after := count("build_gateway_builds", name); after != there || int64(after) != taken.Load() {
		t.Errorf("%d orders were there when the workspace was closed, %d are there now, %d were taken", there, after, taken.Load())
	}
	if err := errors.Join(s.Close(ctx, name), order(name+"-other", 1)); err != nil {
		t.Error(err)
	}
	if n := count("build_gateway_orders", name); n != 0 {
		t.Errorf("%d keys of orders stay", n)
	}
	if n := count("build_gateway_orders", name+"-other"); n != 2 {
		t.Errorf("somebody else has %d keys of orders, want 2", n)
	}
	if err := order(name, 41); !errors.Is(err, builds.ErrWorkspaceClosed) {
		t.Errorf("an order afterwards: %v", err)
	}
}

// The schema step of a new pod and a request on an old one must not wait for each other:
// PostgreSQL ends one of them then, and if it is the step, the new pod does not start.
func TestEnsureSchema_BesideARequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s := NewPostgres(testPool(t), nil)
	if err := s.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	id := "schema-" + time.Now().Format(time.RFC3339Nano)
	if err := s.Create(ctx, &builds.Build{ID: id, WorkspaceID: id}, 1); err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	_, err := s.Update(ctx, id, func(*builds.Build) error { // it holds the lock of its row
		go func() { started <- s.EnsureSchema(ctx) }()
		for { // until the step waits
			var n int
			if err := s.pool.QueryRow(ctx, `
SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%CREATE TABLE IF NOT EXISTS build_gateway_builds%' AND pid <> pg_backend_pid()`).Scan(&n); err != nil || n > 0 {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	if err != nil {
		t.Errorf("the request: %v", err)
	}
	if err := <-started; err != nil {
		t.Errorf("the start: %v", err)
	}
}
