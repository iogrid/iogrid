package erasetest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	makesTable = regexp.MustCompile(`(?i)\bCREATE TABLE\b`)
	looksAtAll = regexp.MustCompile(`\berasetest\.(Words|Knows)\(`)
	showsAll   = regexp.MustCompile(`\berasetest\.Shows\(`)
)

// Every service that has tables of its own looks with this package at each of them, so a new table, a
// new column and a new service cannot come without somebody saying what becomes of it when a person
// leaves. The websites have such a test in web/src/test/forget-gone.test.ts.
func TestEveryServiceWithTablesLooksAtThem(t *testing.T) {
	services, err := filepath.Glob("../../services/*")
	if err != nil || len(services) < 10 {
		t.Fatalf("%d services, %v", len(services), err)
	}
	with := 0
	for _, service := range services {
		makes, looks, shows := "", false, false
		if err := filepath.WalkDir(service, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".sql") {
				return err
			}
			text, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			switch test := strings.HasSuffix(path, "_test.go"); {
			case test:
				looks = looks || looksAtAll.Match(text)
				shows = shows || showsAll.Match(text)
			case makesTable.Match(text):
				makes = path
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if makes == "" {
			continue
		}
		with++
		if !looks {
			t.Errorf("%s makes a table, and no test of this service says with erasetest.Words or erasetest.Knows what becomes of it when a person leaves", makes)
		}
		if !shows {
			t.Errorf("%s makes a table, and no test of this service says with erasetest.Shows that a person who asks what is kept about them gets it", makes)
		}
	}
	if with < 7 {
		t.Errorf("only %d services with tables are found", with)
	}
}
