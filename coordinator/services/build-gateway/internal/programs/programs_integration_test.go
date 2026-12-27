//go:build integration

package programs

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOnlyItsOwnWorkspaceFindsAProgram(t *testing.T) {
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tables := NewTables(pool)
	for range 2 {
		if err := tables.EnsureSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{
		`DELETE FROM programs WHERE id IN ('p', 'job')`,
		`INSERT INTO programs (id, workspace_id, user_id, key_name, spec, port, state) VALUES ('p', 'mine', 'u', 'k', '{}', 80, 'ready'), ('job', 'mine', 'u', 'k', '{}', 0, 'ready')`,
		`INSERT INTO program_runs (id, program_id, copy, provider_id, state, ended_at) VALUES ('old', 'p', 1, 'a', 'gone', now()),
('second', 'p', 2, 'b', 'ready', NULL), ('first', 'p', 1, 'c', 'ready', NULL), ('later', 'p', 3, 'd', 'starting', NULL)`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := tables.Ready(ctx, "mine", "p")
	if want := []Run{{"first", "c"}, {"second", "b"}}; err != nil || !slices.Equal(runs, want) {
		t.Errorf("ready are %v, %v, want %v", runs, err, want)
	}
	for c, want := range map[[2]string]error{
		{"other", "p"}: ErrNotFound, {"mine", "nothing"}: ErrNotFound, {"mine", "job"}: ErrNoPort, {"other", "job"}: ErrNotFound,
	} {
		if _, err := tables.Ready(ctx, c[0], c[1]); !errors.Is(err, want) {
			t.Errorf("%v: %v", c, err)
		}
	}
	// A copy has one run at a time.
	if _, err := pool.Exec(ctx, `INSERT INTO program_runs (id, program_id, copy, state) VALUES ('twice', 'p', 1, 'waiting')`); err == nil {
		t.Error("two runs of one copy at the same time")
	}
}
