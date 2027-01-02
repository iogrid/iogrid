// Package keeper is the first process of the VPN's container (docs/adr/0037-the-vpn-as-a-container.md). It keeps one child,
// `iogrid-vpn serve`, and brings new versions of it. It never ends by itself: a container that starts again has a new
// network, and the others would stay behind in the one before.
package keeper

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"slices"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
)

// Keeper is made by the command `iogrid-vpn container`.
type Keeper struct {
	// Program and Version are those of the image, Folder is in the volume: newer ones lie there.
	Program, Version, Folder string
	// Releases is where we publish, and Web makes a way there.
	Releases string
	Web      func() *http.Client
	// Keys are those that our list of a version may be signed with. Without one no new version comes.
	Keys []string
	// Command is the child, ready to start, and Status asks it how it is.
	Command func(program string) *exec.Cmd
	Status  func(context.Context) (computer.Status, error)
	Say     func(...any)

	// Patience is how long a new version has until it has proved itself. The first look for one comes after First, and
	// from then on one after each Every.
	Patience, First, Every time.Duration
	// Ask is how often the child is asked how it is. One that gives no answer ten times begins anew.
	Ask time.Duration
}

// program is one version of iogrid-vpn.
type program struct{ version, file string }

type child struct {
	cmd   *exec.Cmd
	begun time.Time
	ended chan struct{}
}

func (k *Keeper) start(p program) *child {
	c := &child{cmd: k.Command(p.file), begun: time.Now(), ended: make(chan struct{})}
	if err := c.cmd.Start(); err != nil {
		k.Say(p.version, " does not start: ", err)
		close(c.ended)
		return c
	}
	go func() {
		if err := c.cmd.Wait(); err != nil {
			k.Say(p.version, " has ended: ", err)
		}
		close(c.ended)
	}()
	return c
}

// stop waits until it has ended. Docker leaves the container ten seconds for that.
func (c *child) stop() {
	select {
	case <-c.ended:
		return
	default:
	}
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-c.ended:
	case <-time.After(8 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.ended
	}
}

// falls are the ends of a child that nobody has asked for.
type falls struct {
	row  int         // one after the other, each within a minute after its start
	hour []time.Time // within an hour
}

func (f *falls) add(begun, now time.Time) {
	if now.Sub(begun) > time.Minute {
		f.row = 0
	}
	f.row++
	f.hour = append(slices.DeleteFunc(f.hour, func(at time.Time) bool { return now.Sub(at) > time.Hour }), now)
}

// pause is how long the next start waits. It never goes below a second: the log of a container has no end by default.
func (f *falls) pause() time.Duration {
	return min(time.Second<<min(f.row, 5), 30*time.Second)
}

// Run keeps the child until ctx ends.
func (k *Keeper) Run(ctx context.Context) {
	found := make(chan program)
	go k.look(ctx, found)
	p := k.choose()
	c, f, silent := k.start(p), falls{}, 0
	ask := time.NewTicker(k.Ask)
	defer ask.Stop()
	for {
		select {
		case <-ctx.Done():
			c.stop()
			return
		case next := <-found:
			p, c = k.change(ctx, p, c, next)
			f, silent = falls{}, 0
		case <-ask.C:
			if silent++; k.answers(ctx) {
				silent = 0
			}
			if silent == 10 {
				k.Say(p.version, " does not answer, so it begins anew")
				c.stop()
			}
		case <-c.ended:
			if f.add(c.begun, time.Now()); len(f.hour) >= 3 && p.version != k.Version {
				k.Say(p.version, " does not stay. The program of the image goes on: ", k.Version)
				k.note("failed", p.version)
				p = k.own()
				f = falls{}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(f.pause()):
			}
			c, silent = k.start(p), 0
		}
	}
}

func (k *Keeper) answers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := k.Status(ctx)
	return err == nil
}

// change goes over to another version. It stays when it has proved itself; otherwise the one before comes back.
func (k *Keeper) change(ctx context.Context, old program, c *child, next program) (program, *child) {
	s, err := k.Status(ctx)
	wasOn := err == nil && s.State == computer.On
	c.stop()
	trial := k.start(next)
	if k.proves(ctx, trial, next, wasOn) {
		k.note("now", next.version)
		k.Say("new version: ", next.version)
		return next, trial
	}
	trial.stop()
	c = k.start(old)
	// Where the one before does not get on either, it is the network, and the new one has its turn another time.
	if k.proves(ctx, c, old, wasOn) {
		k.note("failed", next.version)
		k.Say(next.version, " does not work here, so ", old.version, " goes on")
	}
	return old, c
}

// proves: it answers as what it is, and is on again if the VPN was on.
func (k *Keeper) proves(ctx context.Context, c *child, p program, wasOn bool) bool {
	ctx, cancel := context.WithTimeout(ctx, k.Patience)
	defer cancel()
	for {
		if s, err := k.Status(ctx); err == nil && s.Version == p.version && (!wasOn || s.State == computer.On) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-c.ended:
			return false
		case <-time.After(time.Second):
		}
	}
}

// look says when there is a newer version in the volume.
func (k *Keeper) look(ctx context.Context, found chan<- program) {
	if len(k.Keys) == 0 {
		return
	}
	for wait := k.First; ; wait = k.Every {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		p, err := k.fetch(ctx)
		switch {
		case err == nil:
			select {
			case found <- p:
			case <-ctx.Done():
			}
		case !errors.Is(err, errNothingNew):
			k.Say("looking for a new version: ", err)
		}
	}
}
