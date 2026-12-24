//go:build integration

package db

import (
	"context"
	"os"
	"testing"
	"testing/fstest"
	"time"
)

// A second pod waits until the first one has migrated. It needs an empty
// throwaway database in DATABASE_URL.
func TestMigrationsTakeTurns(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	first, err := OpenSQL(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	conn, err := first.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtext('goose'))`); err != nil {
		t.Fatal(err)
	}

	files := fstest.MapFS{"m/0001_one.sql": {Data: []byte("-- +goose Up\nCREATE TABLE turns (n int);\n-- +goose Down\nDROP TABLE turns;\n")}}
	second := make(chan error, 1)
	go func() { second <- MigrateUpFS(ctx, dsn, files, "m") }()
	select {
	case err := <-second:
		t.Fatalf("the second did not wait: %v", err)
	case <-time.After(2 * time.Second):
	}
	var there bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('turns') IS NOT NULL`).Scan(&there); err != nil || there {
		t.Fatalf("the second has migrated already: %v, %v", there, err)
	}

	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext('goose'))`); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('turns') IS NOT NULL`).Scan(&there); err != nil || !there {
		t.Fatalf("not migrated: %v", err)
	}
	// It has let go of the lock, so the next pod does not wait for ever.
	if err := MigrateUpFS(ctx, dsn, files, "m"); err != nil {
		t.Fatal(err)
	}
}
