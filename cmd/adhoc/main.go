// adhoc prepares what an iPhone app needs to be signed ad hoc with a distribution certificate
// that exists already: at Apple the identifiers and the profiles ("adhoc profiles"), and from
// a build the package that the signing job takes ("adhoc package"). It signs nothing, and it
// cannot make, change or revoke a certificate: see allowed in gate.go.
//
// For people: docs/how-to/sign-ad-hoc.md
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const usage = `adhoc: prepare an iPhone app for an ad hoc signature

  adhoc iphones --out DIR
      Writes the names of the iPhones that are registered at Apple to DIR/apple-says.txt, and
      prints none of them. A plan needs the names. It makes nothing.

  adhoc profiles --plan FILE [--out DIR] [--make]
      Looks at Apple whether the identifiers and the ad hoc profiles of the plan are
      there, and says what is missing. It makes nothing without --make.
      --make      makes what is missing, and writes one profile per identifier to --out
      --out DIR   a new or empty folder for the profiles, readable for you alone. If Apple
                  refuses something, its own words are in DIR/apple-says.txt, and so is what
                  a run that stopped halfway has made
      The plan, the profiles and apple-says.txt name devices. None of them is taken from, or
      written to, a folder inside of a Git work tree. Do not publish them.
      The key is APP_STORE_CONNECT_ISSUER_ID, APP_STORE_CONNECT_KEY_ID and
      APP_STORE_CONNECT_PRIVATE_KEY in the environment, or each as a file that
      <name>_FILE names.

  adhoc package --results DIR --commit SHA --out DIR
      Makes App.tar.gz from the one unsigned .xcarchive (or .xcarchive.zip) in the results
      of a build, with its SHA-256, the commit, and the entitlements of the app and of each
      extension. Those lie beside the archive: App.entitlements for the app and
      <NAME>.entitlements for <NAME>.appex. Each has to hold the application-identifier.

Exit code: 0, 1 when something is not as it has to be, 2 for a wrong call or plan, 3 when
nobody can say who has made something at Apple: look at it there before you go on.
`

const (
	exitStopped = 1
	exitUsage   = 2
	exitUnsure  = 3
)

// program is what the commands need from outside; a test gives its own.
type program struct {
	apple    carrier
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
	getenv   func(string) string
	out, err io.Writer
}

func (p *program) say(format string, args ...any) { _, _ = fmt.Fprintf(p.out, format+"\n", args...) }

// fail tells why it ends and returns the exit code.
func (p *program) fail(code int, err error) int {
	_, _ = fmt.Fprintf(p.err, "adhoc: %v\n", err)
	return code
}

func main() {
	ctx, stop := untilEnded()
	p := &program{
		apple: direct(), now: time.Now, getenv: os.Getenv, out: os.Stdout, err: os.Stderr,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}
	code := p.run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

// untilEnded ends its context when somebody ends the program: with Ctrl-C, from outside, or by
// closing the terminal. It then still tells what it has made. That its output goes nowhere any
// more, as behind a tee that has ended first, must not end it before.
func untilEnded() (context.Context, context.CancelFunc) {
	signal.Ignore(syscall.SIGPIPE)
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

func (p *program) run(ctx context.Context, args []string) int {
	command := ""
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	var err error
	switch command {
	case "iphones":
		err = p.iphones(ctx, args)
	case "profiles":
		err = p.profiles(ctx, args)
	case "package":
		err = p.pack(args)
	case "help", "-h", "--help":
		err = flag.ErrHelp
	default:
		err = wrongCall{errors.New("the first word is iphones, profiles or package; adhoc help shows more")}
	}
	var wrong wrongCall
	var open unsure
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		p.say("%s", usage)
		return 0
	case errors.As(err, &wrong):
		return p.fail(exitUsage, err)
	case errors.As(err, &open):
		return p.fail(exitUnsure, err)
	}
	return p.fail(exitStopped, err)
}

// wrongCall is a mistake in the options or in the plan.
type wrongCall struct{ error }

// parse reads the options into what fs holds and wants a value for each of needed.
func parse(fs *flag.FlagSet, args []string, needed ...string) error {
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return err
	} else if err != nil {
		return wrongCall{err}
	}
	if fs.NArg() > 0 {
		return wrongCall{errors.New("there is a word without an option in front")}
	}
	for _, name := range needed {
		if fs.Lookup(name).Value.String() == "" {
			return wrongCall{fmt.Errorf("--%s is needed", name)}
		}
	}
	return nil
}
