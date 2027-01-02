package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/iogrid/iogrid/vpn/keeper"
)

// The VPN as a container (docs/adr/0037-the-vpn-as-a-container.md). Its first process is `iogrid-vpn container`, and that one starts
// `iogrid-vpn serve`, of its own version or of a newer one. So the next four stay as they are from version to version.
const (
	isThere   = "IOGRID_VPN_CONTAINER"
	placeName = "IOGRID_VPN_PLACE"
	monthName = "IOGRID_VPN_MONTH"
	monthFile = "/run/secrets/iogrid-vpn-month"
)

// These two are set when it is built, as they are for iogridd: the keys of our lists of versions.
var updateKey, nextUpdateKey string

// placeOfCommand is where the command wants to go out, or "".
func placeOfCommand() (string, error) {
	place := strings.ToLower(strings.TrimSpace(os.Getenv(placeName)))
	if place != "" && !computer.IsPlace(place) {
		return "", errors.New(placeName + " is a country of two letters, like de, or a place, like de-frankfurt")
	}
	return place, nil
}

// engine is the VPN of this computer, or of this container.
func engine(ctx context.Context, server, folder string, l *log.Logger) (*computer.Engine, error) {
	if os.Getenv(isThere) == "" {
		return computer.New(server, folder, version, l)
	}
	place, err := placeOfCommand()
	if err != nil {
		return nil, err
	}
	e, err := computer.Contained(server, folder, version, place, l)
	if err != nil {
		return nil, err
	}
	switch code, err := os.ReadFile(monthFile); {
	case err == nil:
		go e.MonthOfFile(ctx, string(code))
	case !errors.Is(err, os.ErrNotExist):
		l.Print("the file with the code of the month: ", err)
	}
	return e, nil
}

func container(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	check := flags.Bool("check", false, "is the VPN on? For Docker and Podman")
	// For a trial.
	releases := flags.String("releases", "https://releases.iogrid.org", "where new versions come from")
	first := flags.Duration("first", 5*time.Minute+rand.N(25*time.Minute), "when it looks for one first")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return errors.New(usage)
	}
	c := client()
	if *check {
		s, err := c.Status(ctx)
		if err == nil && s.State != computer.On {
			err = errors.New(sentenceOf(s))
		}
		return err
	}
	if os.Getenv(isThere) == "" {
		return errors.New("this is what runs in the container of the VPN. On a computer it is: sudo iogrid-vpn install")
	}
	// Before anything else. From here on nothing gets out of this container.
	if err := computer.Seal(); err != nil {
		return err
	}
	if os.Getenv(monthName) != "" {
		return errors.New("take " + monthName + " out of the command: everybody who may use Docker could read the code there. " +
			"Type it: docker exec -it vpn iogrid-vpn month. Or give it as a file: " + monthFile)
	}
	if _, err := placeOfCommand(); err != nil {
		return err
	}
	if f, err := os.CreateTemp(computer.Folder, ".new-*"); err != nil {
		return errors.New("the command needs -v iogrid-vpn:" + computer.Folder + ". There is the number that the free amount and a paid month belong to")
	} else if err := errors.Join(f.Close(), os.Remove(f.Name())); err != nil {
		return err
	}
	l, err := computer.NewLog(os.Stderr)
	if err != nil {
		return err
	}
	k := keeper.Keeper{
		Program: "/usr/bin/iogrid-vpn", Version: version, Folder: computer.Folder, Releases: *releases, Web: computer.Past, Status: c.Status, Say: l.Print,
		Patience: time.Minute, First: *first, Every: 23*time.Hour + rand.N(2*time.Hour), Ask: 30 * time.Second,
		Command: func(program string) *exec.Cmd {
			cmd := exec.Command(program, "serve")
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			// A file in the volume has no right of its own.
			cmd.SysProcAttr = &syscall.SysProcAttr{AmbientCaps: []uintptr{computer.NetAdmin}}
			return cmd
		},
	}
	for _, key := range []string{updateKey, nextUpdateKey} {
		if key != "" {
			k.Keys = append(k.Keys, key)
		}
	}
	l.Print(fmt.Sprintf("iogrid-vpn %s, in a container", version))
	_ = os.Remove(filepath.Clean(c.Socket)) // of the container before: nobody shall take it for an answer
	k.Run(ctx)
	return nil
}
