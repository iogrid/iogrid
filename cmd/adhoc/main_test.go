package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ctrl-C, a stop from outside and a closed terminal end the run, and not the program: it still
// has to say what it has made.
func TestWhatEndsARun(t *testing.T) {
	t.Cleanup(func() { signal.Reset(syscall.SIGPIPE) })
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		ctx, stop := untilEnded()
		if err := self.Signal(s); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Errorf("%v does not end the run", s)
		}
		stop()
	}
}

// With "| tee log" Ctrl-C ends tee as well. The first line after that must not end the program.
func TestOutputThatGoesNowhere(t *testing.T) {
	if os.Getenv("ADHOC_TEST_CHILD") != "" {
		_, stop := untilEnded()
		defer stop()
		_, err := fmt.Println("made: 1 identifiers")
		_, _ = fmt.Fprintf(os.Stderr, "still here, error %v\n", err != nil)
		os.Exit(0)
	}
	from, to, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := from.Close(); err != nil {
		t.Fatal(err)
	}
	var errs strings.Builder
	child := exec.Command(os.Args[0], "-test.run=^TestOutputThatGoesNowhere$")
	child.Env, child.Stdout, child.Stderr = append(os.Environ(), "ADHOC_TEST_CHILD=1"), to, &errs
	err = child.Run()
	_ = to.Close()
	if err != nil || errs.String() != "still here, error true\n" {
		t.Errorf("%v: %q", err, errs.String())
	}
}
