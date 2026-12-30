//go:build integration

package way

import (
	"os"
	"testing"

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
