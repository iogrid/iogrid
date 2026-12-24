package db

import (
	"strings"
	"testing"
)

// Two branches can both add the next number. Git sees no conflict, because the names
// differ, but goose refuses the two, and the service does not start.
func TestMigrations_EachNumberOnce(t *testing.T) {
	files, err := Migrations.ReadDir("migrations")
	if err != nil || len(files) == 0 {
		t.Fatalf("%d migrations, %v", len(files), err)
	}
	seen := map[string]string{}
	for _, f := range files {
		number, _, _ := strings.Cut(f.Name(), "_")
		if other, ok := seen[number]; ok {
			t.Errorf("%s and %s have the same number", other, f.Name())
		}
		seen[number] = f.Name()
	}
}
