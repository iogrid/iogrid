package builds_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// The errors of a failed build (errors.go). With the integration tag these run on PostgreSQL too.

func (e *restartEnv) says(t *testing.T, id string, lines ...string) {
	t.Helper()
	if _, err := e.gateway().AppendLog(bg, id, "stdout", lines); err != nil {
		t.Fatal(err)
	}
}

// errorsOf is what the customer reads.
func (e *restartEnv) errorsOf(t *testing.T, id string) []builds.BuildError {
	t.Helper()
	b, err := e.gateway().Get(bg, "ws-1", id)
	if err != nil {
		t.Fatal(err)
	}
	return e.gateway().Views(bg, b)[0].Errors
}

var failed = workloadclient.State{Status: "failed", ExitCode: 65, Failure: "command"}

func TestErrors_WhatIsOne(t *testing.T) {
	long := "error: " + strings.Repeat("x", 600)
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.report(t, b.ID, builds.StatusRunning, 0)
	var want []builds.BuildError
	for _, c := range []struct {
		line string
		want *builds.BuildError
	}{
		{"/w/x/App/View.swift:12:3: error: cannot find 'x' in scope", &builds.BuildError{Text: "error: cannot find 'x' in scope", File: "/w/x/App/View.swift", Line: 12}},
		{"\x1b[1mmain.c:7:1: \x1b[31mfatal error: \x1b[0m'x.h' file not found", &builds.BuildError{Text: "fatal error: 'x.h' file not found", File: "main.c", Line: 7}},
		{"  /w/AppTests/T.swift:20: error: -[AppTests.T testX] : XCTAssertEqual failed", &builds.BuildError{Text: "error: -[AppTests.T testX] : XCTAssertEqual failed", File: "/w/AppTests/T.swift", Line: 20}},
		{`✘ Test "adds" recorded an issue at T.swift:9:5: Expectation failed: 1 == 2`, &builds.BuildError{Text: `✘ Test "adds" recorded an issue at T.swift:9:5: Expectation failed: 1 == 2`, File: "T.swift", Line: 9}},
		{"e: file:///w/app/Main.kt:12:5 Unresolved reference: x", &builds.BuildError{Text: "Unresolved reference: x", File: "/w/app/Main.kt", Line: 12}},
		{"error: no such module 'X'", &builds.BuildError{Text: "error: no such module 'X'"}},
		{"xcodebuild: error: Unable to find a destination", &builds.BuildError{Text: "xcodebuild: error: Unable to find a destination"}},
		{"** BUILD FAILED **", &builds.BuildError{Text: "** BUILD FAILED **"}},
		{"** TEST FAILED **", &builds.BuildError{Text: "** TEST FAILED **"}},
		{long, &builds.BuildError{Text: long[:500] + " (cut)"}},
		{"a.c:1: error: " + strings.Repeat("y", 70<<10), &builds.BuildError{Text: "error: " + strings.Repeat("y", 493) + " (cut)", File: "a.c", Line: 1}},
		{strings.Repeat("z", 5<<10) + ": error: far behind", nil},
		{"/w/View.swift:12:3: warning: unused", nil},
		{"/w/View.swift:12:3: note: declared here", nil},
		{"0 errors, 2 warnings", nil},
		{"print(\"error: \\(x)\")", nil},
		{"** BUILD SUCCEEDED **", nil},
		{"error:", nil},
	} {
		e.says(t, b.ID, c.line)
		if c.want != nil {
			want = append(want, *c.want)
		}
	}
	e.ends(t, b.ID, failed)
	if got := e.errorsOf(t, b.ID); !reflect.DeepEqual(got, want) {
		t.Errorf("errors = %+v\nwant     %+v", got, want)
	}
}

func TestErrors_OnlyOfABuildThatHasFailed(t *testing.T) {
	for status, kept := range map[string]bool{"failed": true, "timed_out": true, "succeeded": false, "cancelled": false} {
		e := newRestartEnv(t)
		b := e.submitted(t, validSubmit())
		e.report(t, b.ID, builds.StatusRunning, 0)
		e.says(t, b.ID, "error: one")
		if got := e.errorsOf(t, b.ID); got != nil {
			t.Errorf("%s: shown while it runs: %v", status, got)
		}
		e.ends(t, b.ID, workloadclient.State{Status: status, ExitCode: 1})
		e.says(t, b.ID, "error: the last line comes late")
		if got := e.errorsOf(t, b.ID); (len(got) == 2) != kept || !kept && got != nil {
			t.Errorf("%s: %v", status, got)
		}
		list, err := e.gateway().List(bg, builds.ListFilter{WorkspaceID: "ws-1"})
		if err != nil || len(list) != 1 || list[0].Errors != nil {
			t.Errorf("%s: a list has them: %+v, %v", status, list, err)
		}
	}
}

func TestErrors_FiftyAndEachOnce(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.report(t, b.ID, builds.StatusRunning, 0)
	for from := range 4 { // the Mac sends lines again when it has heard no answer
		var lines []string
		for n := range 20 {
			lines = append(lines, fmt.Sprintf("a.swift:%d:1: error: x", 10*from+n+1), "Compiling")
		}
		e.says(t, b.ID, lines...)
	}
	e.says(t, b.ID, "error: one more")
	e.ends(t, b.ID, failed)
	got := e.errorsOf(t, b.ID)
	if len(got) != builds.MaxErrors || got[0].Line != 1 || got[49].Line != 50 {
		t.Errorf("%d errors: %v", len(got), got)
	}
}

// A secret is as little in an error as in the log.
func TestErrors_NoSecret(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, secretRequest())
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.says(t, b.ID, "error: wrong password t0ps3cret")
	e.says(t, b.ID, "error: and in two colours t0p\x1b[1ms3cret\x1b[0m")
	e.ends(t, b.ID, failed)
	if got := fmt.Sprint(e.errorsOf(t, b.ID)); !strings.Contains(got, "wrong password") || !strings.Contains(got, "two colours") || strings.Contains(got, "t0ps3cret") {
		t.Errorf("errors = %s", got)
	}
}

// A build that another machine makes again begins without them. They go with the log, and when the
// customer closes the workspace.
func TestErrors_Gone(t *testing.T) {
	e := newRestartEnv(t)
	again := e.submitted(t, validSubmit())
	e.report(t, again.ID, builds.StatusRunning, 0)
	e.says(t, again.ID, "error: of the first machine")
	e.disp.SetState(again.ID, workloadclient.State{Status: "queued", GivenBack: 1})
	if b := e.reconcile(t, again.ID); b.GivenBack != 1 || b.Errors != nil {
		t.Errorf("given to another machine: %+v", b)
	}

	for _, closed := range []bool{false, true} {
		old := e.submitted(t, validSubmit())
		e.report(t, old.ID, builds.StatusRunning, 0)
		e.says(t, old.ID, "error: x")
		if e.ends(t, old.ID, failed); len(e.stored(t, old.ID).Errors) != 1 {
			t.Fatal("this test tests nothing")
		}
		var err error
		if closed {
			err = e.gateway().CloseWorkspace(bg, "ws-1", func(context.Context, string) error { return nil })
		} else {
			e.clock.Advance(100 * 24 * time.Hour)
			err = e.gateway().Purge(bg)
		}
		if err != nil {
			t.Fatal(err)
		}
		if b := e.stored(t, old.ID); b.Errors != nil {
			t.Errorf("closed %v: %+v", closed, b)
		}
	}
}

func TestLogTail(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	tail := func(n int) (texts []string) {
		t.Helper()
		lines, err := e.gateway().LogTail(bg, b.ID, n)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			texts = append(texts, l.Text)
		}
		return texts
	}
	if got := tail(5); len(got) != 0 {
		t.Errorf("no line yet: %v", got)
	}
	e.says(t, b.ID, "one", "two", "three")
	if got := tail(2); !slices.Equal(got, []string{"two", "three"}) {
		t.Errorf("the last two: %v", got)
	}
	if got := tail(300); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Errorf("fewer than asked for: %v", got)
	}
	big := strings.Repeat("x", 60<<10)
	for range 5 {
		e.says(t, b.ID, slices.Repeat([]string{big}, 20)...)
	}
	e.says(t, b.ID, "the end")
	// 4 MB have 68 of these lines, and one begins before them.
	if got := tail(9999); len(got) != 70 || got[0] != big || got[69] != "the end" {
		t.Errorf("%d lines of a large log", len(got))
	}
}
