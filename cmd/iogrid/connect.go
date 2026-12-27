package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// iogrid connect gives a program that runs on somebody's computer, or ioGrid's models, an address on this one.
// The bytes go from here to there on the shortest way there is (docs/contracts/direct-v1.md).

const connectUsage = `iogrid connect — your program, or our AI models, at an address on this computer

Usage:
  iogrid connect PROGRAM [--port 7070] [--tcp]   your program ("iogrid ls" shows its name and id)
  iogrid connect ai [--port 7071]                the models, in the form of OpenAI's API

It prints the address, alone on standard output, and stays until Ctrl-C. Requests to it need no
key: this tool has yours, and only programs on this computer reach the address. Web pages of
others do not.

The bytes go directly to the computer where the program runs, encrypted from end to end, and
only until that way is open over ioGrid. With several copies the nearest one is asked, and
another one when it is gone.

Options:
  --port N    the port here (default: 7070, for ai 7071, and a free one if that is taken)
  --tcp       the program does not speak HTTP: every connection goes to its port as it is

Environment:
  IOGRID_API_KEY        the same API key as for "iogrid build"
  IOGRID_BUILD_URL      another address of the service
`

type connectOptions struct {
	what string
	port int
	tcp  bool
}

func parseConnect(args []string) (*connectOptions, error) {
	o := &connectOptions{}
	flags := flag.NewFlagSet("connect", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.IntVar(&o.port, "port", 0, "")
	flags.BoolVar(&o.tcp, "tcp", false, "")
	for rest := args; ; { // options may stand behind the name
		if err := flags.Parse(rest); errors.Is(err, flag.ErrHelp) {
			return nil, err
		} else if err != nil {
			return nil, usageError{err}
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		if o.what != "" {
			return nil, usagef("one program at a time, and %.80q is a second one", rest[0])
		}
		o.what, rest = rest[0], rest[1:]
	}
	switch {
	case o.what == "":
		return nil, usagef("which program? \"iogrid ls\" shows yours, and \"ai\" is our models")
	case o.port < 0 || o.port > 65535:
		return nil, usagef("--port is a number up to 65535")
	case o.what == "ai" && o.tcp:
		return nil, usagef("--tcp is for a program of yours")
	}
	return o, nil
}

// cmdConnect returns the exit code.
func cmdConnect(args []string) int {
	hide()
	say := speaker(os.Stderr, false)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // the second signal ends the tool at once
	err := runConnect(ctx, args, say, os.Stdout)
	var usage usageError
	switch {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
		fmt.Print(connectUsage)
	case errors.As(err, &usage):
		say("%v\n  \"iogrid connect --help\" shows the options.", err)
		return exitUsage
	case ctx.Err() != nil: // that is how it ends
	default:
		say("%v", err)
		return exitService
	}
	return 0
}

func runConnect(ctx context.Context, args []string, say func(string, ...any), out io.Writer) error {
	o, err := parseConnect(args)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(os.Getenv("IOGRID_API_KEY"))
	if key == "" {
		return usagef("no API key: set IOGRID_API_KEY. How to get one:\n  %s", keyHelp)
	}
	c := newBuildClient(cmp.Or(os.Getenv("IOGRID_BUILD_URL"), defaultBuildURL), key, say)
	c.giveUp = 2 * time.Minute
	base, err := url.Parse(c.base + "/")
	if err != nil {
		return usagef("IOGRID_BUILD_URL is no address")
	}
	con := &connector{base: base, key: key, say: say}
	defer con.all.Wait()
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	if o.what == "ai" {
		listener, err := listenHere(ctx, o.port, 7071)
		if err != nil {
			return err
		}
		say("the models answer at the address below, as OpenAI's do. For its libraries:\n  OPENAI_BASE_URL=http://%s/v1  OPENAI_API_KEY=none", listener.Addr())
		_, _ = fmt.Fprintf(out, "http://%s/v1\n", listener.Addr())
		return serveHere(ctx, listener, &direct.LocalAI{
			Door: base.JoinPath("v1/ai"), Key: key,
			Connect: func(model string) (*direct.End, error) { return con.connect(ctx, base.JoinPath("v1/ai/direct"), model) },
		})
	}

	id, err := connectID(ctx, c, o.what)
	if err != nil {
		return err
	}
	program := base.JoinPath("v1/programs", id)
	end, err := con.connect(ctx, program.JoinPath("direct"), "")
	if err != nil {
		return err
	}
	listener, err := listenHere(ctx, o.port, 7070)
	if err != nil {
		return err
	}
	if o.tcp {
		_, _ = fmt.Fprintln(out, listener.Addr())
		return end.Forward(ctx, listener)
	}
	_, _ = fmt.Fprintf(out, "http://%s\n", listener.Addr())
	return serveHere(ctx, listener, &direct.Local{End: end, Door: program.JoinPath("http"), Key: key})
}

// connector makes the connections and says how they are.
type connector struct {
	base *url.URL
	key  string
	say  func(string, ...any)
	all  sync.WaitGroup
}

func (c *connector) connect(ctx context.Context, at *url.URL, model string) (*direct.End, error) {
	news := make(chan struct{}, 1)
	end, err := direct.New(direct.Config{
		URL: at.String(), Header: http.Header{"Authorization": {"Bearer " + c.key}}, Model: model, Version: version,
		Changed: func() {
			select {
			case news <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		return nil, err
	}
	about := ""
	if model != "" {
		about = model + ": "
	}
	c.all.Go(func() {
		if err := end.Run(ctx); errors.Is(err, direct.ErrRefused) {
			c.say("%sno direct way is offered here. Everything goes over ioGrid.", about)
		}
	})
	c.all.Go(func() {
		for last := ""; ; {
			select {
			case <-ctx.Done():
				return
			case <-news:
			}
			if now := described(end.Nearest()); now != last {
				last = now
				c.say("%s%s", about, now)
			}
		}
	})
	return end, nil
}

// described says in one line how the homes are reached.
func described(homes []*direct.Session) string {
	var directly, over int
	var nearest time.Duration
	for _, home := range homes {
		now := home.Now()
		switch {
		case now == nil:
		case now.Way == direct.ByDirect:
			if directly++; nearest == 0 || now.Time < nearest {
				nearest = now.Time
			}
		default:
			over++
		}
	}
	switch {
	case directly+over == 0:
		return "no computer is connected now. Requests go over ioGrid."
	case over == 0 && directly == 1:
		return fmt.Sprintf("connected directly, %s there and back", nearest.Round(time.Millisecond/10))
	case directly == 0 && over == 1:
		return "connected over ioGrid; looking for a direct way"
	case over == 0:
		return fmt.Sprintf("%d computers are connected directly, the nearest with %s there and back", directly, nearest.Round(time.Millisecond/10))
	}
	return fmt.Sprintf("%d computers are connected directly, %d over ioGrid", directly, over)
}

// connectID is the id of the program with this name or id.
func connectID(ctx context.Context, c *buildClient, which string) (string, error) {
	var all struct {
		Programs []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"programs"`
	}
	if err := c.call(ctx, "asking for the programs", http.MethodGet, "/v1/programs", nil, &all); err != nil {
		return "", err
	}
	var found []string
	for _, p := range all.Programs {
		over := p.State == "ended" || p.State == "stopped" || p.State == "failed" || p.State == "gone"
		if !over && (p.ID == which || p.Name == which || len(which) >= 4 && strings.HasPrefix(p.ID, which)) {
			found = append(found, p.ID)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no program %.80q is running. \"iogrid ls\" shows what you have", which)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%.80q names %d programs. Take the id of one, \"iogrid ls\" shows them", which, len(found))
}

// listenHere opens a port that only this computer reaches.
func listenHere(ctx context.Context, port, usual int) (net.Listener, error) {
	var config net.ListenConfig
	at := func(port int) (net.Listener, error) {
		return config.Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	}
	if port != 0 {
		listener, err := at(port)
		if err != nil {
			return nil, fmt.Errorf("port %d of this computer is taken: %w", port, err)
		}
		return listener, nil
	}
	if listener, err := at(usual); err == nil {
		return listener, nil
	}
	return at(0)
}

func serveHere(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 30 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	if err := server.Serve(listener); ctx.Err() == nil {
		return err
	}
	return ctx.Err()
}
