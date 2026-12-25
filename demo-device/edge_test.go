package main

import (
	"encoding/json"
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

// With a finger that comes down from the upper edge iOS would lay its messages or its switches over the app.
func TestUpperEdge(t *testing.T) {
	w := shown(t)
	w.lies("Portrait")
	const turn, key = `{"t":"rotate","to":"landscape"}`, `{"t":"key","key":"tab"}`
	for _, c := range []struct {
		name string
		does []string
		want []string
	}{
		{"a tap on the clock", []string{finger("down", 0.25, 0.01), finger("move", 0.26, 0.02), finger("up", 0.26, 0.02)},
			[]string{"down 0 0.25000 0.01000", "up 0 0.25000 0.01000"}},
		{"a pull", []string{finger("down", 0.2, 0.002), finger("move", 0.2, 0.02), key, finger("move", 0.2, 0.5), key, finger("move", 0.2, 0.03), finger("up", 0.2, 0.01)},
			[]string{"down 0 0.20000 0.07500", "move 0 0.20000 0.07500", "move 0 0.20000 0.50000", "move 0 0.20000 0.07500", "up 0 0.20000 0.07500"}},
		{"along the edge", []string{finger("down", 0.2, 0.05), finger("move", 0.5, 0.05), finger("up", 0.5, 0.05)},
			[]string{"down 0 0.20000 0.07500", "move 0 0.50000 0.07500", "up 0 0.50000 0.07500"}},
		{"up into the strip", []string{finger("down", 0.2, 0.5), finger("move", 0.2, 0.01), finger("up", 0.2, 0.01)},
			[]string{"down 0 0.20000 0.50000", "move 0 0.20000 0.01000", "up 0 0.20000 0.01000"}},
		{"from the right", []string{finger("down", 0.99, 0.5), finger("move", 0.5, 0.5), finger("up", 0.5, 0.5)},
			[]string{"down 0 0.99000 0.50000", "move 0 0.50000 0.50000", "up 0 0.50000 0.50000"}},
		{"from the right of a phone on its side", []string{turn, finger("down", 0.99, 0.5), finger("move", 0.5, 0.5), finger("up", 0.5, 0.5)},
			[]string{"down 0 0.92500 0.50000", "move 0 0.50000 0.50000", "up 0 0.50000 0.50000"}},
	} {
		if got := w.glass(c.does...); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// glass is what the glass hears of what he does.
func (w *world) glass(does ...string) (got []string) {
	before := len(w.calls())
	w.send(append(does, `{"t":"key","key":"escape"}`)...)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		calls := w.calls()[before:]
		if !slices.Contains(calls, "key 41") && time.Now().Before(end) {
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

// lies turns the app, or says that nobody knows, and waits until the program has looked at it.
func (w *world) lies(how string) {
	w.t.Helper()
	file := filepath.Join(w.folder, "side")
	if how == "" {
		_ = os.Remove(file)
	} else {
		must(w.t, os.WriteFile(file, []byte(how), 0o600))
	}
	want := map[string]lie{"Portrait": upright, "Landscape Left": sideways, "Landscape Right": sideways}[how]
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		w.demo.mu.Lock()
		is := w.demo.lie
		w.demo.mu.Unlock()
		if is == want {
			return
		}
	}
	w.t.Errorf("nobody has seen that the app lies %q", how)
}

// The upper edge is where the app has it, whoever turned it: the visitor or the app itself.
func TestUpperEdgeOfATurnedApp(t *testing.T) {
	before := toLook
	toLook = 50 * time.Millisecond
	defer func() { toLook = before }()
	w := shown(t)
	from := map[string][2]float64{"above": {0.4, 0.01}, "below": {0.4, 0.99}, "left": {0.01, 0.4}, "right": {0.99, 0.4}}
	for _, c := range []struct {
		held, app string
		moved     map[string]string // where such a finger begins; all others begin where they are
	}{
		{"portrait", "Portrait", map[string]string{"above": "0.40000 0.07500"}},
		{"portrait", "Landscape Left", map[string]string{"left": "0.07500 0.40000", "right": "0.92500 0.40000"}},
		{"portrait", "Landscape Right", map[string]string{"left": "0.07500 0.40000", "right": "0.92500 0.40000"}},
		{"portrait", "", map[string]string{"above": "0.40000 0.07500"}},
		{"landscape", "Landscape Left", map[string]string{"above": "0.40000 0.07500", "below": "0.40000 0.92500"}},
		{"landscape", "Portrait", map[string]string{"right": "0.92500 0.40000"}},
		{"landscape", "", map[string]string{"above": "0.40000 0.07500", "right": "0.92500 0.40000"}},
	} {
		w.send(`{"t":"rotate","to":"` + c.held + `"}`)
		w.has("screen: turn " + c.held)
		w.lies(c.app)
		for edge, at := range from {
			want := fmt.Sprintf("%.5f %.5f", at[0], at[1])
			if moved := c.moved[edge]; moved != "" {
				want = moved
			}
			got := w.glass(finger("down", at[0], at[1]), finger("move", 0.5, 0.5), finger("up", 0.5, 0.5))
			if !slices.Equal(got, []string{"down 0 " + want, "move 0 0.50000 0.50000", "up 0 0.50000 0.50000"}) {
				t.Errorf("he holds it %s, the app lies %q, from %s: %q", c.held, c.app, edge, got)
			}
		}
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
	if n := strings.Count(w.log.String(), "simctl does not say how the app lies"); n != 1 {
		t.Errorf("said %d times that nobody knows", n)
	}
}

// Right after he has turned the phone nobody knows whether the app turned too. Then both edges count.
func TestUpperEdgeRightAfterATurn(t *testing.T) {
	before := toLook
	toLook = time.Hour // it looks once, at the begin
	defer func() { toLook = before }()
	w := newWorld(t)
	must(t, os.WriteFile(filepath.Join(w.folder, "side"), []byte("Portrait"), 0o600))
	w.connected()
	w.until("running", isState(running))
	w.until("a picture", isKeyFrame)
	w.lies("Portrait")
	w.send(`{"t":"rotate","to":"landscape"}`)
	got := w.glass(finger("down", 0.99, 0.01), finger("move", 0.5, 0.5), finger("up", 0.5, 0.5))
	if !slices.Equal(got, []string{"down 0 0.92500 0.07500", "move 0 0.50000 0.50000", "up 0 0.50000 0.50000"}) {
		t.Errorf("%q", got)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// A finger that waits in the strip when the app ends does not get to the home screen.
func TestUpperEdgeWithoutTheApp(t *testing.T) {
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
		line, err := json.Marshal(map[string]any{"eventMessage": "Sending UIEvent type: 0; subtype: 0; to window: <" + window + ": 0x105a0>; contextId: 0x7", "processID": 7})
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
	w.touched("SBStatusBarWindow", "SBMainSwitcherWindow", "SBAlertItemWindow", "_UISystemGestureWindow", "SBBannerWindow")
	time.Sleep(300 * time.Millisecond)
	if got := ways(); len(got) != 0 {
		t.Errorf("these belong to the app: %q", got)
	}
	w.touched("SBCoverSheetWindow", "SBCoverSheetWindow", "SBCoverSheetWindow")
	w.has(app)
	time.Sleep(300 * time.Millisecond)
	if got := ways(); !slices.Equal(got, []string{app}) {
		t.Errorf("after one finger: %q", got)
	}
	time.Sleep(toUncover)
	w.touched("SBControlCenterWindow", "SBControlCenterWindow")
	w.has(app, sign, app)
	time.Sleep(300 * time.Millisecond)
	if got := ways(); !slices.Equal(got, []string{app, sign, app}) {
		t.Errorf("after it did not help: %q", got)
	}
	time.Sleep(max(0, 5*toUncover-toRead))
	w.touched("SBHomeScreenWindow")
	w.has(app, sign, app, app)
	if got := ways(); !slices.Equal(got, []string{app, sign, app, app}) {
		t.Errorf("after a while: %q", got)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}
