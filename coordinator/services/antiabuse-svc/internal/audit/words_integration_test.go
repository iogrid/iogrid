//go:build integration

package audit

import (
	"database/sql"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// What every column that can hold words or an id is for, and what becomes of it when a person leaves.
func TestEveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	handle, err := sql.Open("pgx", dsn())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	db, err := pgx.Connect(t.Context(), dsn())
	if err != nil {
		t.Skipf("no PostgreSQL: %v", err)
	}
	defer func() { _ = db.Close(t.Context()) }()
	if err := NewPruner(PrunerOptions{DB: handle}).EnsureIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	erasetest.Words(t, db, map[string]string{
		"goes: the pruner deletes every row after the 90 days that docs/LEGAL.md asks for. An abuse is still to be answered for when the account is gone": `
			antiabuse_audit.check_type antiabuse_audit.customer_id antiabuse_audit.decision antiabuse_audit.payload antiabuse_audit.provider_id
			antiabuse_audit.reason antiabuse_audit.target antiabuse_audit.trace_id
		`,
	})
	erasetest.Shows(t, db, nil, map[string]string{
		"antiabuse_audit": "nothing writes into it today. What does so one day gives this service a list and a door, as the others have them (package kept)",
	}, "")
}
