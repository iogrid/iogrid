package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"slices"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// What a program asks of the phone of its owner. It gets a picture of the recording and texts that go with it: on the home screen the
// apps, in an app its part of the recording, a button and a field that tells how much was done in it. This phone is always quiet.

func (d *device) can() []string {
	if d.android {
		return []string{wire.OfPicture, wire.OfTexts}
	}
	return []string{wire.OfPicture}
}

func (d *device) still(ctx context.Context, m wire.Message) error {
	if d.whole == nil {
		return nil
	}
	s := wire.Still{Quiet: true}
	var picture []byte
	if slices.Contains(m.Of, wire.OfPicture) {
		part := d.parts[d.name+" jpeg"]
		if part == nil {
			part = d.parts["start jpeg"]
		}
		picture = part.frames[0]
		is, err := jpeg.DecodeConfig(bytes.NewReader(picture))
		if err != nil {
			return err
		}
		s.Picture, s.Width, s.Height = "jpeg", is.Width, is.Height
	}
	if slices.Contains(m.Of, wire.OfTexts) && d.android {
		s.Texts, s.Cursor = d.texts(), new(d.types)
		if d.types {
			s.Keyboard = &wire.Place{X: 0.5, Y: 0.93, W: 1, H: 0.14}
		}
	}
	return d.conn.Write(ctx, websocket.MessageBinary, wire.Answer(uint32(m.ID), uint64(time.Since(d.begun).Microseconds()), s, picture))
}

func (d *device) texts() []wire.Text {
	all := []wire.Text{}
	if d.whole.home {
		for i, id := range d.whole.icons {
			all = append(all, wire.Text{Text: d.whole.name(id), Kind: "button", X: 0.125 + 0.25*float64(i%4), Y: 0.25 + 0.15*float64(i/4), W: 0.2, H: 0.1, Press: true})
		}
		return all
	}
	return append(all,
		wire.Text{Text: "Part " + d.name, Kind: "text", X: 0.5, Y: 0.1, W: 0.8, H: 0.05},
		wire.Text{Text: "Sign in", Kind: "text", X: 0.5, Y: 0.2, W: 0.8, H: 0.05},
		wire.Text{Text: "Sign in", Kind: "button", X: 0.5, Y: 0.3, W: 0.8, H: 0.05, Press: true},
		wire.Text{Text: d.whole.wrote, Hint: "Address", Kind: "field", X: 0.5, Y: 0.8, W: 0.8, H: 0.05, Press: true, Focus: d.types})
}

// start opens an app by its name.
func (d *device) start(ctx context.Context, m wire.Message) error {
	if d.whole == nil || !slices.Contains(d.whole.icons, m.App) {
		return d.say(ctx, wire.Started(m.ID, wire.NotThere))
	}
	d.whole.home = false
	if err := d.to(ctx, "start"); err != nil {
		return err
	}
	return d.say(ctx, wire.Started(m.ID, wire.Opened))
}
