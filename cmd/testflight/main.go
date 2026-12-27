// testflight brings one signed app to one tester through TestFlight, without a Mac.
//
//	testflight look        --plan plan.json                  what the entry has: builds, groups, people
//	testflight identifiers --plan plan.json                  the plan's identifiers that are not there, with their capabilities
//	testflight profiles    --plan plan.json --out folder     the App Store profiles for the plan's certificate
//	testflight upload      --plan plan.json --file app.ipa   the signed file to Apple, until Apple is through with it
//	testflight declare     --plan plan.json                  the plan's answer about encryption, for that build
//	testflight invite      --plan plan.json                  the build to the plan's group, with the plan's tester alone in it
//
// Each step can be started again: it takes what is there already. apple.go has the list of all that
// it can send to Apple. The steps for a person: docs/how-to/testflight-without-a-mac.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "testflight:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("the first word is look, identifiers, profiles, upload, declare or invite")
	}
	step := args[0]
	if _, known := writes[step]; !known {
		return fmt.Errorf("there is no step %q: look, identifiers, profiles, upload, declare or invite", step)
	}
	flags := flag.NewFlagSet(step, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	planFile := flags.String("plan", "", "")
	folder := flags.String("out", "", "")
	file := flags.String("file", "", "")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() > 0 {
		return errors.New("the options are --plan, --out and --file, each with a value")
	}
	p, err := readPlan(*planFile, step)
	if err != nil {
		return err
	}
	if step == "profiles" {
		if *folder == "" {
			return errors.New("--out is missing")
		}
		if err := checkOut(*folder); err != nil {
			return err
		}
	}
	key, err := readKey(getenv)
	if err != nil {
		return err
	}
	j := &job{apple: newApple(key, step), plan: p, out: out, parts: &http.Client{Timeout: 10 * time.Minute},
		keep: func(name string, content []byte) error { return writePrivate(*folder, name, content) }}
	switch step {
	case "look":
		return j.look(ctx)
	case "identifiers":
		return j.identifiers(ctx)
	case "profiles":
		return j.profiles(ctx)
	case "upload":
		return j.upload(ctx, *file)
	case "declare":
		return j.declare(ctx)
	default:
		return j.invite(ctx)
	}
}

func readPlan(file, step string) (*plan, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, errors.New("the file of --plan cannot be opened")
	}
	defer func() { _ = f.Close() }()
	read := json.NewDecoder(io.LimitReader(f, 1<<20))
	read.DisallowUnknownFields()
	var p plan
	if err := read.Decode(&p); err != nil {
		return nil, errors.New("the plan is no JSON of the kind that this program wants") // its text could stand in the error
	}
	return &p, p.check(step)
}
