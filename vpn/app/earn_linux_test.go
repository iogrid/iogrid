package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/earn"
)

// What pkexec says is what the person reads, so each of its ends is played here.
func TestTheQuestionForTheAdministrator(t *testing.T) {
	was := asks
	t.Cleanup(func() { asks = was })
	t.Setenv("SHELL", "/opt/strange/shell") // pkexec refuses whoever has one that the system does not know
	for name, one := range map[string]struct {
		does  string
		want  error
		steps []string
	}{
		"it works":        {`echo '{"step":"list"}'; echo '{"step":"fetch","percent":40}'; echo '{"step":"done","percent":100}'`, nil, []string{"list", "fetch"}},
		"no network":      {`echo '{"step":"list"}'; echo '{"error":"offline"}'; exit 1`, earn.Offline, []string{"list"}},
		"closed":          {`echo 'Error executing command as another user: Request dismissed' >&2; exit 126`, errDismissed, nil},
		"nobody asks":     {`echo 'Error executing command as another user: No authentication agent found.' >&2; exit 127`, earn.NoDialog, nil},
		"not allowed":     {`echo 'Error executing command as another user: Not authorized' >&2; exit 127`, earn.NotAllowed, nil},
		"killed":          {`echo '{"step":"install","percent":75}'; kill -9 $$`, earn.Broken, []string{"install"}},
		"ends without it": {`echo '{"step":"install","percent":75}'`, earn.Broken, []string{"install"}},
	} {
		folder := t.TempDir()
		file := filepath.Join(folder, "pkexec")
		if err := os.WriteFile(file, []byte("#!/bin/sh\necho \"$*|$SHELL\" >"+folder+"/said\n"+one.does+"\n"), 0o700); err != nil { //nolint:gosec // it has to run
			t.Fatal(err)
		}
		asks = []string{file, "earn"}
		var steps []string
		err := asAdministrator([]string{"programs", "on"}, func(s earn.Step) { steps = append(steps, s.Step) })
		if !errors.Is(err, one.want) || !slices.Equal(steps, one.steps) {
			t.Errorf("%s: %v %q", name, err, steps)
		}
		if said, err := os.ReadFile(filepath.Join(folder, "said")); err != nil || strings.TrimSpace(string(said)) != "earn programs on --lines|" {
			t.Errorf("%s: %q %v", name, said, err)
		}
	}
	asks = []string{"/nowhere/pkexec"}
	if err := asAdministrator([]string{"remove"}, func(earn.Step) {}); !errors.Is(err, earn.NoDialog) {
		t.Error(err)
	}
}
