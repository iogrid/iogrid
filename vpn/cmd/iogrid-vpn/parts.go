//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/iogrid/iogrid/vpn/earn"
	"github.com/iogrid/iogrid/vpn/grow"
)

// parts is "parts ...", which the app of a Mac asks (docs/contracts/earn-computer-v1.md). Some of it runs as root, so nothing
// but the words of this list means anything. A no goes to where faults go and ends the program with 1: of a command as root
// macOS hands on nothing else then.
func parts(ctx context.Context, m *grow.Mac, isRoot bool, args []string, out, no io.Writer) error {
	answer, err := part(ctx, m, isRoot, args)
	if errors.Is(err, errUsage) {
		return err
	}
	if err != nil {
		return errors.Join(errSaid, json.NewEncoder(no).Encode(grow.Refusal(err)))
	}
	return json.NewEncoder(out).Encode(answer)
}

var errUsage = errors.New("usage: parts | parts on <part> [--agreed] | parts off <part> | parts add")

func part(ctx context.Context, m *grow.Mac, isRoot bool, args []string) (any, error) {
	words := strings.Join(args, " ")
	isPart := len(args) > 1 && earn.Names[args[1]] != ""
	switch {
	case words == "":
		return m.Parts(ctx), nil
	case isPart && words == "on "+args[1], isPart && words == "on "+args[1]+" --agreed":
		return m.Switch(ctx, args[1], true, len(args) == 3)
	case isPart && words == "off "+args[1]:
		return m.Switch(ctx, args[1], false, false)
	case words == "add":
		if !isRoot {
			return nil, earn.NotAllowed
		}
		goesOn()
		if err := m.Add(ctx); err != nil {
			return nil, err
		}
		return m.Parts(ctx), nil
	}
	return nil, errUsage
}

// goesOn: the app may be closed. What has begun as root goes on to its end.
func goesOn() { signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE, syscall.SIGHUP) }
