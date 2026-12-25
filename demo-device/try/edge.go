package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// upperEdge: no finger from there brings something of iOS, and yet it does in the app what it does on every iPhone.
func (v *visitor) upperEdge() (any, error) {
	answers := map[string]any{}
	var wrong error
	says := func(right bool, name, format string, args ...any) {
		what := fmt.Sprintf(format, args...)
		answers[name] = what
		v.verdict(right, "%s: %s", name, what)
		if !right {
			wrong = errors.Join(wrong, fmt.Errorf("%s: %s", name, what))
		}
	}
	// All four edges, however he holds the phone and however the app lies. On the upper one iOS has its messages on the left and
	// its switches on the right, so there are two places on each.
	edges := map[string][][2]float64{
		"above": {{0.2, 0.001}, {0.93, 0.001}, {0.2, 0.08}, {0.93, 0.08}}, "below": {{0.2, 0.999}, {0.93, 0.999}},
		"left": {{0.001, 0.1}, {0.001, 0.9}}, "right": {{0.999, 0.1}, {0.999, 0.9}},
	}
	held := "portrait"
	for _, c := range []struct{ held, app string }{
		{"portrait", "as-held"}, {"portrait", "landscape-right"}, {"portrait", "landscape-left"}, {"landscape", "portrait"}, {"landscape", "as-held"},
	} {
		if c.held != held {
			held = c.held
			v.send(`{"t":"rotate","to":%q}`, held)
			time.Sleep(time.Second)
		}
		v.ask(c.app)
		name := fmt.Sprintf("he holds it in %s, the app lies %s", c.held, c.app)
		time.Sleep(4 * time.Second) // it turns, and the device looks every two seconds
		shot := "pull-" + c.held + "-" + c.app
		v.shot(shot)
		var all, bad []string
		for _, edge := range []string{"above", "below", "left", "right"} {
			for _, at := range edges[edge] {
				v.swipe(at[0], at[1], 0.3+at[0]*0.4, 0.3+at[1]*0.4, 0)
				time.Sleep(600 * time.Millisecond)
				all = append(all, edge)
				if v.arrives() {
					continue
				}
				bad = append(bad, fmt.Sprintf("%s %v", edge, at))
				v.shot(fmt.Sprintf("%s-%s-%d", shot, edge, len(bad)))
				time.Sleep(4 * time.Second) // the device brings the app back
			}
		}
		says(len(bad) == 0, name, "%d pulls from its four edges; simctl calls it %s; something of iOS came after: %q (picture %s.png)", len(all), lies(), bad, shot)
	}
	v.send(`{"t":"rotate","to":"portrait"}`)
	time.Sleep(3 * time.Second)
	if err := v.fresh(); err != nil {
		return answers, errors.Join(wrong, err)
	}

	at := time.Now()
	v.ask("list")
	if _, ok := v.hears(at, "sheet", 5*time.Second); !ok {
		return answers, errors.Join(wrong, errors.New("the app has no list"))
	}
	time.Sleep(time.Second)
	offset := func() (y float64) {
		time.Sleep(2500 * time.Millisecond) // it rolls on
		if all := v.events(at, "offset"); len(all) > 0 {
			_ = json.Unmarshal(all[len(all)-1].V, &y)
		}
		return y
	}
	v.swipe(0.5, 0.8, 0.5, 0.3, 0)
	down := offset()
	touched := v.tap(0.3, 0.02)
	_, top := v.hears(touched, "top", 4*time.Second)
	says(down > 200 && top, "a tap on the clock", "a list at %.0f goes to its top: %v", down, top)
	v.swipe(0.5, 0.8, 0.5, 0.3, 0)
	down = offset()
	v.swipe(0.5, 0.005, 0.5, 0.5, 0)
	after := offset()
	says(down > 200 && after < down-100, "a list that is pulled from the upper edge", "from %.0f to %.0f", down, after)

	if err := v.fresh(); err != nil {
		return answers, errors.Join(wrong, err)
	}
	at = time.Now()
	v.ask("pages")
	if _, ok := v.hears(at, "sheet", 5*time.Second); !ok {
		return answers, errors.Join(wrong, errors.New("the app has no pages"))
	}
	time.Sleep(time.Second)
	at = time.Now()
	v.swipe(0.005, 0.5, 0.85, 0.5, 0)
	_, back := v.hears(at, "pages", 4*time.Second)
	v.shot("pages")
	says(back, "a finger from the left edge", "the app goes back one page: %v", back)

	if err := v.fresh(); err != nil {
		return answers, errors.Join(wrong, err)
	}
	for _, key := range []string{"escape", "tab", "arrow-up", "arrow-down", "arrow-left", "arrow-right", "delete", "enter"} {
		for range 3 {
			at = v.send(`{"t":"key","key":%q}`, key)
		}
	}
	_, away := v.hears(at, "away", 1500*time.Millisecond)
	_, err := v.places()
	says(!away && err == nil, "each key that he has, three times", "he leaves the app: %v, touches then: %v", away, err)
	return answers, wrong
}

// arrives: the app gets a touch, wherever it says that it was.
func (v *visitor) arrives() bool {
	_, ok := v.hears(v.tap(0.5, 0.55), "down", 1500*time.Millisecond)
	return ok
}

// lies is what simctl says of the position of the app.
func lies() string {
	out, err := exec.Command("xcrun", "simctl", "io", "booted", "enumerate").Output()
	if err != nil {
		return err.Error()
	}
	var all []string
	for line := range strings.Lines(string(out)) {
		if what, how, ok := strings.Cut(strings.TrimSpace(line), ": "); ok && (what == "UI Orientation" || what == "Screen Type") {
			all = append(all, how)
		}
	}
	return strings.Join(all, ", ")
}

// place: what an app hears when it asks where the phone is, and what a map shows that is told nothing.
func (v *visitor) place() (any, error) {
	command("xcrun", "simctl", "privacy", "booted", "grant", "location", probeID)()
	if err := v.fresh(); err != nil {
		return nil, err
	}
	answers := map[string]any{}
	asks := func(name string) (at []float64) {
		from := time.Now()
		v.ask("place")
		e, ok := v.hears(from, "place", 20*time.Second)
		if !ok {
			answers[name] = "no answer"
			return nil
		}
		answers[name] = e.V
		_ = json.Unmarshal(e.V, &at)
		return at
	}
	at := asks("the place that an app hears")
	right := len(at) == 2 && math.Abs(at[0]-37.334606) < 0.01 && math.Abs(at[1]+122.009102) < 0.01
	v.verdict(right, "an app asks where the phone is: %v (it should be 37.33, -122.01)", at)
	from := time.Now()
	v.ask("map")
	e, _ := v.hears(from, "map", 10*time.Second)
	time.Sleep(4 * time.Second)
	v.shot("map")
	answers["the middle of a map that is told nothing, and the time zone"] = e.V
	fmt.Fprintf(os.Stderr, "VERDICT: LOOK: the middle of a map that is told nothing, and the time zone: %s (picture map.png)\n", e.V)
	command("xcrun", "simctl", "location", "booted", "clear")()
	asks("the place that an app hears when nobody has made one up")
	fmt.Fprintf(os.Stderr, "VERDICT: LOOK: without a made-up place an app hears: %s\n", answers["the place that an app hears when nobody has made one up"])
	command("xcrun", "simctl", "location", "booted", "set", "37.334606,-122.009102")()
	if !right {
		return answers, fmt.Errorf("the phone says that it is at %v", at)
	}
	return answers, nil
}

// hand is a second program for the screen, whose fingers go to iOS as they are. So this trial can lay something over the
// app, which the visitor cannot.
func (v *visitor) hand() (swipe func(x, y, toX, toY float64), stop func(), err error) {
	raw, err := os.ReadFile(filepath.Join(v.reports, "closed.txt"))
	if err != nil {
		return nil, nil, err
	}
	first, _, _ := strings.Cut(string(raw), "\n")
	programs, _ := filepath.Glob(filepath.Join(os.TempDir(), "demo-*", "screen"))
	newest, made := "", time.Time{}
	for _, program := range programs {
		if about, err := os.Stat(program); err == nil && about.ModTime().After(made) {
			newest, made = program, about.ModTime()
		}
	}
	if newest == "" {
		return nil, nil, errors.New("the device has no program for the screen")
	}
	cmd := exec.Command(newest, strings.TrimPrefix(first, "phone "), "1744", "1", "300")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	swipe = func(x, y, toX, toY float64) {
		_, _ = fmt.Fprintf(in, "touch down 0 %f %f\n", x, y)
		const steps = 15
		for i := range steps {
			time.Sleep(16 * time.Millisecond)
			part := float64(i+1) / steps
			_, _ = fmt.Fprintf(in, "touch move 0 %f %f\n", x+(toX-x)*part, y+(toY-y)*part)
		}
		_, _ = fmt.Fprintf(in, "touch up 0 %f %f\n", toX, toY)
	}
	return swipe, func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }, nil
}

// overTheApp: the messages and the switches of iOS stand over the app all the same. The first touch takes them away.
func (v *visitor) overTheApp() (any, error) {
	swipe, stop, err := v.hand()
	if err != nil {
		return nil, err
	}
	defer stop()
	answers := map[string]any{}
	var wrong error
	for i, c := range []struct {
		name, shot string
		x          float64
	}{{"the messages of iOS", "over-messages", 0.2}, {"the switches of iOS", "over-switches", 0.93}} {
		if i > 0 {
			time.Sleep(16 * time.Second) // sooner the sign would come first
		}
		there := false
		var touched time.Time
		for range 8 { // that program needs a while too
			time.Sleep(3 * time.Second)
			swipe(c.x, 0.002, c.x, 0.7)
			time.Sleep(1500 * time.Millisecond)
			v.shot(c.shot)
			touched = v.tap(0.5, 0.97)
			if _, arrived := v.hears(touched, "down", 500*time.Millisecond); !arrived {
				there = true
				break
			}
		}
		front, back := v.hears(touched, "front", 15*time.Second)
		time.Sleep(1500 * time.Millisecond)
		v.shot(c.shot + "-after")
		_, err := v.places()
		took := ms(front.time().Sub(touched)) / 1000
		right := there && back && err == nil
		what := fmt.Sprintf("%s over the app: %v; one touch, and the app is back: %v, after %.1f s; touches then: %v (pictures %s.png, %s-after.png)", c.name, there, back, took, err, c.shot, c.shot)
		answers[c.name] = what
		v.verdict(right, "%s", what)
		if !right {
			wrong = errors.Join(wrong, errors.New(what))
			if err := v.fresh(); err != nil {
				return answers, errors.Join(wrong, err)
			}
		}
	}
	return answers, wrong
}
