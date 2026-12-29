package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/room"
)

// roomCloser closes what a customer sends, here on the customer's computer, for the room that works on the order:
// docs/contracts/room-v1.md, section 8, the first way. Nobody on the way can read it, also not ioGrid.
//
// No command uses it yet.
type roomCloser struct {
	keys  *room.KeySource
	needs room.Needs
	// pass asks for the present pass of the order. Empty: no computer has taken it yet.
	pass func(context.Context) (string, error)
	say  func(string, ...any)
	// every is how often it asks.
	every time.Duration
}

// close waits for a pass, checks it here, and writes the closed content. It returns the text of the pass, which
// has our signature on it: whoever keeps it can show later for whom this was closed.
func (c *roomCloser) close(ctx context.Context, to io.Writer, content io.Reader) (string, error) {
	pass, text, err := c.wait(ctx)
	if err != nil {
		return "", err
	}
	return text, pass.Close(to, content)
}

func (c *roomCloser) wait(ctx context.Context) (room.Pass, string, error) {
	var said string
	once := func(words string) {
		if words != said {
			c.say("%s", words)
			said = words
		}
	}
	for {
		text, err := c.pass(ctx)
		if err != nil {
			return room.Pass{}, "", err
		}
		if text == "" {
			once("Waiting for a computer …")
		} else {
			pass, err := c.keys.Check(ctx, text, c.needs)
			switch {
			case err == nil:
				return pass, text, nil
			case errors.Is(err, room.ErrNoKeys):
				once("ioGrid's public keys cannot be read just now. Trying again …")
			case errors.Is(err, room.Old):
				once("The computer's pass is over. Waiting for the next one … If this goes on, is the clock of this computer right?")
			default:
				return room.Pass{}, "", notSent(err)
			}
		}
		select {
		case <-ctx.Done():
			return room.Pass{}, "", ctx.Err()
		case <-time.After(c.every):
		}
	}
}

// notSent says in plain words why nothing was closed for this computer.
func notSent(err error) error {
	why := "what came is no good pass for this order"
	switch {
	case errors.Is(err, room.Early):
		why = "the clock of this computer is behind"
	case errors.Is(err, room.LowLevel):
		why = "the computer does not have the level of protection that you asked for"
	case errors.Is(err, room.NotChecked):
		why = "ioGrid has not checked the owner of this computer"
	case errors.Is(err, room.LowVersion):
		why = "the computer has a version of ioGrid's program that is too old"
	}
	return fmt.Errorf("nothing was sent: %s (%w)", why, err)
}
