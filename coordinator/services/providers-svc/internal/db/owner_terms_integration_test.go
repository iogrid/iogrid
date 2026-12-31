//go:build integration

package db_test

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
)

// Migration 0015 takes over the yes that lay in the question for a check, once for each owner. An account that has been
// deleted has given all of its computers back, and nothing of it comes back here.
func TestTheYesOfADeletedAccountStaysAway(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := "terms_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	own, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("DATABASE_URL is no address")
	}
	own.Path = "/" + name
	conn, err := sql.Open("pgx", own.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	goose.SetBaseFS(db.Migrations)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpToContext(ctx, conn, "migrations", 14); err != nil {
		t.Fatal(err)
	}

	here, gone := uuid.NewString(), uuid.NewString()
	for i, c := range []struct {
		owner string
		back  bool
	}{{here, false}, {here, false}, {here, true}, {gone, true}} {
		id := uuid.NewString()
		if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id, owner_user_id, display_name, public_key, removed_at)
			VALUES ($1, $2, '', $3, CASE WHEN $4 THEN NOW() END)`, id, c.owner, []byte{byte(i)}, c.back); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO build_checks (provider_id, asked_by, terms_version) VALUES ($1, $2, '2026-12-26')`, id, c.owner); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.UpContext(ctx, conn, "migrations"); err != nil {
		t.Fatal(err)
	}
	for owner, want := range map[string]int{here: 1, gone: 0} {
		var rows int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM owner_terms WHERE owner_user_id = $1`, owner).Scan(&rows); err != nil || rows != want {
			t.Errorf("%d rows, want %d: %v", rows, want, err)
		}
	}
}
