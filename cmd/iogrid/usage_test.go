package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The pages for keys have changed before. Nothing may send a person to a customer ID, which no page shows.
func TestTheHelpLeadsToWhatThereIs(t *testing.T) {
	for _, want := range []string{"IOGRID_API_KEY", "https://iogrid.org/builds", "needs no key: https://iogrid.org/vpn\n"} {
		if !strings.Contains(usage, want) {
			t.Errorf("the help does not say %q", want)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "_test.go") && strings.Contains(string(text), "iogrid.org/customer/") {
			t.Errorf("%s leads to a page of the old website", name)
		}
	}
}
