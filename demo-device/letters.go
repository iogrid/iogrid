package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// letters is the program letters/letters.swift inside the phone: it types what an American keyboard has
// no key for. When it does not run, such a text is pasted, and iOS may put blanks around it.
type letters struct {
	known chan struct{} // closed when it is clear whether it runs

	mu      sync.Mutex
	in      io.WriteCloser // nil when it does not run
	answers chan string
}

var errNoLetters = errors.New("the program for letters does not run")

func newLetters() *letters { return &letters{known: make(chan struct{})} }

// start is called once, when iOS is ready for programs.
func (l *letters) start(ctx context.Context, udid, program string) error {
	defer close(l.known)
	cmd := exec.CommandContext(ctx, "xcrun", "simctl", "spawn", udid, program)
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.in, l.answers = in, make(chan string, 1)
	go func(answers chan<- string) {
		defer close(answers)
		for lines := bufio.NewScanner(out); lines.Scan(); {
			select {
			case answers <- lines.Text():
			case <-ctx.Done():
			}
		}
		_ = cmd.Wait()
	}(l.answers)
	return l.hear(ctx, "ready", time.Minute)
}

// write types a text and returns when the phone has all of it.
func (l *letters) write(ctx context.Context, text string) error {
	select {
	case <-l.known:
	case <-ctx.Done():
		return ctx.Err()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.in == nil {
		return errNoLetters
	}
	_, _ = fmt.Fprintf(l.in, "%x\n", text) // when it has ended, that is heard as its answer
	return l.hear(ctx, "done", 10*time.Second)
}

// hear waits for an answer. After any other one, or none, it is not asked again.
func (l *letters) hear(ctx context.Context, want string, most time.Duration) error {
	var err error
	select {
	case said, runs := <-l.answers:
		switch {
		case !runs:
			err = errNoLetters
		case said != want:
			err = fmt.Errorf("%w: %s", errNoLetters, tail(said, 200))
		}
	case <-time.After(most):
		err = fmt.Errorf("%w: no answer", errNoLetters)
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		_ = l.in.Close()
		l.in = nil
	}
	return err
}
