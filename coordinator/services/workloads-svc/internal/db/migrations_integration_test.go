//go:build integration

package db

import (
	"os"
	"testing"
	"time"

	shared "github.com/iogrid/iogrid/coordinator/shared/db"
)

// A second Pod that starts waits until the first one has migrated: both would run the same migration.
// It empties the database in DATABASE_URL.
func TestPodsMigrateOneAfterTheOther(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	db, err := shared.OpenSQL(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	first, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	if _, err := first.ExecContext(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public; SELECT pg_advisory_lock(hashtext('goose'))`); err != nil {
		t.Fatal(err)
	}

	second := make(chan error, 1)
	go func() { second <- Apply(t.Context(), dsn) }()
	select {
	case err := <-second:
		t.Fatalf("the second does not wait for the first: %v", err)
	case <-time.After(2 * time.Second):
	}
	if _, err := first.ExecContext(t.Context(), `SELECT pg_advisory_unlock(hashtext('goose'))`); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	var there bool
	if err := db.QueryRow(`SELECT to_regclass('workload_assignments') IS NOT NULL`).Scan(&there); err != nil || !there {
		t.Errorf("not migrated: %v", err)
	}
}
