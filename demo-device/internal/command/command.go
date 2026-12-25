// Package command starts the programs of others with a limit: a phone that hangs must not hold the demo.
package command

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Run gives what a program said. When it fails, the end of what it said goes into the error, and only there.
func Run(ctx context.Context, most time.Duration, stdin string, name string, args ...string) (string, error) {
	out, wrong, err := All(ctx, most, stdin, name, args...)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args[:min(2, len(args))], " "), err, Tail(wrong+out, 400))
	}
	return out, nil
}

// All is Run for the one who wants to read all of it.
func All(ctx context.Context, most time.Duration, stdin string, name string, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = 2 * time.Second
	var out, wrong bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &wrong
	if err = cmd.Run(); err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return out.String(), wrong.String(), err
}

// Tail is the end of a text, n bytes at most.
func Tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}
