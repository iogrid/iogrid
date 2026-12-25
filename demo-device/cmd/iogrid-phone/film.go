//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/film"
	"github.com/iogrid/iogrid/demo-device/internal/h264"
	"github.com/iogrid/iogrid/demo-device/internal/paint"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// A film goes on while other commands run. So `film start` leaves a program behind that takes it, and `film stop` lets that end.

const (
	filmKbps = 3000
	keyEvery = 5 * time.Second // whoever looks for a place in the film finds one
	begins   = "the film begins"
)

var errNoFilm = errors.New("no film is being taken")

// note is the file that says who takes the film, and in its second line how that has ended.
func note() (string, error) {
	folder, err := os.UserCacheDir()
	return filepath.Join(folder, "iogrid-phone-film"), err
}

const whole = "the film is whole"

func writeNote(ended string) error {
	file, err := note()
	if err != nil {
		return err
	}
	return errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(strconv.Itoa(os.Getpid())+"\n"+ended), 0o600))
}

func readNote() (pid int, ended string, err error) {
	file, err := note()
	if err != nil {
		return 0, "", err
	}
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return 0, "", errNoFilm
	}
	if err != nil {
		return 0, "", err
	}
	number, ended, _ := strings.Cut(string(raw), "\n")
	pid, err = strconv.Atoi(number)
	return pid, ended, err
}

func filmStart(ctx context.Context, p *android.Phone, self, file string) error {
	if err := p.Runs(ctx); err != nil {
		return err
	}
	if _, err := taker(); err == nil {
		return errors.New("a film is being taken already")
	}
	file, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	cmd := exec.Command(self, "film", "takes", file)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // it does not end with the shell of the customer
	said, err := os.CreateTemp("", "iogrid-film-")
	if err != nil {
		return err
	}
	defer func() { _ = errors.Join(said.Close(), os.Remove(said.Name())) }()
	cmd.Stdout, cmd.Stderr = said, said
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	for {
		words, err := os.ReadFile(said.Name())
		if err != nil {
			return err
		}
		if strings.Contains(string(words), begins) {
			return nil
		}
		select {
		case <-ended:
			words, err := os.ReadFile(said.Name())
			return errors.Join(fmt.Errorf("the film does not begin: %s", strings.TrimSpace(string(words))), err)
		case <-ctx.Done():
			_ = cmd.Process.Signal(syscall.SIGTERM)
			<-ended
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// taker finds the program that takes the film now.
func taker() (*os.Process, error) {
	pid, _, err := readNote()
	if err != nil {
		return nil, err
	}
	// Another program can have its number by now.
	words, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || !strings.Contains(string(words), "\x00film\x00takes\x00") {
		return nil, errNoFilm
	}
	return os.FindProcess(pid)
}

// filmStop returns when the file is whole. The film may have ended before, with the phone.
func filmStop(ctx context.Context) error {
	if _, _, err := readNote(); err != nil {
		return err
	}
	if who, err := taker(); err == nil {
		if err := who.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
	}
	for end := time.Now().Add(time.Minute); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(20 * time.Millisecond) {
		if _, err := taker(); err == nil {
			continue
		}
		_, ended, err := readNote()
		if err != nil {
			return err
		}
		if file, err := note(); err == nil {
			_ = os.Remove(file)
		}
		switch ended {
		case whole:
			return nil
		case "":
			return errors.New("the film broke off")
		}
		return errors.New(ended)
	}
	return errors.New("the film does not end")
}

// filmTakes takes the film until it is told to end, or until the phone is gone.
func filmTakes(ctx context.Context, p *android.Phone, file string) (err error) {
	if err := writeNote(""); err != nil {
		return err
	}
	defer func() {
		ended := whole
		if err != nil {
			ended = err.Error()
		}
		err = errors.Join(err, writeNote(ended))
	}()
	if err := p.Runs(ctx); err != nil {
		return err
	}
	width, height := p.Width, p.Height
	part := file + ".part"
	out, err := film.Create(part, width, height)
	if err != nil {
		return err
	}
	begun := time.Now()
	var writing error // only the painter's goroutine has it until it has ended
	first := make(chan struct{})
	seen := sync.OnceFunc(func() { close(first) })
	painter := &paint.Painter{
		New: func(width, height, fps, kbps int) (paint.Encoder, error) {
			return h264.Open(filepath.Join(p.Programs, h264.Library), width, height, fps, kbps)
		},
		Form: func(wire.Form) {},
		Picture: func(_ byte, key bool, data []byte) {
			if writing == nil {
				writing = out.Add(data, key, time.Since(begun))
			}
			seen()
		},
	}
	painter.Start(filmKbps)
	painter.Show()
	seeing, blind := context.WithCancel(context.WithoutCancel(ctx))
	defer blind()
	fitted := make([]byte, 4*width*height)
	eye, err := p.Look(seeing, android.Seen{Front: func(string) {}, Alive: func(bool) {}, Glass: func(g android.Glass) {
		if g.Width == width && g.Height == height {
			painter.Take(width, height, g.Stride, g.Pixels)
			return
		}
		film.Fit(fitted, width, height, g.Pixels, g.Width, g.Height, g.Stride)
		painter.Take(width, height, 4*width, fitted)
	}})
	if err != nil {
		return errors.Join(err, os.Remove(part))
	}
	painting, stop := context.WithCancel(seeing)
	defer stop()
	painted := make(chan error, 1)
	go func() { painted <- painter.Run(painting) }()
	keys := time.NewTicker(keyEvery)
	defer keys.Stop()
	for going := true; going; {
		select {
		case <-ctx.Done():
			going = false
		case <-eye.Ended: // the phone was stopped, and that ends the film as well
			going = false
		case err := <-painted:
			return errors.Join(err, writing, out.Close(time.Since(begun)), os.Remove(part))
		case <-first:
			fmt.Println(begins)
			first = nil
		case <-keys.C:
			painter.Key()
		}
	}
	stop()
	err = <-painted
	if err = errors.Join(err, writing, out.Close(time.Since(begun))); err != nil {
		return err
	}
	return os.Rename(part, file)
}
