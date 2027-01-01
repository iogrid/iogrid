package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
)

// version is set when it is built: -ldflags "-X main.version=...".
var version = "dev"

const computerUsage = `
  iogrid-vpn on [place] [--yes]
                               everything of this computer goes out at another one of ioGrid. When somebody is
                               here over ssh it asks first, because that connection ends; with --yes it does not
  iogrid-vpn off
  iogrid-vpn status [--json]
  iogrid-vpn places [--json]
  iogrid-vpn version

` + installing + ` uninstall [--forget]
                               takes it away again. A paid month belongs to the number of this computer, which
                               stays for the next time; --forget takes that away too`

// orders are for the installer of a system, and no usage names them.
var orders = map[string]func(args []string) error{}

// whole are the commands for the VPN of the whole computer. They ask its service; only "serve" is the service itself.
func whole(ctx context.Context, args []string, out io.Writer) (isOne bool, err error) {
	if do, ok := orders[args[0]]; ok {
		return true, do(args[1:])
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	c := computer.Client{Socket: computer.Socket}
	isJSON, forget, isOff, isYes := false, false, false, false
	switch args[0] {
	case "status", "places":
		flags.BoolVar(&isJSON, "json", false, "for programs (docs/contracts/vpn-computer-v1.md)")
	case "uninstall":
		flags.BoolVar(&forget, "forget", false, "also the number of this computer, and with it a paid month")
	case "put-back": // for what starts the service, after it has ended
		flags.BoolVar(&isOff, "off", false, "and the next service does not go on")
	case "on":
		flags.BoolVar(&isYes, "yes", false, "do not ask, also over ssh")
	case "off", "version", "install":
	case "serve":
		// For a trial. The service that is installed uses none of them.
		server := flags.String("server", "https://api.iogrid.org", "the address of the service")
		folder := flags.String("folder", computer.Folder, "where it keeps the number of this computer")
		if err := flags.Parse(args[1:]); err != nil {
			return true, err
		}
		return true, computer.AsService(ctx, func(ctx context.Context, to *os.File) error { return serve(ctx, *server, *folder, to) })
	default:
		return false, nil
	}
	place, err := parse(flags, args[1:], args[0] == "on")
	if err != nil {
		return true, err
	}
	switch args[0] {
	case "on":
		if !isYes {
			if err := agree(ctx, c, signs{"/proc", loginctl}, os.Stdin, os.Stderr); err != nil {
				return true, err
			}
		}
		return true, on(ctx, c, place, out)
	case "off":
		s, err := c.Off(ctx)
		for ; err == nil && s.State != computer.Off; s, err = c.Status(ctx) {
			if err := wait(ctx); err != nil {
				return true, err
			}
		}
		if err != nil {
			return true, err
		}
		return true, say(out, "Off. This computer is on its own connection.")
	case "status":
		s, err := c.Status(ctx)
		if err != nil {
			return true, err
		}
		if isJSON {
			return true, json.NewEncoder(out).Encode(s)
		}
		return true, say(out, sentenceOf(s))
	case "places":
		all, err := c.Places(ctx)
		if err != nil {
			return true, err
		}
		if isJSON {
			return true, json.NewEncoder(out).Encode(all)
		}
		for _, p := range all.Places {
			if err := say(out, fmt.Sprintf("%-20s %s", p.ID, computer.Name(p.ID))); err != nil {
				return true, err
			}
		}
		return true, nil
	case "version":
		return true, say(out, version)
	case "install":
		return true, computer.Install()
	case "put-back":
		return true, computer.PutBack(isOff)
	default:
		return true, computer.Uninstall(forget)
	}
}

func serve(ctx context.Context, server, folder string, to *os.File) error {
	l, err := computer.NewLog(to)
	if err != nil {
		return err
	}
	e, err := computer.New(server, folder, version, l)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() {
		ended <- e.Serve(ctx, computer.Socket)
		stop() // without the socket nobody could switch it off
	}()
	e.Run(ctx)
	stop()
	err = <-ended
	e.Close()
	return err
}

// parse reads the flags, and the one place where there may be one: before them or after them. It can be empty, as a script
// hands it on that has none.
func parse(flags *flag.FlagSet, args []string, hasPlace bool) (place string, err error) {
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if hasPlace && flags.NArg() > 0 {
		place = flags.Arg(0)
		if err := flags.Parse(flags.Args()[1:]); err != nil {
			return "", err
		}
	}
	if flags.NArg() > 0 {
		return "", errors.New(usage)
	}
	return place, nil
}

// on waits until it is on, or has not worked.
func on(ctx context.Context, c computer.Client, place string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	s, err := c.On(ctx, place)
	why := computer.NoAnswer
	for ; err == nil; s, err = c.Status(ctx) {
		if s.Reason != "" {
			why = s.Reason
		}
		switch {
		case s.State == computer.On && (place == "" || s.Place == place) && s.Reason == "":
			return say(out, sentenceOf(s))
		case s.State == computer.On:
			return fmt.Errorf("%w It stays on in %s.", why, computer.Name(s.Place))
		case s.State == computer.Failed, s.State == computer.Off:
			return why
		}
		if wait(ctx) != nil {
			return why
		}
	}
	return err
}

func wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(200 * time.Millisecond):
		return nil
	}
}

func say(out io.Writer, line string) error {
	_, err := fmt.Fprintln(out, line)
	return err
}

func sentenceOf(s computer.Status) string {
	line := "Off. This computer is on its own connection."
	switch s.State {
	case computer.On:
		line = "On. This computer goes out in " + computer.Name(s.Place) + "."
	case computer.Connecting:
		line = "Connecting."
		if s.Since != "" {
			line = "Looking for another computer. Until then nothing leaves this one past the VPN."
		}
	}
	if s.Reason != "" {
		line += "\n" + s.Reason.Error()
	}
	return line
}
