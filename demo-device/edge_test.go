package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func shown(t *testing.T) *world {
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.until("a picture", isKeyFrame)
	return w
}

func finger(phase string, x, y float64) string {
	return fmt.Sprintf(`{"t":"touch","phase":"%s","x":%v,"y":%v,"id":0}`, phase, x, y)
}

// turned is when he has turned the phone and iOS knows.
func turned(w *world, to string) {
	before := len(w.calls())
	w.send(`{"t":"rotate","to":"` + to + `"}`)
	for end := time.Now().Add(10 * time.Second); !slices.Contains(w.calls()[before:], "screen: turn "+to) && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
}

// positions is the app's list of them, as plutil writes it.
func positions(device string, names ...string) string {
	list := "<key>UISupportedInterfaceOrientations" + device + "</key><array>"
	for _, name := range names {
		list += "<string>UIInterfaceOrientation" + name + "</string>"
	}
	return list + "</array>"
}

// With a finger from the upper edge of the app iOS would lay its messages or its switches over it. When the app names no
// position on its side, that is the top of the glass, which is on the right when he has turned the phone. All else is open.
func TestEdges(t *testing.T) {
	from := map[string][2]float64{"above": {0.4, 0.001}, "below": {0.4, 0.999}, "left": {0.001, 0.4}, "right": {0.999, 0.4}, "a corner": {0.999, 0.001},
		"the last place that is closed": {0.4, 0.068}, "the first one that is open": {0.4, 0.069},
		"the left side, low": {0.07, 0.8}, "beside it": {0.09, 0.8}, "the left side, high": {0.09, 0.1}, "beside that": {0.15, 0.1},
		"the left side, where it is still deep": {0.09, 0.2}, "the left side, where it is not any more": {0.09, 0.201},
		"the right side, low": {0.91, 0.9}, "beside that one": {0.85, 0.9}, "the right side, high": {0.94, 0.2}, "right beside it": {0.91, 0.2},
		"the right side, where it is deep already": {0.91, 0.8}, "the right side, where it is not yet": {0.91, 0.799},
		"the lower right corner": {0.94, 0.999}, "the upper right corner of his picture": {0.999, 0.1}}
	for _, app := range []struct {
		name, positions string
		in              map[string]map[string][2]float64 // where such a finger begins; all others begin where they are
	}{
		{"an upright app", positions("", "Portrait", "PortraitUpsideDown"), map[string]map[string][2]float64{
			"portrait": {"above": {0.4, 0.06865}, "a corner": {0.999, 0.06865}, "the last place that is closed": {0.4, 0.06865}},
			"landscape": {"right": {0.93135, 0.4}, "a corner": {0.93135, 0.001}, "the right side, high": {0.93135, 0.2}, "the lower right corner": {0.93135, 0.999},
				"the upper right corner of his picture": {0.93135, 0.1}},
		}},
		{"an app that may turn", positions("", "Portrait", "LandscapeLeft"), map[string]map[string][2]float64{
			"portrait": {"above": {0.4, 0.06865}, "a corner": {0.91294, 0.06865}, "the last place that is closed": {0.4, 0.06865}, "left": {0.08706, 0.4}, "right": {0.91294, 0.4},
				"the left side, low": {0.08706, 0.8}, "the left side, high": {0.14925, 0.1}, "the right side, low": {0.85075, 0.9}, "the right side, high": {0.91294, 0.2},
				"the left side, where it is still deep": {0.14925, 0.2}, "the right side, where it is deep already": {0.85075, 0.8},
				"the lower right corner": {0.85075, 0.999}, "the upper right corner of his picture": {0.91294, 0.1}},
			// His picture's upper side is the glass's left one, and its right end is the glass's top.
			"landscape": {"above": {0.4, 0.08706}, "below": {0.4, 0.91294}, "right": {0.93135, 0.4}, "a corner": {0.93135, 0.14925},
				"the last place that is closed": {0.4, 0.08706}, "the first one that is open": {0.4, 0.08706}, "the right side, high": {0.93135, 0.2},
				"the lower right corner": {0.93135, 0.91294}, "the upper right corner of his picture": {0.93135, 0.14925}},
		}},
	} {
		t.Run(app.name, func(t *testing.T) {
			t.Setenv("STAND_IN_INFO", app.positions)
			w := shown(t)
			for _, held := range []string{"portrait", "landscape", "portrait"} {
				turned(w, held)
				for name, at := range from {
					in, moved := app.in[held][name]
					if !moved {
						in = at
					}
					want := []string{fmt.Sprintf("down 0 %.5f %.5f", in[0], in[1]), "move 0 0.50000 0.50000", "up 0 0.50000 0.50000"}
					if got := w.glass(finger("down", at[0], at[1]), finger("move", 0.5, 0.5), finger("up", 0.5, 0.5)); !slices.Equal(got, want) {
						t.Errorf("he holds it %s, from %s: %q", held, name, got)
					}
				}
			}
			if err := w.end(); err != nil {
				t.Error(err)
			}
		})
	}
}

// When iOS refuses to turn, the top of the glass stays above, and so does the upper side of a still picture.
func TestEdgesWhenIOSDoesNotTurn(t *testing.T) {
	t.Setenv("STAND_IN_SCREEN", "upright")
	before := toTurn
	toTurn = 300 * time.Millisecond
	defer func() { toTurn = before }()
	w := shown(t)
	turned(w, "landscape")
	time.Sleep(toTurn)
	want := []string{"down 0 0.40000 0.06865", "move 0 0.50000 0.50000", "up 0 0.50000 0.50000"}
	if got := w.glass(finger("down", 0.4, 0.001), finger("move", 0.5, 0.5), finger("up", 0.5, 0.5)); !slices.Equal(got, want) {
		t.Errorf("from above: %q", got)
	}
	if picture, err := w.demo.shot(t.Context()); err != nil || picture.Rect.Dx() > picture.Rect.Dy() {
		t.Errorf("the still picture lies on its side (%v)", err)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// What the app says of its positions, and in doubt that it may turn.
func TestPositionsOfTheApp(t *testing.T) {
	const list, date = "<key>UISupportedInterfaceOrientations</key>", "<date>2026-12-25T00:00:00Z</date>"
	up, left := positions("", "Portrait"), positions("", "Portrait", "LandscapeLeft")
	for name, c := range map[string]struct {
		says string
		want bool
	}{
		"upright":                           {up, false},
		"upright, both ways":                {positions("", "Portrait", "PortraitUpsideDown"), false},
		"on its side too":                   {left, true},
		"on its side on an iPhone":          {up + positions("~iphone", "LandscapeRight"), true},
		"on its side, but not on an iPhone": {left + positions("~iphone", "Portrait"), false},
		"on its side on an iPad only":       {up + positions("~ipad", "LandscapeRight"), false},
		"nothing":                           {"", true},
		"for an iPad only":                  {positions("~ipad", "Portrait"), true},
		"an empty list":                     {positions(""), true},
		"an empty list for an iPhone":       {up + positions("~iphone"), true},
		"no list":                           {list + "<string>UIInterfaceOrientationPortrait</string>", true},
		"a date for an iPhone":              {up + "<key>UISupportedInterfaceOrientations~iphone</key>" + date, true},
		"a date in it":                      {list + "<array><string>UIInterfaceOrientationPortrait</string>" + date + "</array>", true},
		"a list in it":                      {list + "<array><array/></array>", true},
		"a name that nobody knows":          {positions("", "Portrait", "Diagonal"), true},
		"an Info.plist that cannot be read": {up + "<", true},
	} {
		t.Run(name, func(t *testing.T) {
			at := filepath.Join(standInsFor(t), "Shop.app")
			must(t, errors.Join(os.Mkdir(at, 0o700), os.WriteFile(filepath.Join(at, "Info.plist"), []byte("<plist><dict>"+c.says+"</dict></plist>"), 0o600)))
			if got := (&phone{app: at}).turnsItself(t.Context()); got != c.want {
				t.Errorf("%v", got)
			}
		})
	}
}

// How a finger at a closed edge gets to iOS.
func TestFingerAtAnEdge(t *testing.T) {
	w := shown(t)
	const key = `{"t":"key","key":"tab"}`
	for _, c := range []struct {
		name string
		does []string
		want []string
	}{
		{"a tap on the clock", []string{finger("down", 0.25, 0.01), finger("move", 0.26, 0.02), finger("up", 0.26, 0.02)},
			[]string{"down 0 0.25000 0.01000", "up 0 0.25000 0.01000"}},
		{"a tap in the lowest row", []string{finger("down", 0.9, 0.98), finger("up", 0.9, 0.98)},
			[]string{"down 0 0.90000 0.98000", "up 0 0.90000 0.98000"}},
		{"a pull", []string{finger("down", 0.2, 0.002), finger("move", 0.2, 0.02), key, finger("move", 0.2, 0.05), key, finger("move", 0.2, 0.5), key, finger("move", 0.2, 0.03), finger("up", 0.2, 0.01)},
			[]string{"down 0 0.20000 0.06865", "move 0 0.20000 0.06865", "move 0 0.20000 0.06865", "move 0 0.20000 0.50000", "move 0 0.20000 0.03000", "up 0 0.20000 0.01000"}},
		{"along the edge", []string{finger("down", 0.2, 0.05), finger("move", 0.5, 0.05), finger("up", 0.5, 0.05)},
			[]string{"down 0 0.20000 0.06865", "move 0 0.50000 0.06865", "up 0 0.50000 0.06865"}},
		{"down the left side", []string{finger("down", 0.01, 0.1), finger("move", 0.01, 0.6), key, finger("move", 0.1, 0.9), finger("up", 0.2, 0.9)},
			[]string{"down 0 0.14925 0.10000", "move 0 0.14925 0.60000", "move 0 0.14925 0.90000", "up 0 0.20000 0.90000"}},
		{"up the left side", []string{finger("down", 0.01, 0.8), finger("move", 0.01, 0.6), key, finger("move", 0.01, 0.1), finger("up", 0.01, 0.1)},
			[]string{"down 0 0.08706 0.80000", "move 0 0.08706 0.60000", "move 0 0.08706 0.10000", "up 0 0.08706 0.10000"}},
		{"from one edge to the other", []string{finger("down", 0.01, 0.5), finger("move", 0.5, 0.5), key, finger("move", 0.99, 0.5), finger("up", 0.99, 0.5)},
			[]string{"down 0 0.08706 0.50000", "move 0 0.50000 0.50000", "move 0 0.99000 0.50000", "up 0 0.99000 0.50000"}},
		{"to the edge", []string{finger("down", 0.2, 0.5), finger("move", 0.2, 0.01), finger("up", 0.2, 0.01)},
			[]string{"down 0 0.20000 0.50000", "move 0 0.20000 0.01000", "up 0 0.20000 0.01000"}},
	} {
		if got := w.glass(c.does...); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// A finger that rests at an edge is a key that is held or a long press. The timer of a tap before it does not count for it.
func TestFingerRestsAtAnEdge(t *testing.T) {
	before := toHold
	toHold = 700 * time.Millisecond
	defer func() { toHold = before }()
	w := shown(t)
	w.send(finger("down", 0.99, 0.6), finger("up", 0.99, 0.6))
	w.has("screen: touch up 0 0.99000 0.60000")
	time.Sleep(toHold / 2)
	from := time.Now()
	w.send(finger("down", 0.99, 0.6))
	w.has("screen: touch up 0 0.99000 0.60000", "screen: touch down 0 0.91294 0.60000")
	if took := time.Since(from); took < toHold {
		t.Errorf("after %v: that may still be a tap", took)
	}
	w.send(finger("up", 0.99, 0.6))
	w.has("screen: touch down 0 0.91294 0.60000", "screen: touch up 0 0.91294 0.60000")
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// glass is what the glass hears of what he does. The key goes to another program than the finger, so it can be there first.
func (w *world) glass(does ...string) (got []string) {
	before := len(w.calls())
	lifted := func(all []string, up string) (n int) {
		for _, one := range all {
			if strings.Contains(one, up) {
				n++
			}
		}
		return n
	}
	ups := lifted(does, `"up"`)
	w.send(append(does, `{"t":"key","key":"escape"}`)...)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		calls := w.calls()[before:]
		if (!slices.Contains(calls, "key 41") || lifted(calls, "screen: touch up ") < ups) && time.Now().Before(end) {
			continue
		}
		for _, call := range calls {
			if touch, ok := strings.CutPrefix(call, "screen: touch "); ok {
				got = append(got, touch)
			}
		}
		return got
	}
}

// A finger that waits in the strip when the app ends does not get to the home screen.
func TestEdgesWithoutTheApp(t *testing.T) {
	w := shown(t)
	w.send(finger("down", 0.25, 0.01), `{"t":"key","key":"tab"}`)
	w.has("key 43")
	w.demo.mu.Lock()
	pid := w.demo.pid
	w.demo.mu.Unlock()
	kill(t, pid)
	w.send(finger("up", 0.25, 0.01), `{"t":"restart"}`, `{"t":"key","key":"escape"}`)
	w.has("key 41")
	if slices.ContainsFunc(w.calls(), func(call string) bool { return strings.HasPrefix(call, "screen: touch") }) {
		t.Error("the home screen got the finger")
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// touched writes into the log of iOS that a window got a touch.
func (w *world) touched(windows ...string) {
	w.t.Helper()
	file, err := os.OpenFile(filepath.Join(w.folder, "log of iOS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	must(w.t, err)
	defer func() { must(w.t, file.Close()) }()
	for _, window := range windows {
		line, err := json.Marshal(map[string]any{"formatString": "Sending UIEvent type: %li; subtype: %li; to window: <%{public}s: %p>", "eventMessage": "Sending UIEvent type: 0; subtype: 0; to window: <" + window + ": 0x105a0>; contextId: 0x7", "processID": 7})
		must(w.t, err)
		_, err = fmt.Fprintf(file, "%s\n", line)
		must(w.t, err)
	}
}

// What stands over the app goes away with the first touch that it gets.
func TestSomethingOverTheApp(t *testing.T) {
	const app, sign = "xcrun simctl launch SEVENTEEN com.example.shop", "xcrun simctl launch SEVENTEEN " + safari
	before := toUncover
	toUncover = time.Second
	defer func() { toUncover = before }()
	w := shown(t)
	ways := func() (all []string) {
		for _, call := range w.calls() {
			if call == app || call == sign {
				all = append(all, call)
			}
		}
		return all[1:] // the first one is the proof, before he has the phone
	}
	w.has("xcrun simctl spawn SEVENTEEN log stream --style ndjson --predicate " + landing)
	w.touched("SBAlertItemWindow", "_UISystemGestureWindow", "SBTransientOverlayWindow", "SBAlertItemWindow")
	time.Sleep(300 * time.Millisecond)
	if got := ways(); len(got) != 0 {
		t.Errorf("these may stay: %q", got)
	}
	w.touched("SBCoverSheetWindow", "SBCoverSheetWindow", "SBCoverSheetWindow")
	w.has(app)
	time.Sleep(300 * time.Millisecond)
	if got := ways(); !slices.Equal(got, []string{app}) {
		t.Errorf("after one finger: %q", got)
	}
	time.Sleep(toUncover)
	w.touched("SBCoverSheetWindow", "SBCoverSheetWindow")
	w.has(app, sign, app)
	time.Sleep(300 * time.Millisecond)
	if got := ways(); !slices.Equal(got, []string{app, sign, app}) {
		t.Errorf("after it did not help: %q", got)
	}
	w.touched("SBControlCenterWindow")
	w.has(app, sign, app, app)
	w.touched("SBHomeScreenWindow")
	w.has(app, sign, app, app, app)
	time.Sleep(toUncover)
	w.touched("SBHomeScreenWindow")
	w.has(app, sign, app, app, app, app)
	time.Sleep(300 * time.Millisecond)
	if got := ways(); !slices.Equal(got, []string{app, sign, app, app, app, app}) {
		t.Errorf("another window, and the home screen twice: %q", got)
	}
	// One that nobody knows, and once more: the app comes, and never the sign.
	n := len(ways())
	w.touched("SBSomethingNewWindow", "SBSomethingNewWindow")
	time.Sleep(toUncover + 100*time.Millisecond)
	w.touched("SBSomethingNewWindow")
	time.Sleep(time.Second)
	if got := ways()[n:]; !slices.Equal(got, []string{app, app}) {
		t.Errorf("a window that nobody knows: %q", got)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// The log of iOS ends again and again. What comes over the app after that is seen all the same.
func TestLogThatEnds(t *testing.T) {
	const app, reads = "xcrun simctl launch SEVENTEEN com.example.shop", "xcrun simctl spawn SEVENTEEN log stream"
	before := toAskAgain
	toAskAgain = time.Millisecond
	defer func() { toAskAgain = before }()
	w := shown(t)
	file := filepath.Join(w.folder, "log of iOS")
	must(t, os.WriteFile(file, []byte("the end\n"), 0o600))
	for end := time.Now().Add(20 * time.Second); strings.Count(strings.Join(w.calls(), "\n"), reads) < 8; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("nobody asks iOS any more")
		}
	}
	must(t, os.WriteFile(file, nil, 0o600))
	n := len(w.calls())
	time.Sleep(300 * time.Millisecond)
	w.touched("SBControlCenterWindow")
	for end := time.Now().Add(10 * time.Second); !slices.Contains(w.calls()[n:], app); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the switches of iOS stay over the app")
		}
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
	if n := strings.Count(w.log.String(), "iOS does not say any more"); n != 5 {
		t.Errorf("said %d times", n)
	}
}

// The demo has messages of its own in the queue of the visitor's. From outside they are none.
func TestOurOwnMessagesFromOutside(t *testing.T) {
	w := shown(t)
	n := len(w.calls())
	w.send(`{"t":"held","id":7}`, `{"t":"held","id":-1}`, `{"t":"back"}`, `{"t":"key","key":"escape"}`)
	w.has("key 41")
	if slices.ContainsFunc(w.calls()[n:], func(call string) bool { return strings.HasPrefix(call, "xcrun simctl launch") }) {
		t.Error("the app was started for it")
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
	if n := strings.Count(w.log.String(), "a message that is none"); n != 3 {
		t.Errorf("said %d times", n)
	}
}

// For iOS both fingers of a hand begin when the second one comes down. The first one may be at a closed edge by then: from there a
// pull would bring the messages or the switches of iOS.
func TestSecondFingerWhileTheFirstIsAtAnEdge(t *testing.T) {
	w := shown(t)
	second := func(phase string, x, y float64) string {
		return strings.Replace(finger(phase, x, y), `"id":0`, `"id":1`, 1)
	}
	const key = `{"t":"key","key":"tab"}`
	for _, c := range []struct {
		name string
		does []string
		want []string
	}{
		// On its way back it is still at the edge for a while, and iOS must not hear of that.
		{"the first one is at the edge", []string{finger("down", 0.4, 0.5), finger("move", 0.4, 0.01), second("down", 0.6, 0.5), finger("move", 0.4, 0.05), second("move", 0.6, 0.6), key, finger("move", 0.45, 0.06), key,
			finger("move", 0.4, 0.5), key, second("move", 0.6, 0.9), finger("up", 0.4, 0.5)},
			[]string{"down 0 0.40000 0.50000", "move 0 0.40000 0.01000", "move 0 0.40000 0.06865", "down 1 0.60000 0.50000", "move 0 0.40000 0.06865", "move 1 0.60000 0.60000", "move 0 0.45000 0.06865",
				"move 0 0.40000 0.50000", "move 1 0.60000 0.90000", "up 0 0.40000 0.50000"}},
		{"the second one rests at the edge, and the first one is there", []string{second("down", 0.4, 0.5), second("move", 0.4, 0.02), finger("down", 0.6, 0.01), finger("move", 0.6, 0.5), second("up", 0.4, 0.02)},
			[]string{"down 1 0.40000 0.50000", "move 1 0.40000 0.02000", "move 1 0.40000 0.06865", "down 0 0.60000 0.14874", "move 0 0.60000 0.50000", "up 1 0.40000 0.06865"}},
		// The half of the switches: there iOS takes a hand from deeper.
		{"the first one is at the edge on the right", []string{finger("down", 0.8, 0.5), finger("move", 0.8, 0.01), second("down", 0.6, 0.5), finger("move", 0.8, 0.1), key, finger("move", 0.8, 0.5), finger("up", 0.8, 0.5)},
			[]string{"down 0 0.80000 0.50000", "move 0 0.80000 0.01000", "move 0 0.80000 0.14874", "down 1 0.60000 0.50000", "move 0 0.80000 0.14874", "move 0 0.80000 0.50000", "up 0 0.80000 0.50000"}},
		{"the first one waits there when the second one comes", []string{finger("down", 0.8, 0.01), second("down", 0.6, 0.5), finger("move", 0.8, 0.05), finger("up", 0.8, 0.5)},
			[]string{"down 1 0.60000 0.50000", "down 0 0.80000 0.14874", "move 0 0.80000 0.14874", "up 0 0.80000 0.50000"}},
		{"the second one comes there", []string{finger("down", 0.4, 0.5), second("down", 0.8, 0.1), second("move", 0.8, 0.5), second("up", 0.8, 0.5)},
			[]string{"down 0 0.40000 0.50000", "down 1 0.80000 0.14874", "move 1 0.80000 0.50000", "up 1 0.80000 0.50000"}},
		{"one finger alone begins there", []string{finger("down", 0.8, 0.1), finger("move", 0.8, 0.5), finger("up", 0.8, 0.5)},
			[]string{"down 0 0.80000 0.10000", "move 0 0.80000 0.50000", "up 0 0.80000 0.50000"}},
		{"the first one is not at an edge", []string{finger("down", 0.4, 0.5), second("down", 0.6, 0.5), finger("up", 0.4, 0.5)},
			[]string{"down 0 0.40000 0.50000", "down 1 0.60000 0.50000", "up 0 0.40000 0.50000"}},
		{"it was lifted before", []string{finger("down", 0.4, 0.5), finger("move", 0.4, 0.01), finger("up", 0.4, 0.01), second("down", 0.6, 0.5), second("up", 0.6, 0.5)},
			[]string{"down 0 0.40000 0.50000", "move 0 0.40000 0.01000", "up 0 0.40000 0.01000", "down 1 0.60000 0.50000", "up 1 0.60000 0.50000"}},
	} {
		if got := w.glass(c.does...); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	turned(w, "landscape") // the glass's top is on the right of his picture then, and its right half is the lower one
	for y, in := range map[float64]float64{0.2: 0.93135, 0.8: 0.85126} {
		want := []string{"down 0 0.50000 0.50000", fmt.Sprintf("move 0 0.99000 %.5f", y), fmt.Sprintf("move 0 %.5f %.5f", in, y), "down 1 0.40000 0.50000", "up 0 0.50000 0.50000"}
		if got := w.glass(finger("down", 0.5, 0.5), finger("move", 0.99, y), second("down", 0.4, 0.5), finger("up", 0.5, 0.5)); !slices.Equal(got, want) {
			t.Errorf("he has turned the phone, the first one is at %v: %q", y, got)
		}
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}
