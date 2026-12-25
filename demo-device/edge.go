package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os/exec"
	"regexp"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// iOS takes a finger that comes down from the upper edge for its own: for its messages on the left, for its switches on the
// right. Both stand over the app, and the visitor has no way back. For that iOS looks only at where the finger began, and
// not, as at the lower edge, for a mark in the touch (measured with iOS 26.5). So no finger that moves begins there.

// The upper edge is where the app has it. An app may turn itself, as many games do, or stay as it is when the visitor turns
// the phone.

// strip is the status bar and a little more, as a part of the picture.
const strip = 0.075

// lie is how the app lies on the glass of the phone, whatever the visitor's picture does.
type lie int

const (
	nobodyKnows lie = iota
	upright
	sideways
)

// UI Orientation is what simctl says of each screen. It means the app in front, not the phone.
var orientation = regexp.MustCompile(`(?m)^\s*UI Orientation:\s*(Portrait|Landscape)\b`)

var toLook = 2 * time.Second // another one in tests

// lies looks how the app lies, as long as the demo goes on. It cannot turn without a new picture, so only then.
func (d *demo) lies(ctx context.Context) {
	seen, quiet := int64(0), false
	for ctx.Err() == nil {
		if sent := d.sent.Load(); sent != seen {
			seen = sent
			said, err := simctl(ctx, 10*time.Second, "io", d.phone.udid, "enumerate")
			now := nobodyKnows
			// The first screen is the one of the phone itself.
			if found := orientation.FindStringSubmatch(said); found != nil {
				now = map[string]lie{"Portrait": upright, "Landscape": sideways}[found[1]]
			}
			if now == nobodyKnows && ctx.Err() == nil && !quiet {
				quiet = true
				d.log("simctl does not say how the app lies on the glass, so an app that turns itself has an open edge: %v", err)
			}
			d.mu.Lock()
			d.lie = now
			d.mu.Unlock()
		}
		wait(ctx, toLook)
	}
}

// So far a finger may slip and is still a tap; for iOS that is about 10 points.
const slipX, slipY = 0.025, 0.012

// upper is a finger of the visitor's that went down in the strip.
type upper struct {
	waits bool // iOS knows nothing of it yet
	kept  bool // iOS has it, and it does not get into the strip
	x, y  float64
}

// below is the next place outside the strip. An app on its side can have its upper edge at either long side of the glass.
func (d *demo) below(x, y float64) (float64, float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.lie == sideways && d.wide: // the app turned with the picture, perhaps the other way round
		return x, min(max(y, strip), 1-strip)
	case d.lie == sideways:
		return min(max(x, strip), 1-strip), y
	case d.lie == upright && d.wide: // it did not turn with the picture
		return min(x, 1-strip), y
	case d.wide:
		return min(x, 1-strip), max(y, strip)
	}
	return x, max(y, strip)
}

// touch gives a touch to iOS. A finger in the strip waits: when it is lifted there it was a tap, and for iOS that is the way
// to the top of a list. When it moves, it begins below the strip, and pulls what the app has there.
func (d *demo) touch(ctx context.Context, u *upper, m wire.Message) {
	switch m.Phase {
	case "down":
		*u = upper{x: m.X, y: m.Y}
		if x, y := d.below(m.X, m.Y); x != m.X || y != m.Y {
			u.waits = true
			return
		}
	case "move":
		if !u.waits {
			break
		}
		if math.Abs(m.X-u.x) < slipX && math.Abs(m.Y-u.y) < slipY {
			return
		}
		u.waits, u.kept = false, true
		x, y := d.below(u.x, u.y)
		d.finger(ctx, "down", m.ID, x, y)
	case "up":
		if !u.waits {
			break
		}
		u.waits = false
		if !d.inApp() {
			return
		}
		d.finger(ctx, "down", m.ID, u.x, u.y)
		wait(ctx, betweenWays)
		m.X, m.Y = u.x, u.y
	}
	if u.kept {
		m.X, m.Y = d.below(m.X, m.Y)
	}
	d.finger(ctx, m.Phase, m.ID, m.X, m.Y)
}

func (d *demo) finger(ctx context.Context, phase string, id int, x, y float64) {
	d.fromOutside(ctx, "touch %s %d %.5f %.5f", phase, id, x, y)
}

// Whatever else brings something of iOS over the app: each program of iOS writes into its log which of its windows gets a
// touch. That is read as tapflow (MIT) does it: THIRD_PARTY.md. It says nothing of what is touched or typed.
const landing = `process == "SpringBoard" AND subsystem == "com.apple.UIKit" AND category == "EventDispatch" AND eventMessage BEGINSWITH "Sending UIEvent type: 0; subtype: 0; to window:"`

// notTheApp are the messages, the switches and the home screen. A question of iOS to the visitor, whether the app may do
// something, and the status bar have windows of their own and stay.
var notTheApp = regexp.MustCompile(`to window: <(SBCoverSheetWindow|SBControlCenterWindow|SBHomeScreenWindow):`)

// landings brings the app back when a touch gets to something of iOS that stands over it, for as long as the demo goes on.
func (d *demo) landings(ctx context.Context) {
	for range 5 {
		err := d.readLandings(ctx)
		if ctx.Err() != nil {
			return
		}
		d.log("iOS does not say any more where a touch gets to: %v", err)
		wait(ctx, 5*time.Second)
	}
}

func (d *demo) readLandings(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "xcrun", "simctl", "spawn", d.phone.udid, "log", "stream", "--style", "ndjson", "--predicate", landing)
	// It ends its half inside the phone only when it is asked to.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var last time.Time
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		var line struct {
			Message string `json:"eventMessage"`
		}
		if json.Unmarshal(lines.Bytes(), &line) != nil {
			continue // its first line is no JSON
		}
		if window := notTheApp.FindStringSubmatch(line.Message); window != nil && d.inApp() {
			last = d.uncover(window[1], last)
		}
	}
	return errors.Join(lines.Err(), cmd.Wait())
}

// A finger is told many times, and the app needs a moment to come back.
var toUncover = 3 * time.Second // another one in tests

// uncover brings the app back. When it was brought back a moment ago and that did not help, the sign goes between.
func (d *demo) uncover(window string, last time.Time) time.Time {
	since := time.Since(last)
	if since < toUncover {
		return last
	}
	d.log("a touch got to %s of iOS and not to the app", window)
	if since < 5*toUncover {
		d.hands.put(wire.Message{T: "button", Name: "home"})
	} else {
		d.hands.put(wire.Message{T: back})
	}
	return time.Now()
}
