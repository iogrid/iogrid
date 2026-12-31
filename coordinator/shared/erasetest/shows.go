package erasetest

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// secret are the columns that may open something, or are made from what opens something.
var secret = regexp.MustCompile(`(?i)hash|secret|token|sealed|nonce|key|raw|sha256|print|signed`)

// Shows is for the file that a person gets when they ask what is kept about them. It wants every table of
// the service to be in that file, or in nobody with the reason why it is not; and every column that may be
// a secret to be left out, or to stand in harmless ("table.column", with blanks between them). It runs
// every query once.
func Shows(t *testing.T, db interface {
	DB
	kept.DB
}, file []kept.Table, nobody map[string]string, harmless string) {
	t.Helper()
	columns := map[string]map[string]string{}
	rows, err := db.Query(context.Background(), `SELECT table_name, column_name, data_type FROM information_schema.columns WHERE table_schema = 'public'`)
	if err != nil {
		t.Fatal(err)
	}
	var table, column, kind string
	if _, err := pgx.ForEachRow(rows, []any{&table, &column, &kind}, func() error {
		if columns[table] == nil {
			columns[table] = map[string]string{}
		}
		columns[table][column] = kind
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	fine := map[string]bool{}
	for _, name := range strings.Fields(harmless) {
		table, column, _ := strings.Cut(name, ".")
		if columns[table][column] == "" {
			t.Errorf("there is no column %s", name)
		}
		fine[name] = true
	}
	thoughtOf := map[string]bool{}
	for _, k := range file {
		thoughtOf[k.Name] = true
		if columns[k.Name] == nil {
			t.Errorf("there is no table %s", k.Name)
			continue
		}
		if k.What == "" {
			t.Errorf("%s: nobody says what it is", k.Name)
		}
		out := map[string]bool{}
		for _, name := range strings.Fields(k.Without) {
			name, _, inside := strings.Cut(name, ".")
			if columns[k.Name][name] == "" {
				t.Errorf("%s has no column %s", k.Name, name)
			}
			out[name] = out[name] || !inside
		}
		for name := range k.Instead {
			if name, _, _ = strings.Cut(name, "."); columns[k.Name][name] == "" {
				t.Errorf("%s has no column %s", k.Name, name)
			}
		}
		for column, kind := range columns[k.Name] {
			if (kind == "bytea" || secret.MatchString(column)) && !out[column] && !fine[k.Name+"."+column] && !younger(k.Name, column) {
				t.Errorf("%s.%s may be a secret: leave it out of the file, or say that it is harmless", k.Name, column)
			}
		}
	}
	for table, why := range nobody {
		if columns[table] == nil || thoughtOf[table] || why == "" {
			t.Errorf("%s is not there, or is in the file, or nobody says why it is not", table)
		}
		thoughtOf[table] = true
	}
	for _, table := range tables(t, db) {
		if !thoughtOf[table] && !younger(table, "") {
			t.Errorf("%s: does it know anything about a person? Then it belongs into the file that they get when they ask. Else say here why not", table)
		}
	}

	parts, err := kept.Read(context.Background(), db, file, kept.Person{ID: uuid.New(), Workspaces: []uuid.UUID{uuid.New()}, Mails: []string{"nobody@example.org"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range parts {
		t.Errorf("%s shows %d rows to somebody who is not here", p.Name, p.Of)
	}
}

// Found reads the file of somebody who is in every table of it, and gives its text back. It fails for a
// table without a row of theirs, and for a row that has one of the marks of somebody else.
func Found(t *testing.T, db kept.DB, file []kept.Table, of kept.Person, others ...string) string {
	t.Helper()
	parts, err := kept.Read(context.Background(), db, file, of)
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	there := map[string]bool{}
	for _, p := range parts {
		there[p.Name] = true
		for _, row := range p.Rows {
			text.WriteString(p.Name + " " + string(row) + "\n")
			for _, mark := range others {
				if strings.Contains(strings.ToLower(string(row)), strings.ToLower(mark)) {
					t.Errorf("%s shows what is not theirs: %s", p.Name, row)
				}
			}
		}
	}
	for _, k := range file {
		if !there[k.Name] {
			t.Errorf("%s: the file has nothing of it. Put the person in, or look at whose its rows are", k.Name)
		}
	}
	return text.String()
}
