//go:build integration

package store

import (
	"context"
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s := NewPostgres(testPool(t), nil)
	for range 20 {
		started := make(chan error, 3)
		for range cap(started) {
			go func() { started <- s.EnsureSchema(ctx) }()
		}
		for range cap(started) {
			if err := <-started; err != nil {
				t.Fatal(err)
			}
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
