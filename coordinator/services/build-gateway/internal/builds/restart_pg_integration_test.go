//go:build integration

// Runs every test of restart_test.go on Postgres (#843). It empties the tables
// build_gateway_*, so give it a database of its own:
//
//	docker run --rm -d -p 55434:5432 \
//	    -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=build_gateway_test \
//	    postgres:16
//	go test -tags=integration ./internal/builds/...
//
// BUILD_GATEWAY_TEST_DATABASE_URL overrides the address. Skips if there is no
// database.

package builds_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

func init() {
	newRestartStore = func(t *testing.T, now func() time.Time) builds.Store {
		t.Helper()
		dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
		if dsn == "" {
			dsn = "postgres://postgres:postgres@localhost:55434/build_gateway_test?sslmode=disable"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Skipf("postgres pool create failed (%q): %v", dsn, err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Skipf("postgres ping failed (%q): %v", dsn, err)
		}
		pg := store.NewPostgres(pool, now)
		if err := pg.EnsureSchema(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `TRUNCATE build_gateway_builds, build_gateway_files, build_gateway_install_files, build_gateway_closed_workspaces CASCADE`); err != nil {
			t.Fatal(err)
		}
		return pg
	}
}
