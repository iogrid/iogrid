package computer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTheLog(t *testing.T) {
	// launchd has made it, and everybody may read it.
	file := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	l, err := NewLog(f)
	if err != nil {
		t.Fatal(err)
	}
	if is, err := os.Stat(file); err != nil || is.Mode().Perm() != 0o600 && runtime.GOOS != "windows" { // there its folder has the rights
		t.Error("others can read it", err)
	}
	read := func() string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, said := range []string{"offline", "offline", "offline", "on", "offline", "offline"} {
		l.Print(said)
	}
	if got := read(); strings.Count(got, "offline\n") != 2 || strings.Count(got, "\n") != 3 {
		t.Errorf("%q", got)
	}
	longest := 0
	for n := range 10_000 {
		l.Print(n, strings.Repeat("x", 100))
		if is, err := f.Stat(); err == nil {
			longest = max(longest, int(is.Size()))
		}
	}
	if got := read(); longest > mostLog || longest < mostLog/2 || got[0] != '2' || !strings.Contains(got, "\n") || !strings.Contains(got, " 9999xxx") {
		t.Errorf("%d bytes, %.60q", longest, got)
	}
}

func TestWhatTheLogSaysOfAFault(t *testing.T) {
	network := errors.New(`Post "https://example.org/": read udp 192.0.2.1:51234->203.0.113.9:443`)
	if got := fault(errors.Join(ServiceDown, network)); got != "service_down" {
		t.Error(got)
	}
	if got := fault(fmt.Errorf("the routes: %w", errors.Join(NoWayBeside, errors.New("route add: exit status 1")))); !strings.Contains(got, "no_way_beside") || !strings.Contains(got, "route add") {
		t.Error(got)
	}
}
