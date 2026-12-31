//go:build integration

package db

import (
	"context"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pressly/goose/v3"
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

// A pod makes an index without locking the table, and another one starts meanwhile. PostgreSQL finishes
// such an index only when each older statement is over, and one that waits in it for the lock is one of them.
func TestAnIndexIsMadeWhileAnotherPodStarts(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	look, err := OpenSQL(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer look.Close()
	if _, err := look.ExecContext(ctx, `DROP TABLE IF EXISTS goose_db_version, turns`); err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"m/0001_one.sql": {Data: []byte("-- +goose Up\nCREATE TABLE turns (n int);\n-- +goose Down\nDROP TABLE turns;\n")}}
	if err := MigrateUpFS(ctx, dsn, files, "m"); err != nil {
		t.Fatal(err)
	}
	files["m/0002_index.sql"] = &fstest.MapFile{Data: []byte("-- +goose NO TRANSACTION\n-- +goose Up\n" +
		"DROP INDEX CONCURRENTLY IF EXISTS turns_n;\nCREATE INDEX CONCURRENTLY turns_n ON turns (n);\n-- +goose Down\nDROP INDEX turns_n;\n")}

	// Somebody writes to the table, so that the index is not finished before the second pod is there.
	writes, err := look.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writes.Rollback() }()
	if _, err := writes.ExecContext(ctx, `INSERT INTO turns VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	// goose knows one set of files in a process, and MigrateUpFS takes it away at its end. Two pods are two
	// processes, so here both share it.
	goose.SetBaseFS(files)
	defer goose.SetBaseFS(nil)
	done := make(chan error, 2)
	pod := func() {
		own, err := OpenSQL(dsn)
		if err != nil {
			done <- err
			return
		}
		defer own.Close()
		done <- migrate(ctx, own, "m")
	}
	go pod()
	for begun := false; !begun; time.Sleep(50 * time.Millisecond) {
		if err := look.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
			WHERE query LIKE 'CREATE INDEX CONCURRENTLY turns_n%' AND wait_event_type = 'Lock')`).Scan(&begun); err != nil {
			t.Fatal(err)
		}
	}
	go pod()
	time.Sleep(time.Second)
	if err := writes.Commit(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	var valid bool
	if err := look.QueryRowContext(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = 'turns_n'::regclass`).Scan(&valid); err != nil || !valid {
		t.Errorf("the index is good: %v, %v", valid, err)
	}
}
