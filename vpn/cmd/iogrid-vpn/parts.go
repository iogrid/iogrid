//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/iogrid/iogrid/vpn/earn"
	"github.com/iogrid/iogrid/vpn/grow"
)

// parts is "parts ...", which the app of a Mac asks (docs/contracts/earn-computer-v1.md). Some of it runs as root, so nothing
// but the words of this list means anything. A no goes to where faults go and ends the program with 1: of a command as root
// macOS hands on nothing else then.
func parts(ctx context.Context, m *grow.Mac, isRoot bool, args []string, in io.Reader, out, no io.Writer) error {
	answer, err := part(ctx, m, isRoot, args, in)
	if errors.Is(err, errUsage) {
		return err
	}
	if err != nil {
		return errors.Join(errSaid, json.NewEncoder(no).Encode(grow.Refusal(err)))
	}
	return json.NewEncoder(out).Encode(answer)
}

var errUsage = errors.New("usage: parts | parts on <part> [--agreed] | parts off <part> | parts join | parts add | parts sizes | " +
	"parts remove [--keep <word>,<word>] [--forget]")

func part(ctx context.Context, m *grow.Mac, isRoot bool, args []string, in io.Reader) (any, error) {
	words := strings.Join(args, " ")
	isPart := len(args) > 1 && earn.Names[args[1]] != ""
	switch {
	case words == "":
		return m.Parts(ctx), nil
	case isPart && words == "on "+args[1], isPart && words == "on "+args[1]+" --agreed":
		return m.Switch(ctx, args[1], true, len(args) == 3)
	case isPart && words == "off "+args[1]:
		return m.Switch(ctx, args[1], false, false)
	case words == "join":
		token, err := tokenFrom(in)
		if err != nil {
			return nil, err
		}
		return m.Join(ctx, token)
	case words == "add":
		if !isRoot {
			return nil, earn.NotAllowed
		}
		goesOn()
		if err := m.Add(ctx); err != nil {
			return nil, err
		}
		return m.Parts(ctx), nil
	case words == "sizes":
		return m.Sizes(ctx), nil
	case len(args) > 0 && args[0] == "remove":
		keep, forget, err := whatStays(args[1:])
		if err != nil {
			return nil, err
		}
		if !isRoot {
			return nil, earn.NotAllowed
		}
		goesOn()
		if err := m.Remove(ctx, keep, forget); err != nil {
			return nil, err
		}
		return map[string][]string{"kept": keep}, nil
	}
	return nil, errUsage
}

// whatStays reads what follows "remove". A word that it does not know ends it before anything is gone.
func whatStays(args []string) (keep []string, forget bool, err error) {
	keep = []string{}
	if len(args) > 1 && args[0] == "--keep" {
		keep = strings.Split(args[1], ",")
		args = args[2:]
	}
	if len(args) == 1 && args[0] == "--forget" {
		forget, args = true, nil
	}
	if len(args) > 0 || slices.ContainsFunc(keep, func(id string) bool { return !grow.CanStay(id) }) {
		return nil, false, errUsage
	}
	return keep, forget, nil
}

// tokenFrom reads {"token":"..."}. On the command line every program of this Mac could read it.
func tokenFrom(in io.Reader) (string, error) {
	var is struct {
		Token string `json:"token"`
	}
	line, _ := bufio.NewReader(io.LimitReader(in, 4<<10)).ReadString('\n')
	if json.Unmarshal([]byte(line), &is) != nil || is.Token == "" {
		return "", grow.No{Code: earn.Broken, Words: `This command reads one line from its input: {"token":"..."}`}
	}
	return is.Token, nil
}

// goesOn: the app may be closed. What has begun as root goes on to its end.
func goesOn() { signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE, syscall.SIGHUP) }
