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
  iogrid connect PROGRAM [--port 7070] [--tcp] [--private]   your program ("iogrid ls" shows its name and id)
  iogrid connect ai [--port 7071] [--private]                the models, in the form of OpenAI's API

It prints the address, alone on standard output, and stays until Ctrl-C. Requests to it need no
key: this tool has yours, and only programs on this computer reach the address. Web pages of
others do not.

The bytes go directly to the computer where the program runs, encrypted from end to end. With
several copies the nearest one is asked, and another one when it is gone.

Two things to know, and --private is without both:
  - The computers where the program or the model runs learn the internet address of this one,
    as on every direct connection. They belong to other people.
  - Until the first connection stands, and whenever there is none, requests go through ioGrid's
    door. They are encrypted on the way to it and on the way from it, but not for our server.
And one that --private does not change: what a program or a model works on is in the memory of
the computer where it runs.

Options:
  --port N    the port here (default: 7070, for ai 7071, and a free one if that is taken)
  --tcp       the program does not speak HTTP: every connection goes to its port as it is
  --private   everything goes over ioGrid and is encrypted from here to the computer that answers.
              That one does not learn your address, and our server passes on what is encrypted for the
              other end. It is slower, a request waits up to 15 s for such a connection and fails
              without one, and transcriptions are not possible

Environment:
  IOGRID_API_KEY        the same API key as for "iogrid build"
  IOGRID_BUILD_URL      another address of the service
`

type connectOptions struct {
	what string
	port int
	tcp  bool
	// private: no home learns our address, and nothing goes through the door.
	private bool
}

func parseConnect(args []string) (*connectOptions, error) {
	o := &connectOptions{}
	flags := flag.NewFlagSet("connect", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.IntVar(&o.port, "port", 0, "")
	flags.BoolVar(&o.tcp, "tcp", false, "")
	flags.BoolVar(&o.private, "private", false, "")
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
	con := &connector{key: key, say: say, private: o.private}
	if !o.private {
		say("the computers that answer can learn the internet address of this one, and our server can read what goes through its door. --private is without both.")
	}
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
			Door: con.door(base.JoinPath("v1/ai")), Key: key,
			Connect: func(model string) (*direct.End, error) { return con.connect(ctx, base.JoinPath("v1/ai/direct"), model) },
		})
	}

	id, err := c.findProgram(ctx, o.what, true)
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
	return serveHere(ctx, listener, &direct.Local{End: end, Door: con.door(program.JoinPath("http")), Key: key})
}

// connector makes the connections and says how they are.
type connector struct {
	key     string
	say     func(string, ...any)
	private bool
	all     sync.WaitGroup
}

// door is where requests go while there is no connection: nowhere, when that has to be private.
func (c *connector) door(at *url.URL) *url.URL {
	if c.private {
		return nil
	}
	return at
}

func (c *connector) connect(ctx context.Context, at *url.URL, model string) (*direct.End, error) {
	news := make(chan struct{}, 1)
	end, err := direct.New(direct.Config{
		URL: at.String(), Header: http.Header{"Authorization": {"Bearer " + c.key}}, Model: model, Version: version,
		Hidden: c.private,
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
			if c.private {
				c.say("%sno private connection is offered here, so requests fail. Without --private they go through ioGrid's door.", about)
				return
			}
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
			if now := described(end.Nearest(), c.private); now != last {
				last = now
				c.say("%s%s", about, now)
			}
		}
	})
	return end, nil
}

// described says in one line how the homes are reached.
func described(homes []*direct.Session, private bool) string {
	var directly, over int
	var nearest time.Duration
	why := "looking for a direct way"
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
			switch now.Type {
			case direct.Slower:
				why = "the direct way is slower now"
			case direct.Loses:
				why = "the direct way loses too much now"
			case direct.Hidden:
				why = "its owner allows no direct way. It is encrypted from here to that computer"
			}
		}
	}
	switch {
	case private && over == 0:
		return "no computer is connected now. Requests wait for one."
	case private:
		return "connected over ioGrid, and encrypted from here to the computer"
	case directly+over == 0:
		return "no computer is connected now. Requests go over ioGrid."
	case over == 0 && directly == 1:
		return fmt.Sprintf("connected directly, %s there and back", nearest.Round(time.Millisecond/10))
	case directly == 0 && over == 1:
		return "connected over ioGrid; " + why
	case over == 0:
		return fmt.Sprintf("%d computers are connected directly, the nearest with %s there and back", directly, nearest.Round(time.Millisecond/10))
	}
	return fmt.Sprintf("%d computers are connected directly, %d over ioGrid", directly, over)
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
