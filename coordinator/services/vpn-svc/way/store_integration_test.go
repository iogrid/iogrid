//go:build integration

package way

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/db"
)

// Run: DATABASE_URL=postgres://... go test -tags integration ./way
func init() {
	stores["postgres"] = func(t *testing.T) Store {
		url := os.Getenv("DATABASE_URL")
		if url == "" {
			t.Skip("DATABASE_URL is not set")
		}
		if err := db.Apply(t.Context(), url); err != nil {
			t.Fatal(err)
		}
		pool, err := pgxpool.New(t.Context(), url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return Postgres{pool}
	}
}

// Of two new codes of one account at the same moment one counts. The trigger makes that moment long enough.
func TestNewCodesAtTheSameMoment(t *testing.T) {
	p := stores["postgres"](t).(Postgres)
	if _, err := p.Pool.Exec(t.Context(), `
		CREATE FUNCTION slowly() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM pg_sleep(0.3); RETURN NEW; END';
		CREATE TRIGGER slowly BEFORE INSERT ON vpn_way_codes FOR EACH ROW EXECUTE FUNCTION slowly()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = p.Pool.Exec(context.Background(), `DROP FUNCTION slowly() CASCADE`) })
	account, done := uuid.NewString(), make(chan error)
	for _, code := range []string{"one", "two"} {
		go func() { done <- p.AddCode(t.Context(), hash(account+code), account, time.Now().Add(time.Minute)) }()
	}
	if err := errors.Join(<-done, <-done); err != nil {
		t.Fatal(err)
	}
	var open int
	if err := p.Pool.QueryRow(t.Context(), `SELECT count(*) FROM vpn_way_codes WHERE account_id = $1`, account).Scan(&open); err != nil || open != 1 {
		t.Fatalf("%d codes count, %v", open, err)
	}
}
