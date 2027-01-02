//go:build integration

package db

import (
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	shared "github.com/iogrid/iogrid/coordinator/shared/db"
)

// The migrations go live in the order of their numbers, two of one release together: a database that
// has a later one without the one before is refused, and the service does not start. Back is possible at
// any time: a program from before starts on a database that is further.
func TestMigrationsGoInOrder(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	files, err := fs.Glob(Migrations, "migrations/*.sql")
	if err != nil || len(files) < 14 {
		t.Fatalf("%q, %v", files, err)
	}
	without := func(left ...string) fstest.MapFS {
		some := fstest.MapFS{}
		for _, f := range files {
			some[f] = &fstest.MapFile{}
			if some[f].Data, err = Migrations.ReadFile(f); err != nil {
				t.Fatal(err)
			}
			for _, l := range left {
				if strings.Contains(f, "/"+l) {
					delete(some, f)
				}
			}
		}
		return some
	}
	empty := func() {
		t.Helper()
		db, err := shared.OpenSQL(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if _, err := db.Exec(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
			t.Fatal(err)
		}
	}
	up := func(some fs.FS) error { return shared.MigrateUpFS(t.Context(), dsn, some, "migrations") }

	empty()
	if err := up(without("0013")); err != nil {
		t.Fatal("0014 alone: ", err)
	}
	if err := up(Migrations); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("0013 after 0014: %v", err)
	}

	empty()
	for _, step := range []struct {
		what string
		some fs.FS
	}{{"what was live before", without("0013", "0014", "0015", "0016", "0017", "0018", "0019", "0020", "0021")}, {"both", Migrations}, {"and back", without("0013", "0014", "0015", "0016", "0017", "0018", "0019", "0020", "0021")}, {"and forth", Migrations}} {
		if err := up(step.some); err != nil {
			t.Errorf("%s: %v", step.what, err)
		}
	}
}
