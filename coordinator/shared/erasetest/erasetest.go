// Package erasetest finds what a database still has of a person whose account was deleted. It reads
// the names of the tables from the database, so a table that somebody adds later is asked too.
package erasetest

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// DB is a pool or a connection.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// younger: this table or column came after the test. scripts/old-code-on-new-tables.sh runs the tests of the version before
// on the tables of this one, and that version cannot have thought about them.
func younger(table, column string) bool {
	return slices.Contains(strings.Fields(os.Getenv("IOGRID_NEW_TABLES")), table) ||
		column != "" && slices.Contains(strings.Fields(os.Getenv("IOGRID_NEW_COLUMNS")), column)
}

// Knows fails for every table that has nothing with one of the marks, but for those in nobody, each
// with the reason why it can know nobody. So a test cannot pass by leaving a new table out: either
// it puts the person into the table, or somebody has thought about it.
func Knows(t *testing.T, db DB, nobody map[string]string, marks ...string) {
	t.Helper()
	all := tables(t, db)
	for _, table := range all {
		_, without := nobody[table]
		found := with(t, db, table, marks)
		switch {
		case without && len(found) > 0:
			t.Errorf("%s has the person in it, and the test says that it knows nobody: %s", table, found[0])
		case !without && len(found) == 0 && !younger(table, ""):
			t.Errorf("%s: the test has not put the person in it. Do that, or say why it knows nobody", table)
		}
	}
	for table := range nobody {
		if !slices.Contains(all, table) {
			t.Errorf("there is no table %s", table)
		}
	}
}

// Forgotten fails for every row that still has one of the marks: an address, a name, an id. stays
// names the tables that keep the mark which is its value's first word, with the reason after it.
func Forgotten(t *testing.T, db DB, stays map[string]string, marks ...string) {
	t.Helper()
	for _, table := range tables(t, db) {
		look := marks
		if why, ok := stays[table]; ok {
			kept, reason, _ := strings.Cut(why, " ")
			if reason == "" {
				t.Errorf("%s keeps something, and nobody says why", table)
			}
			look = slices.DeleteFunc(slices.Clone(marks), func(m string) bool { return m == kept })
			if len(look) == len(marks) {
				t.Errorf("%s keeps %q, which is no mark", table, kept)
			}
		}
		for _, row := range with(t, db, table, look) {
			t.Errorf("%s still knows the person: %s", table, row)
		}
	}
}

func tables(t *testing.T, db DB) []string {
	t.Helper()
	rows, err := db.Query(context.Background(), `SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE' AND table_name <> 'goose_db_version' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(all) == 0 {
		t.Fatalf("the tables: %v, %v", all, err)
	}
	return all
}

func with(t *testing.T, db DB, table string, marks []string) []string {
	t.Helper()
	rows, err := db.Query(context.Background(), fmt.Sprintf(`SELECT x::text FROM %s x
		WHERE EXISTS (SELECT 1 FROM unnest($1::text[]) mark WHERE strpos(lower(x::text), lower(mark)) > 0)`, pgx.Identifier{table}.Sanitize()), marks)
	if err != nil {
		t.Fatal(err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return found
}
