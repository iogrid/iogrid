//go:build integration

package db_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// Migration 0005 against a real Postgres: a token issued before it still pairs
// one machine, and nothing in the table can be used as a token. It needs an
// empty throwaway database in DATABASE_URL.
func TestPairingTokensAreHashed(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	goose.SetBaseFS(db.Migrations)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpToContext(ctx, conn, "migrations", 4); err != nil {
		t.Fatal(err)
	}

	const old, expired = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
	owner := uuid.NewString()
	insert := `INSERT INTO pairing_tokens (token, owner_user_id, expires_at) VALUES ($1, $2, $3)`
	if _, err := conn.ExecContext(ctx, insert, old, owner, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, insert, expired, owner, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, conn, "migrations"); err != nil {
		t.Fatal(err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := store.NewPostgres(pool)
	pair := func(token string) error {
		p := &store.Provider{PublicKey: []byte(uuid.NewString())}
		if err := s.Pair(ctx, token, p); err != nil {
			return err
		}
		if p.OwnerUserID != owner {
			t.Errorf("the machine went to %q", p.OwnerUserID)
		}
		return nil
	}
	fresh, err := s.IssuePairingToken(ctx, owner, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	rows, err := conn.QueryContext(ctx, `SELECT token FROM pairing_tokens`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	stored := 0
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		stored++
		if v == old || v == expired || v == fresh {
			t.Error("a token is stored as it is")
		}
		if pair(v) == nil {
			t.Error("a stored value was accepted as a token")
		}
	}
	if rows.Err() != nil || stored != 3 {
		t.Fatalf("%d rows read, want 3: %v", stored, rows.Err())
	}

	for name, tok := range map[string]string{"issued before the migration": old, "issued after it": fresh} {
		if err := pair(tok); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if pair(tok) == nil {
			t.Errorf("%s: accepted twice", name)
		}
	}
	if pair(expired) == nil {
		t.Error("an expired token was accepted")
	}

	// Going back must not turn an open hash into a token.
	open, err := s.IssuePairingToken(ctx, owner, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := goose.DownToContext(ctx, conn, "migrations", 4); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pairing_tokens WHERE consumed_at IS NULL`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d open tokens left after going back (%v); one of them was %d characters", left, err, len(open))
	}
}
