// onecert orders one certificate at Apple, of the kind Apple Distribution, for a signing request that
// somebody else has made. That is all it can do: it cannot revoke, delete or change one, it cannot
// order a second one in the same run, and it never sees a private key. See gate in gate.go.
//
// It is a program of its own because cmd/adhoc promises that it never makes a certificate.
//
// For people: docs/how-to/sign-ad-hoc.md, "One more certificate"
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

const usage = `onecert: order one Apple Distribution certificate for a signing request

  onecert --request FILE --out DIR [--make --sum HEX]
      Looks at Apple how many certificates the team has, and whether one of them has the key of
      this request already. It makes nothing without --make. It prints the SHA-256 of the public key
      of the request, so that a person can see whether it is the right one.
      --request FILE  one public signing request (PEM), with an RSA key of 2048 bits and signed by
                      it. A file that holds a private key is refused
      --out DIR       a new or empty folder outside of every Git work tree, readable for you alone,
                      for certificate.cer and for what is not for a log (apple-says.txt)
      --make          sends one order for one certificate, and only if the team has exactly one for
                      distribution so far. There is never a second order: if Apple's answer is not
                      clear, it only reads whether the certificate is there now
      --sum HEX       needed for an order: the SHA-256 that the look has printed. So only somebody who
                      has read the look orders, and only for the same request
      The key for Apple is APP_STORE_CONNECT_ISSUER_ID, APP_STORE_CONNECT_KEY_ID and
      APP_STORE_CONNECT_PRIVATE_KEY in the environment, or each as a file that <name>_FILE names.

Exit code: 0, 1 when something is not as it has to be, 2 for a wrong call or request, 3 when
nobody can say whether Apple has made one: look at it there before you go on. 4 when one is made and
a file could not be written: a look with the same request and another folder writes it down.
`

const (
	exitStopped = 1
	exitUsage   = 2
	exitUnsure  = 3
	exitMade    = 4
)

// program is what a run needs from outside; a test gives its own.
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
	_, _ = fmt.Fprintf(p.err, "onecert: %v\n", err)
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

// untilEnded ends its context when somebody ends the program: with Ctrl-C or Ctrl-\, from outside, or by
// closing the terminal. It then still tells what it has done. That its output goes nowhere any more,
// as behind a tee that has ended first, must not end it before.
func untilEnded() (context.Context, context.CancelFunc) {
	signal.Ignore(syscall.SIGPIPE)
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
}

func (p *program) run(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("onecert", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	request, out := fs.String("request", "", ""), fs.String("out", "", "")
	makeOne, sum := fs.Bool("make", false, ""), fs.String("sum", "", "")
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		p.say("%s", usage)
		return 0
	case err != nil:
		return p.fail(exitUsage, err)
	case fs.NArg() > 0:
		return p.fail(exitUsage, errors.New("there is a word without an option in front"))
	case *request == "" || *out == "":
		return p.fail(exitUsage, errors.New("--request and --out are needed; onecert --help shows more"))
	}
	err = p.order(ctx, *request, *out, *makeOne, *sum)
	var wrong wrongCall
	var open unsure
	var made unwritten
	switch {
	case err == nil:
		return 0
	case errors.As(err, &wrong):
		return p.fail(exitUsage, err)
	case errors.As(err, &open):
		return p.fail(exitUnsure, err)
	case errors.As(err, &made):
		return p.fail(exitMade, err)
	}
	return p.fail(exitStopped, err)
}

// wrongCall is a mistake in the options or in the request.
type wrongCall struct{ error }
