//go:build integration

// Runs the shared bind contract (bind_contract_test.go)
// against real Postgres. See inner_ip_postgres_integration_test.go for how to
// point DATABASE_URL at a throwaway database.

package store

import "testing"

func newPostgresStore(t *testing.T) Store {
	pool, cleanup := newPostgresFixture(t)
	t.Cleanup(cleanup)
	return &Postgres{pool: pool}
}

func TestPostgres_BindContract(t *testing.T) {
	runBindContract(t, newPostgresStore)
}
