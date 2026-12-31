//go:build integration

package db_test

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
)

// databaseAt returns a database of its own with the migrations up to version. The test applies the others.
func databaseAt(t *testing.T, version int64) *sql.DB {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	open := func(dsn string) *sql.DB {
		t.Helper()
		conn, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	name := "own_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := open(dsn).Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	own, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("DATABASE_URL is no address")
	}
	own.Path = "/" + name
	conn := open(own.String())
	goose.SetBaseFS(db.Migrations)
	t.Cleanup(func() { goose.SetBaseFS(nil) })
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpToContext(context.Background(), conn, "migrations", version); err != nil {
		t.Fatal(err)
	}
	return conn
}

// A dump of the database reads the table of the machines for a long time. Migration 0019 does not wait for its end:
// whoever comes after it would wait too, and that is every sign of life. It gives up, and works at the next start.
func TestSameComputer_ADumpIsRunning(t *testing.T) {
	conn := databaseAt(t, 15)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dump, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dump.ExecContext(ctx, `LOCK TABLE providers IN ACCESS SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	migrated := make(chan error, 1)
	go func() { migrated <- goose.UpContext(ctx, conn, "migrations") }()
	time.Sleep(time.Second) // it stands in the line by now
	if _, err := conn.ExecContext(ctx, `UPDATE providers SET last_seen_at = NOW()`); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("a sign of life has waited %v", took)
	}
	if err := <-migrated; err == nil || !strings.Contains(err.Error(), "lock timeout") {
		t.Errorf("the migration: %v", err)
	}
	if err := dump.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, conn, "migrations"); err != nil {
		t.Errorf("after the dump: %v", err)
	}
	if err := goose.DownToContext(ctx, conn, "migrations", 15); err != nil {
		t.Errorf("and back: %v", err)
	}
}
