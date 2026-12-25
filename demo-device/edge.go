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

// iOS takes a finger that comes from the upper edge for its own: for its messages on the left, for its switches on the right.
// Both stand over the app, and the visitor has no way back. For that iOS looks only at where the finger began, and not, as at
// the lower edge, for a mark in the touch (measured with iOS 26.5).
//
// Which edge of the glass is the upper one depends on how the app lies, and an app can turn itself at any moment. Whoever asks
// for that knows what was, not what is. What does not change is what the app names in its Info.plist. When it names no
// position on its side, its upper edge is always the top of the glass. Else the long sides are closed too, all the time. The
// bottom of the glass is open: no iPhone of this kind shows an app upside down. An app that turns itself and does not name it
// is left to landings, below.
//
// At a closed edge iOS gets a finger as a whole tap or not there.

// Measured on an iPhone 17 with iOS 26.5, in steps of 5 points: at the app's upper edge iOS takes a finger for its messages from 25
// points and not from 30, and for its switches from 50 and not from 55. The switches have the end before the app's upper right
// corner: a finger 131 points from it was theirs, one 160 points from it was not. That corner is at the upper end of the glass's
// left side when the app lies on the one side, and at the lower end of the right side when it lies on the other.
//
// What is closed is a little more, as a part of the glass of 402 by 874 points: top for all of its upper edge, side for a long side,
// and switches for so much of it before such a corner as corner says.
const top, side, switches, corner = 60.0 / 874, 35.0 / 402, 60.0 / 402, 175.0 / 874

// So far a finger may slip and is still a tap; for iOS that is about 10 points.
const slipX, slipY = 0.025, 0.012

// toHold is when a finger that rests is no tap any more. The app gets it then, a little further in: a key that is held, a menu
// of a long press.
var toHold = 300 * time.Millisecond // another one in tests

// held is a message of our own in the queue of the visitor's: look whether this finger still rests.
const held = "held"

// first is a finger of the visitor's that went down at a closed edge.
type first struct {
	waits bool // iOS knows nothing of it yet
	kept  bool // iOS has it further in, until it comes there itself
	x, y  float64
	since time.Time
}

// furtherIn is the next place that is not at a closed edge, and whether this one is. How deep a long side is closed depends on
// where the finger began, so it does not jump when it moves along the side.
func (d *demo) furtherIn(f *first, x, y float64) (float64, float64, bool) {
	d.mu.Lock()
	wide, long := d.wide, d.phone.mayTurn
	d.mu.Unlock()
	// On the glass. When the visitor has turned the phone, its top is on the right of his picture.
	atX, atY, began := x, y, f.y
	if wide {
		atX, atY, began = y, 1-x, 1-f.x
	}
	inX, inY := atX, max(atY, top)
	if long {
		left, right := side, side
		if began < corner {
			left = switches
		}
		if began > 1-corner {
			right = switches
		}
		inX = min(max(atX, left), 1-right)
	}
	switch {
	case inX == atX && inY == atY:
		return x, y, false
	case wide:
		return 1 - inY, inX, true
	}
	return inX, inY, true
}

// touch gives a touch to iOS. A finger at a closed edge waits: when it is lifted there it was a tap, and that iOS gets where it was,
// at the upper edge it is the way to the top of a list. When it moves or rests, it begins further in.
func (d *demo) touch(ctx context.Context, f *first, m wire.Message) {
	switch m.Phase {
	case "down":
		*f = first{x: m.X, y: m.Y, since: time.Now()}
		if _, _, closed := d.furtherIn(f, m.X, m.Y); closed {
			f.waits = true
			time.AfterFunc(toHold, func() { d.hands.put(wire.Message{T: held, ID: m.ID}) })
			return
		}
	case "move":
		if !f.waits {
			break
		}
		if math.Abs(m.X-f.x) < slipX && math.Abs(m.Y-f.y) < slipY {
			return
		}
		d.begin(ctx, f, m.ID)
	case "up":
		if !f.waits {
			break
		}
		f.waits = false
		if !d.inApp() {
			return
		}
		d.finger(ctx, "down", m.ID, f.x, f.y)
		wait(ctx, betweenWays)
		m.X, m.Y = f.x, f.y
	}
	if f.kept {
		m.X, m.Y, f.kept = d.furtherIn(f, m.X, m.Y)
	}
	d.finger(ctx, m.Phase, m.ID, m.X, m.Y)
}

// rests is for a finger that still waits when a tap would be over. A timer of an earlier finger finds a later one too young.
func (d *demo) rests(ctx context.Context, f *first, id int) {
	if f.waits && time.Since(f.since) >= toHold {
		d.begin(ctx, f, id)
	}
}

func (d *demo) begin(ctx context.Context, f *first, id int) {
	f.waits, f.kept = false, true
	x, y, _ := d.furtherIn(f, f.x, f.y)
	d.finger(ctx, "down", id, x, y)
}

// onGlass is a finger that iOS has, and where.
type onGlass struct {
	down bool
	x, y float64
}

// finger gives a finger to iOS. A second one makes a new hand of both (screen.swift): for iOS the first one begins once more, where
// it is by then. It may have gone to a closed edge in the meantime, so it goes further in before.
func (d *demo) finger(ctx context.Context, phase string, id int, x, y float64) {
	other := &d.glass[1-id]
	switch {
	case phase == "up":
		d.glass = [2]onGlass{} // a hand is lifted as a whole
	case phase == "down" && !d.glass[id].down && other.down:
		if inX, inY, closed := d.furtherIn(&first{x: other.x, y: other.y}, other.x, other.y); closed {
			other.x, other.y = inX, inY
			d.fromOutside(ctx, "touch move %d %.5f %.5f", 1-id, inX, inY)
		}
		fallthrough
	default:
		if phase == "down" || d.glass[id].down {
			d.glass[id] = onGlass{true, x, y}
		}
	}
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
	for ends := 1; ; ends++ {
		err := d.readLandings(ctx)
		if ctx.Err() != nil {
			return
		}
		if ends <= 5 {
			d.log("iOS does not say any more where a touch gets to: %v", err)
		}
		wait(ctx, toAskAgain)
	}
}

// For so long nobody notices what stands over the app.
var toAskAgain = 5 * time.Second // another one in tests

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
	var last uncovered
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

// uncovered is the last window of iOS that got a touch, and when the app was brought back for it.
type uncovered struct {
	window string
	at     time.Time
}

// uncover brings the app back. When it was brought back a moment ago and the same window is still there, the sign goes between.
// Not for the home screen: every start of an app takes it away, and its window gets touches also while the app is in front.
// An app that is in front notices nothing of being brought there.
func (d *demo) uncover(window string, last uncovered) uncovered {
	since := toUncover * 5
	if window == last.window {
		since = time.Since(last.at)
	}
	if since < toUncover {
		return last
	}
	d.log("a touch got to %s of iOS and not to the app", window)
	if since < 5*toUncover && window != "SBHomeScreenWindow" {
		d.hands.put(wire.Message{T: "button", Name: "home"})
	} else {
		d.hands.put(wire.Message{T: back})
	}
	return uncovered{window, time.Now()}
}
