package builds

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// BuildError is a line of the log of a failed build that names an error.
type BuildError struct {
	// Text is the line without the place.
	Text string `json:"text"`
	// File and Line are that place, as the tool has written it. A line without one has neither.
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
}

const (
	// MaxErrors is how many a build keeps. The first ones are the cause of the others.
	MaxErrors     = 50
	maxErrorText  = 500
	maxErrorPlace = 500
	// maxErrorLine is how much of a line is read: with all of a long one the patterns below would keep a processor busy.
	maxErrorLine = 4 << 10
)

var (
	colours = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	// "App/View.swift:12:3: error: ..." of a compiler, "Tests.swift:20: error: ..." of XCTest.
	errorAt = regexp.MustCompile(`^([^:]*[./][^:]*):(\d+)(?::\d+)?: ((?:fatal )?error: .+)$`)
	// "e: file:///w/Main.kt:12:5 ..." of Kotlin.
	kotlinAt = regexp.MustCompile(`^e: (?:file://)?(/[^:]+):(\d+):\d+:? (.+)$`)
	// `✘ Test "x" recorded an issue at Tests.swift:12:5: ...` of Swift Testing.
	issueAt = regexp.MustCompile(` recorded an issue(?: with .+?)? at ([^:]+):(\d+):\d+: `)
	// "error: ...", "xcodebuild: error: ...", and "** BUILD FAILED **", also with TEST or ARCHIVE.
	errorLine = regexp.MustCompile(`^(?:(?:[\w./+-]+: )?(?:fatal )?error: .+|\*\* [A-Z ]+ FAILED \*\*)$`)
)

// errorIn reads one line of a log. hide has the secrets of the build: a colour in the middle of one kept it from being
// found in the line, and here the colours go.
func errorIn(line string, hide masker) (e BuildError, ok bool) {
	line = line[:min(len(line), maxErrorLine)]
	if !strings.Contains(line, "error: ") && !strings.Contains(line, " FAILED **") &&
		!strings.HasPrefix(line, "e: ") && !strings.Contains(line, " recorded an issue") {
		return e, false // nearly every line
	}
	line = strings.TrimSpace(hide.mask(colours.ReplaceAllString(line, "")))
	at := errorAt.FindStringSubmatch(line)
	if at == nil {
		at = kotlinAt.FindStringSubmatch(line)
	}
	if at == nil {
		if at = issueAt.FindStringSubmatch(line); at != nil {
			at = append(at, line)
		}
	}
	switch {
	case at != nil && len(at[1]) <= maxErrorPlace:
		number, _ := strconv.Atoi(at[2])
		return BuildError{Text: shortened(at[3], maxErrorText), File: at[1], Line: number}, true
	case at != nil || errorLine.MatchString(line):
		return BuildError{Text: shortened(line, maxErrorText)}, true
	}
	return e, false
}

// errorsIn returns the errors that lines name.
func errorsIn(lines []LogLine, hide masker) (found []BuildError) {
	for _, l := range lines {
		if e, ok := errorIn(l.Text, hide); ok {
			found = append(found, e)
		}
	}
	return found
}

// addErrors keeps what b does not have yet, so lines that come twice change nothing.
func (b *Build) addErrors(found []BuildError) (added bool) {
	for _, e := range found {
		if b.takesErrors() && !slices.Contains(b.Errors, e) {
			b.Errors, added = append(b.Errors, e), true
		}
	}
	return added
}

// takesErrors: the last lines of a build come after its end. The machine of a demo is no build that
// somebody has to repair.
func (b *Build) takesErrors() bool {
	return len(b.Errors) < MaxErrors && b.DemoID == "" && !b.OwnerGone &&
		(!b.Status.Terminal() || b.Status == StatusFailed || b.Status == StatusTimedOut)
}
