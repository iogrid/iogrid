package erasetest

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Words is for a service whose rows mostly stay, because they are about money or about work that was
// done: it wants every column that can hold words or an id to be named, "table.column", under the reason
// why it may stay or how it goes. So whoever adds one has to say what becomes of it when a person leaves.
// why has the reason first, then the columns with blanks between them.
func Words(t *testing.T, db DB, why map[string]string) {
	t.Helper()
	rows, err := db.Query(context.Background(), `
		SELECT c.table_name || '.' || c.column_name
		  FROM information_schema.columns c JOIN information_schema.tables t USING (table_schema, table_name)
		 WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE' AND c.table_name <> 'goose_db_version'
		   AND c.data_type NOT IN ('boolean', 'smallint', 'integer', 'bigint', 'numeric', 'real', 'double precision',
		                           'date', 'interval', 'timestamp with time zone', 'timestamp without time zone')
		 ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(all) == 0 {
		t.Fatalf("the columns: %v, %v", all, err)
	}
	said := map[string]bool{}
	for reason, columns := range why {
		for _, column := range strings.Fields(columns) {
			if said[column] {
				t.Errorf("%s is named twice", column)
			}
			said[column] = true
			if !slices.Contains(all, column) {
				t.Errorf("there is no column %s (%s)", column, reason)
			}
		}
	}
	for _, column := range all {
		if table, name, _ := strings.Cut(column, "."); !said[column] && !younger(table, name) {
			t.Errorf("%s: what becomes of it when a person leaves? Say it here, and do it where the account is closed", column)
		}
	}
}
