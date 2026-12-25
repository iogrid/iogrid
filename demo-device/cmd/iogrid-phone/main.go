//go:build linux

// iogrid-phone is the phone with Android of a machine for Android orders, for the tests of a customer's app
// (docs/contracts/builds-v1, section 5):
//
//	iogrid-phone start [--width N] [--height N] [--dpi N] [--fps N]
//	iogrid-phone picture <file.png>
//	iogrid-phone film start <file.mp4>
//	iogrid-phone film stop
//	iogrid-phone stop
//
// Exit codes: 0 done, 1 it did not work, 2 a wrong call, 3 there is no phone in this image, 5 the phone could not be closed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/iogrid/iogrid/demo-device/internal/android"
)

const usage = "usage: iogrid-phone start [--width N] [--height N] [--dpi N] [--fps N] | picture FILE | film start FILE | film stop | stop"

var errCall = errors.New(usage)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "iogrid-phone:", err)
	}
	os.Exit(code(err))
}

func code(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errCall):
		return 2
	case errors.Is(err, android.ErrNoPhone):
		return 3
	case errors.Is(err, android.ErrOpen):
		return 5
	}
	return 1
}

func run(ctx context.Context, args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	p := &android.Phone{Form: android.Usual, Programs: filepath.Dir(self), Log: func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "iogrid-phone: "+format+"\n", args...)
	}}
	switch {
	case len(args) > 0 && args[0] == "start":
		if err := form(&p.Form, args[1:]); err != nil {
			return err
		}
		return p.Start(ctx)
	case len(args) == 2 && args[0] == "picture":
		if err := p.Runs(ctx); err != nil {
			return err
		}
		return p.Picture(ctx, args[1])
	case len(args) == 3 && args[0] == "film" && args[1] == "start":
		return filmStart(ctx, p, self, args[2])
	case len(args) == 2 && args[0] == "film" && args[1] == "stop":
		return filmStop(ctx)
	case len(args) == 3 && args[0] == "film" && args[1] == "takes": // the one that `film start` leaves behind
		return filmTakes(ctx, p, args[2])
	case len(args) == 1 && args[0] == "stop":
		err := filmStop(ctx)
		if errors.Is(err, errNoFilm) {
			err = nil
		}
		return errors.Join(err, p.Stop(ctx, true))
	}
	return errCall
}

// form reads what the phone is to look like.
func form(f *android.Form, args []string) error {
	words := flag.NewFlagSet("start", flag.ContinueOnError)
	words.SetOutput(io.Discard)
	words.IntVar(&f.Width, "width", f.Width, "")
	words.IntVar(&f.Height, "height", f.Height, "")
	words.IntVar(&f.DPI, "dpi", f.DPI, "")
	words.IntVar(&f.FPS, "fps", f.FPS, "")
	if err := words.Parse(args); err != nil || words.NArg() > 0 {
		return errCall
	}
	for _, one := range []struct {
		name            string
		is, least, most int
	}{{"width", f.Width, 240, 2560}, {"height", f.Height, 240, 2560}, {"dpi", f.DPI, 100, 640}, {"fps", f.FPS, 1, 60}} {
		if one.is < one.least || one.is > one.most {
			return fmt.Errorf("--%s goes from %d to %d\n%w", one.name, one.least, one.most, errCall)
		}
	}
	if f.Width%2 != 0 || f.Height%2 != 0 {
		return fmt.Errorf("--width and --height are even\n%w", errCall)
	}
	return nil
}
