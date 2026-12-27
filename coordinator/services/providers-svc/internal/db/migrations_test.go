package db

import (
	"fmt"
	"strings"
	"testing"
)

// A number that comes after a higher one was applied stops the start of the service: "missing migrations".
func TestMigrations_NoNumberIsMissing(t *testing.T) {
	files, err := Migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range files {
		if want := fmt.Sprintf("%04d_", i+1); !strings.HasPrefix(f.Name(), want) {
			t.Fatalf("%s stands where %s is expected: merge the branch that has it first, or take that number", f.Name(), want)
		}
	}
}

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
