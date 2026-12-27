package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/paint"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// A program that uses the phone of its owner (docs/contracts/demo-v1, "What is on the glass now"; ADR 0013). It does not follow the film: it
// asks, and gets one answer, when all is done that it has asked for before and the glass is quiet. The answer is made beside the visitor's
// fingers and the film, so neither waits for it.

// glance is what a phone can say of its glass. since is when something there has changed last, zero before the first picture.
type glance struct {
	since   func() time.Time
	picture func(context.Context) (*image.RGBA, error)
	texts   func(context.Context) (all []wire.Text, cut bool, err error) // nil: this phone has only pictures
}

func (g glance) can() []string {
	if g.texts != nil {
		return []string{wire.OfPicture, wire.OfTexts}
	}
	return []string{wire.OfPicture}
}

type question struct {
	wire.Message
	hand time.Time // when something was done last, before it
}

// calm is how long nothing may move until the glass is quiet, and atMost how long that is waited for. A cursor blinks every 500 ms, and
// that is quiet.
var (
	calm   = 400 * time.Millisecond // others in tests
	atMost = 2500 * time.Millisecond
)

// longestStill is the longer side of such a picture: a text on it can still be read, and it is small enough to be looked at often.
const longestStill = 1000

// ask puts a question behind what was done before it. Only act calls it. A newer question takes the place of one that nobody has begun with.
func (d *demo) ask(m wire.Message, hand time.Time) {
	select {
	case <-d.asks:
	default:
	}
	d.asks <- question{m, hand}
}

// answersAll answers one question after the other.
func (d *demo) answersAll(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case q := <-d.asks:
			if raw := d.answer(ctx, q); raw != nil && ctx.Err() == nil {
				d.out.still(raw)
			}
		}
	}
}

func (d *demo) answer(ctx context.Context, q question) []byte {
	s := wire.Still{Quiet: d.quiet(ctx, q.hand)}
	at := uint64(time.Since(d.begun).Microseconds())
	var picture *image.RGBA
	var err error
	fails := func(what string) {
		if ctx.Err() == nil {
			d.log("no %s of the glass: %v", what, err)
		}
		s.Failed = append(s.Failed, what)
	}
	if slices.Contains(q.Of, wire.OfPicture) {
		if picture, err = d.glance.picture(ctx); err != nil {
			fails(wire.OfPicture)
		}
	}
	if slices.Contains(q.Of, wire.OfTexts) && d.glance.texts != nil {
		if s.Texts, s.Cut, err = d.glance.texts(ctx); err != nil {
			s.Texts = nil
			fails(wire.OfTexts)
		}
	}
	if picture == nil {
		return wire.Answer(uint32(q.ID), at, s, nil)
	}
	picture = paint.Small(picture, longestStill)
	s.Picture, s.Width, s.Height = "jpeg", picture.Rect.Dx(), picture.Rect.Dy()
	for quality := 85; quality > 20; quality -= 20 {
		data, err := paint.JPEG(picture, quality)
		if err != nil {
			break
		}
		if raw := wire.Answer(uint32(q.ID), at, s, data); raw != nil {
			return raw
		}
	}
	return wire.Answer(uint32(q.ID), at, wire.Still{Quiet: s.Quiet, Failed: q.Of}, nil)
}

// quiet waits until nothing has moved for calm. What was done just before the question has its effect only after it.
func (d *demo) quiet(ctx context.Context, hand time.Time) bool {
	asked := time.Now()
	for ctx.Err() == nil {
		last := hand
		if at := d.glance.since(); at.After(last) {
			last = at
		}
		now := time.Now()
		if last.IsZero() { // nothing is on the glass yet
			last = now
		}
		left := last.Add(calm).Sub(now)
		if left <= 0 {
			return true
		}
		if now.Sub(asked) >= atMost {
			return false
		}
		wait(ctx, min(left, 50*time.Millisecond))
	}
	return false
}

// isApp is the name of an app as Android or iOS has it. It never looks like an option for the program that it is given to.
var isApp = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,199}$`).MatchString

// startsApp opens an app of the owner's phone by its name, as his finger on its icon does: one that runs goes on as it was.
func (d *demo) startsApp(ctx context.Context, m wire.Message, open func(ctx context.Context, app string) error) {
	is := wire.NotThere
	if d.whole != nil && isApp(m.App) {
		switch err := open(ctx, m.App); {
		case err == nil:
			is = wire.Opened
		case errors.Is(err, errNotThere):
		default:
			if ctx.Err() != nil {
				return
			}
			d.log("an app does not open: %v", err)
			is = wire.Failed
		}
	}
	d.out.message(wire.Started(m.ID, is))
}

var errNotThere = errors.New("the phone has no such app")

// ofIPhone is the glass of an iPhone. It says no texts: a way of our own to them would go through a private part of Xcode (ADR 0013).
func (d *demo) ofIPhone() glance {
	return glance{picture: d.shot, since: func() time.Time {
		if at := d.moved.Load(); at != 0 {
			return time.Unix(0, at)
		}
		return time.Time{}
	}}
}

// shot is a picture that the simulator makes itself, so the film and its program have nothing to do with it.
func (d *demo) shot(ctx context.Context) (*image.RGBA, error) {
	file := filepath.Join(d.work, "still.jpeg")
	if _, err := simctl(ctx, 15*time.Second, "io", d.phone.udid, "screenshot", "--type=jpeg", "--mask=ignored", file); err != nil {
		return nil, err
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close(); _ = os.Remove(file) }()
	is, err := jpeg.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("the picture of the simulator: %w", err)
	}
	upright := image.NewRGBA(image.Rect(0, 0, is.Bounds().Dx(), is.Bounds().Dy()))
	draw.Draw(upright, upright.Rect, is, is.Bounds().Min, draw.Src)
	d.mu.Lock()
	wide := d.wide
	d.mu.Unlock()
	if wide && upright.Rect.Dy() > upright.Rect.Dx() { // in the simulator it stays upright when the phone is turned, as in screen.swift
		return paint.Clockwise(upright), nil
	}
	return upright, nil
}

// openApp opens an app of the iPhone.
func (d *demo) openApp(ctx context.Context, app string) error {
	_, err := d.phone.open(ctx, time.Minute, d.phone.udid, app)
	if err == nil || ctx.Err() != nil {
		return err
	}
	if _, none := simctl(ctx, 30*time.Second, "get_app_container", d.phone.udid, app, "app"); none != nil {
		return errNotThere
	}
	return err
}
