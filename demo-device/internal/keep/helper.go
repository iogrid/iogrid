package keep

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// The files of a phone with Android belong to many users, so only root can read them all and give each back to its owner. This program is
// then started a second time as root, for one thing:
//
//	<program> keep put <package> <folder>                the folder becomes what the package holds, as a whole or not at all
//	<program> keep take <package> <most> <folder>        the package becomes what the folder holds; its Head comes on standard input
//	<program> keep copy <folder> <copy> <container>      the same, but of a phone that is used: it stands still only for a moment
//
// The package lies in a file that is there already, so it stays the file of whoever has made it. On standard output comes one line, Told.
// Standard input stays open as long as somebody wants the work: when it ends, however the first program has ended, the second one lets the
// phone go on and ends too. (sudo passes no signal on that comes from its own group of processes.)
const Word = "keep"

// Told is what the second program says about its work.
type Told struct {
	Left  int           `json:"left"`  // what no package takes
	Still time.Duration `json:"still"` // so long the phone stood still
}

// The exit codes for the errors that have a name.
var codes = map[int]error{3: ErrUnreadable, 4: ErrTooLarge, 5: ErrOther}

// Helper is that second program.
func Helper(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	in := bufio.NewReader(os.Stdin)
	var head Head
	if len(args) > 0 && args[0] == "take" {
		line, err := in.ReadBytes('\n')
		if err = errors.Join(err, json.Unmarshal(line, &head)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	go func() {
		_, _ = io.Copy(io.Discard, in)
		cancel(errors.New("nobody wants it any more"))
	}()
	told, err := help(ctx, args, head)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		for code, is := range codes {
			if errors.Is(err, is) {
				return code
			}
		}
		return 1
	}
	_ = json.NewEncoder(os.Stdout).Encode(told)
	return 0
}

func help(ctx context.Context, args []string, head Head) (told Told, err error) {
	var most int64
	switch {
	case len(args) == 3 && args[0] == "put":
		return told, put(ctx, args[1], args[2])
	case len(args) == 4 && args[0] == "take":
		if _, err := fmt.Sscan(args[2], &most); err != nil {
			return told, err
		}
		to, err := os.OpenFile(args[1], os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			return told, err
		}
		told.Left, err = Pack(ctx, to, most, head, []Part{Android(args[3])})
		return told, errors.Join(err, to.Close())
	case len(args) == 4 && args[0] == "copy":
		if err := os.RemoveAll(args[2]); err != nil { // of a copy before this one
			return told, err
		}
		if err := roomFor(args[1], args[2]); err != nil {
			return told, err
		}
		told.Left, err = Copy(ctx, Android(args[1]), args[2], func(do func() error) error {
			from := time.Now()
			_, err := command.Run(ctx, 20*time.Second, "", "docker", "pause", args[3])
			if err == nil {
				err = do()
			}
			// Whatever has gone wrong, and also when nobody wants the copy any more.
			_, wakes := command.Run(context.WithoutCancel(ctx), 20*time.Second, "", "docker", "unpause", args[3])
			told.Still = time.Since(from)
			return errors.Join(err, wakes)
		})
		return told, err
	}
	return told, errors.New("usage: keep put <package> <folder> | take <package> <most> <folder> | copy <folder> <copy> <container>")
}

// put unpacks beside the folder and swaps the two only when all of it is there.
func put(ctx context.Context, file, folder string) error {
	next, before := folder+".next", folder+".before"
	if err := errors.Join(os.RemoveAll(next), os.RemoveAll(before)); err != nil { // of a try that was cut
		return err
	}
	p, err := Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = p.Close() }()
	if err := p.Unpack(ctx, []Part{Android(next)}); err != nil {
		return errors.Join(err, os.RemoveAll(next))
	}
	if err := os.Rename(folder, before); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(next, folder); err != nil {
		return err
	}
	return os.RemoveAll(before)
}

// roomFor: a copy needs as much as there is.
func roomFor(folder, copied string) error {
	w, err := newWalk(Android(folder))
	if err != nil {
		return err
	}
	defer func() { _ = w.root.Close() }()
	bytes := int64(0)
	err = w.each(context.Background(), func(t thing) error {
		if t.info.Mode().IsRegular() {
			bytes += t.info.Sys().(*syscall.Stat_t).Blocks * 512
		}
		return nil
	})
	if err != nil {
		return err
	}
	return room(filepath.Dir(copied), bytes)
}

// Errors gives an error of the second program its name again.
func Errors(code int, err error) error {
	if is := codes[code]; is != nil {
		return fmt.Errorf("%w (%w)", is, err)
	}
	return err
}

// Android14 is the system of the phone that the machines of Android orders have (builds-v1, section 5): its API level.
const (
	RecipeAndroid = "android-1"
	Android14     = "34"
)

// Android is the one part of android-1: /data as a whole. Without what an app or Android makes again by itself, and that is measured: a
// phone went on in another machine without it.
func Android(folder string) Part {
	return Part{Name: "data", Folder: folder, Inside: "/data", Leaves: func(name string) bool {
		return slices.ContainsFunc(again, func(one string) bool { return below(name, one) })
	}}
}

// again is what is left out: everything in these folders, not they themselves. A * is one folder of any name.
var again = []string{"data/*/cache", "data/*/code_cache", "dalvik-cache", "anr", "tombstones", "system/dropbox", "app-staging", "local/tmp"}

// below says whether a name lies in such a folder.
func below(name, folder string) bool {
	parts, its := strings.Split(name, "/"), strings.Split(folder, "/")
	if len(parts) <= len(its) {
		return false
	}
	for i, one := range its {
		if one != "*" && one != parts[i] {
			return false
		}
	}
	return true
}
