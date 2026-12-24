//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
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
