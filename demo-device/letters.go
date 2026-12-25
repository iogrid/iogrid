package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// letters is the program letters/letters.swift inside the phone, the visitor's keyboard. It does one thing after the
// other, so that nothing that is typed can overtake anything else.
//
// What was given to it once goes in by no other way: when it does not answer, nobody knows how much of it the app has, and
// a text that is there twice is worse than one that somebody types again.
type letters struct {
	known chan struct{} // closed when it is clear whether it runs

	mu            sync.Mutex
	udid, program string
	again         int            // so often it may still be started again
	in            io.WriteCloser // nil when it does not run
	pid           int
	answers       chan string
}

var (
	// errNoLetters: the line was not given to anybody.
	errNoLetters = errors.New("the program for letters does not run")
	// errHalf: it was, and it is not known how much of it is in the app.
	errHalf = errors.New("the program for letters was started again")
)

// patience is for one line. A letter needs 4 ms, more on a busy machine; and nothing that comes later may overtake it, so
// there is nothing better to do than to wait.
var patience = 30 * time.Second // another one in tests

func newLetters() *letters { return &letters{known: make(chan struct{})} }

// start is called once, when iOS is ready for programs. When it does not run now it never will.
func (l *letters) start(ctx context.Context, udid, program string) error {
	defer close(l.known)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.udid, l.program = udid, program
	if err := l.open(ctx); err != nil {
		return err
	}
	l.again = 5
	return nil
}

func (l *letters) open(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "xcrun", "simctl", "spawn", l.udid, l.program)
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
	l.in, l.pid, l.answers = in, 0, make(chan string, 1)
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
	said, err := l.hear(ctx, time.Minute)
	if err != nil {
		return err
	}
	// A program of the phone is one of this machine, with the same number.
	number, ok := strings.CutPrefix(said, "ready ")
	if l.pid, err = strconv.Atoi(number); !ok || err != nil || l.pid <= 1 {
		l.stop()
		return fmt.Errorf("%w: %s", errNoLetters, tail(said, 200))
	}
	return nil
}

// do gives it one line and returns when the phone has all of it.
func (l *letters) do(ctx context.Context, line string) error {
	select {
	case <-l.known:
	case <-ctx.Done():
		return ctx.Err()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.in == nil {
		if l.again == 0 {
			return errNoLetters
		}
		l.again--
		if err := l.open(ctx); err != nil {
			return fmt.Errorf("%w: %w", errNoLetters, err)
		}
	}
	_, _ = fmt.Fprintln(l.in, line) // when it has ended, that is heard as its answer
	said, err := l.hear(ctx, patience)
	if err == nil && said != "done" {
		l.stop()
		err = errors.New(tail(said, 200))
	}
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("%w: %w", errHalf, err)
	}
	return err
}

// hear waits for an answer. A program that gives none is ended: it must not type on beside the next one.
func (l *letters) hear(ctx context.Context, most time.Duration) (said string, err error) {
	select {
	case line, runs := <-l.answers:
		if runs {
			return line, nil
		}
		l.pid = 0 // perhaps another program has this number by now
		err = errors.New("it has ended")
	case <-time.After(most):
		err = errors.New("it did not answer")
	case <-ctx.Done():
		err = ctx.Err()
	}
	l.stop()
	return "", err
}

func (l *letters) stop() {
	_ = l.in.Close()
	if l.pid > 1 {
		_ = syscall.Kill(l.pid, syscall.SIGKILL)
	}
	l.in, l.pid = nil, 0
}
