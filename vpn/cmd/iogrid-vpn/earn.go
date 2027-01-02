package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/earn"
)

const earnUsage = `

  iogrid-vpn earn              what this computer does to earn, and what it could do
  sudo iogrid-vpn earn programs on
                               adds what that needs, and switches it on
  iogrid-vpn earn programs off
  sudo iogrid-vpn earn remove  switches everything off and takes away what was added`

// iogridd hears there from the browser of this computer which account it is (docs/adr/0011). Without a screen we say it.
var door = "http://127.0.0.1:7777"

// earning is "iogrid-vpn earn ...". As root it installs, so it takes nothing but words from a list.
func earning(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("earn", flag.ContinueOnError)
	isLines := flags.Bool("lines", false, "for programs (docs/contracts/earn-computer-v1.md)")
	var said []string
	for rest := args; ; rest = flags.Args()[1:] { // a flag may stand behind the words
		if err := flags.Parse(rest); err != nil {
			return err
		}
		if flags.NArg() == 0 {
			break
		}
		said = append(said, flags.Arg(0))
	}
	d := earn.Daemon{Socket: earn.Socket}
	switch what := strings.Join(said, " "); {
	case what == "":
		now, err := d.Modules(ctx)
		return tellParts(ctx, now, err, out)
	case what == "remove":
	case len(said) == 2 && earn.Names[said[0]] != "" && (said[1] == "on" || said[1] == "off"):
	default:
		return errors.New(usage)
	}

	tell := func(s earn.Step) { _ = say(out, sentenceOfStep(s)) }
	if *isLines {
		// Whoever has asked may close its window. What has begun goes on to its end.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE, syscall.SIGHUP)
		tell = func(s earn.Step) { _ = json.NewEncoder(out).Encode(s) }
	}
	err := change(ctx, d, said, tell)
	if *isLines {
		if err != nil {
			tell(earn.Step{Error: earn.Of(err)})
			return err
		}
		tell(earn.Step{Step: earn.Done, Percent: 100})
		return nil
	}
	if err != nil {
		return err
	}
	if said[0] == "remove" {
		return say(out, "Everything that was added here is gone. Your page on iogrid.org still shows this computer until you take it off there.")
	}
	now, err := earn.Settled(ctx, said[0])
	if err == nil && said[1] == "on" && now.Mine && !now.Connected {
		if err = connect(ctx, d, in, out); err == nil {
			now, err = earn.Settled(ctx, said[0])
		}
		if err != nil {
			return err
		}
	}
	return tellParts(ctx, now, err, out)
}

func change(ctx context.Context, d earn.Daemon, said []string, tell func(earn.Step)) error {
	if said[0] == "remove" {
		return earn.Remove(ctx, earn.Caller(), tell)
	}
	part, isOn := said[0], said[1] == "on"
	if isOn {
		if err := earn.Offered(ctx, part); err != nil {
			return err
		}
	}
	if isOn && (os.Geteuid() == 0 || !earn.IsReady(part)) {
		_, err := earn.Add(ctx, part, earn.Caller(), tell)
		return err
	}
	if !isOn {
		_, err := earn.Off(ctx, part)
		return err
	}
	_, err := earn.Settled(ctx, part) // one that is just starting hears nothing
	if err == nil {
		_, err = d.Switch(ctx, part, true)
	}
	return err
}

func sentenceOfStep(s earn.Step) string {
	return fmt.Sprintf("%3d %%  %s", s.Percent, map[string]string{
		earn.Waiting:    "This computer is installing something else. It goes on after that.",
		earn.Listing:    "Looking for the newest version",
		earn.Fetching:   "Fetching",
		earn.Installing: "Installing",
		earn.Starting:   "Starting",
		earn.Removing:   "Taking away",
	}[s.Step])
}

func tellParts(ctx context.Context, now earn.Modules, err error, out io.Writer) error {
	open := sync.OnceValue(func() []string { return earn.Open(ctx) })
	isStarting := errors.Is(err, earn.ErrNotThere) && earn.IsAwaited()
	if err != nil {
		if why := earn.Here(); why != "" {
			return why
		}
	}
	ids := earn.Parts()
	if err == nil {
		ids = nil
		for _, p := range now.Parts {
			ids = append(ids, p.ID)
		}
	}
	for _, id := range ids {
		p := now.Part(id)
		name := earn.Names[id]
		if name == "" {
			continue // of a newer iogridd
		}
		if isStarting {
			p.State, p.Words = earn.StateStarting, "ask again in a moment"
		}
		line := fmt.Sprintf("%-10s %s: %s", id, name, map[string]string{
			earn.StateOff: "off", earn.StateStarting: "starting", earn.StateNeedsAccount: "one step is left. This computer is in no account yet: sudo iogrid-vpn earn " + id + " on",
			"waits": "on, and takes nothing now", "on": "on", "broken": "does not run",
		}[p.State])
		if p.Words != "" {
			line += " (" + p.Words + ")"
		}
		if p.State == earn.StateOff && !slices.Contains(open(), id) {
			line += ". " + earn.Coming.Error()
		}
		if err := say(out, line); err != nil {
			return err
		}
		for _, c := range p.Cards {
			if c.Cannot != "" {
				c.Name += ": " + c.Cannot
			}
			if err := say(out, "           "+c.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// connect is the browser's part for a computer that has none: the person signs in anywhere, and brings a code.
func connect(ctx context.Context, d earn.Daemon, in io.Reader, out io.Writer) error {
	address, err := d.Connect(ctx)
	if err != nil {
		return err
	}
	at, err := url.Parse(address)
	if err != nil {
		return err
	}
	facts, err := url.ParseQuery(at.Fragment)
	if err != nil {
		return err
	}
	if err := say(out, "\nOne step is left: this computer is in no account yet. Open this address in a browser, on any device, and sign in:\n\n  "+
		strings.TrimSuffix(at.Scheme+"://"+at.Host+at.Path, "/")+"?code\n\nIt shows a code."); err != nil {
		return err
	}
	code, err := read(ctx, in, out, "The code: ")
	if err != nil || code == "" {
		return errors.Join(err, errors.New("it is not connected. Nothing runs here until it is"))
	}
	body, err := json.Marshal(map[string]string{"secret": facts.Get("s"), "token": code})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, door+"/connect", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", door) // as its own page does
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("the ioGrid program on this computer did not answer. Try the same command again")
	}
	defer func() { _ = resp.Body.Close() }()
	var answer struct {
		OK    bool   `json:"ok"`
		Words string `json:"words"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer); err != nil || !answer.OK {
		return errors.New(cmp.Or(answer.Words, "the ioGrid program on this computer did not take it. Try the same command again"))
	}
	return say(out, "This computer is in your account now.\n")
}

func read(ctx context.Context, in io.Reader, out io.Writer, question string) (string, error) {
	if _, err := fmt.Fprint(out, question); err != nil {
		return "", err
	}
	said := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		said <- strings.TrimSpace(line)
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case line := <-said:
		return line, nil
	}
}
