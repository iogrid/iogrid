package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// position is how he holds the phone and how the app lies.
type position struct{ held, app string }

// positions are all that there are for an app that may turn.
var positions = []position{{"portrait", "as-held"}, {"portrait", "landscape-right"}, {"portrait", "landscape-left"}, {"landscape", "portrait"}, {"landscape", "as-held"}}

func (p position) String() string {
	return fmt.Sprintf("he holds it in %s, the app lies %s", p.held, p.app)
}

// lies starts the app afresh and brings it into a position.
func (v *visitor) lies(p position) error {
	if err := v.fresh(); err != nil {
		return err
	}
	v.send(`{"t":"rotate","to":%q}`, p.held)
	time.Sleep(700 * time.Millisecond)
	v.ask(p.app)
	time.Sleep(2 * time.Second) // it turns
	if !v.clear("over-" + p.held + "-" + p.app) {
		return fmt.Errorf("%s: the app hears no touch", p)
	}
	return nil
}

// came: something of iOS stood over the app after this moment, or the app was away. It says so itself.
func (v *visitor) came(after time.Time) bool {
	return len(v.events(after, "covered")) > 0 || len(v.events(after, "away")) > 0
}

// arrives: the app gets a touch, wherever it says that it was.
func (v *visitor) arrives() bool {
	_, ok := v.hears(v.tap(0.5, 0.3), "down", 1500*time.Millisecond)
	return ok
}

// cancel and add are the two buttons of a question of iOS, on an iPhone 17 with iOS 26.
var cancel, add = [2]float64{0.316, 0.582}, [2]float64{0.684, 0.582}

// clear: the app hears a touch, so nothing of iOS lies over it. Not everything goes when the app starts afresh: a question of
// iOS stays until it is answered, and the glass that takes a colour from the screen until it has one.
func (v *visitor) clear(shot string) bool {
	for i := range 3 {
		if v.arrives() {
			return true
		}
		if i == 0 {
			v.shot(shot)
		}
		v.tap(cancel[0], cancel[1])
		time.Sleep(time.Second)
	}
	return v.arrives()
}

// windows writes down which window of iOS gets a touch, as the device reads it, but every one of them.
type windows struct {
	mu  sync.Mutex
	all []landed
}

type landed struct {
	at     time.Time
	window string
}

var toWindow = regexp.MustCompile(`to window: <([^:>]+)`)

func (v *visitor) windows() (*windows, func()) {
	w := &windows{}
	cmd := exec.Command("xcrun", "simctl", "spawn", "booted", "log", "stream", "--style", "ndjson", "--predicate",
		`process == "SpringBoard" AND subsystem == "com.apple.UIKit" AND category == "EventDispatch" AND eventMessage BEGINSWITH "Sending UIEvent type: 0; subtype: 0; to window:"`)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return w, func() {}
	}
	kept, err := os.Create(filepath.Join(v.folder, "windows.ndjson"))
	if err != nil {
		return w, func() { _ = cmd.Process.Kill() }
	}
	go func() {
		for lines := bufio.NewScanner(io.TeeReader(out, kept)); lines.Scan(); {
			if found := toWindow.FindStringSubmatch(lines.Text()); found != nil {
				w.mu.Lock()
				w.all = append(w.all, landed{time.Now(), found[1]})
				w.mu.Unlock()
			}
		}
	}()
	time.Sleep(2 * time.Second) // until it hears
	return w, func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		late := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		late.Stop()
		_ = kept.Close()
	}
}

func (w *windows) since(at time.Time) (names []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.all {
		if l.at.After(at) && !slices.Contains(names, l.window) {
			names = append(names, l.window)
		}
	}
	return names
}

// zones: from how far in iOS takes a finger for its own, at each side of the glass in each position. The fingers go to iOS as
// they are, without the device. From the inside to the edge, step by step, until something of iOS comes. Then two more from the
// last place that brought nothing, one of them slow: the strips of the demo will be as wide as that. When something came, the app
// starts afresh; when nothing came, it has to answer a touch.
func (v *visitor) zones() (any, error) {
	swipe, stop, err := v.hand()
	if err != nil {
		return nil, err
	}
	defer stop()
	seen, end := v.windows()
	defer end()
	const high, wide = 874.0, 402.0 // points of the glass
	type side struct {
		name  string
		along []float64
		steps []float64
		from  func(depth, along float64) (x, y float64)
	}
	few := []float64{30, 15, 1}
	top := func(d, a float64) (float64, float64) { return a, d / high }
	bottom := func(d, a float64) (float64, float64) { return a, 1 - d/high }
	left := func(d, a float64) (float64, float64) { return d / wide, a }
	right := func(d, a float64) (float64, float64) { return 1 - d/wide, a }
	upright := []side{{"top", []float64{0.2, 0.9}, []float64{75, 65, 60, 55, 50, 45, 40, 35, 30, 25, 20, 15, 10, 5, 1}, top}, {"bottom", []float64{0.3}, few, bottom},
		{"left side", []float64{0.4}, few, left}, {"right side", []float64{0.4}, few, right}}
	long := []float64{40, 35, 30, 25, 20, 15, 10, 5, 1}
	sideways := []side{{"left side", []float64{0.15, 0.85}, long, left}, {"right side", []float64{0.15, 0.85}, long, right},
		{"top", []float64{0.3}, few, top}, {"bottom", []float64{0.3}, few, bottom}}
	alarms, times := 0, 0 // the window of the home screen got a touch, and the app stood there
	const quick, slow = 16 * time.Millisecond, 80 * time.Millisecond
	// pull says what of iOS came after a finger from there, and starts the app afresh then.
	pull := func(p position, s side, along, depth float64, each time.Duration) (string, error) {
		at := time.Now()
		x, y := s.from(depth, along)
		swipe(x, y, 0.35+x*0.3, 0.35+y*0.3, each)
		time.Sleep(600 * time.Millisecond)
		names, came := seen.since(at), v.came(at)
		if slices.Contains(names, "SBHomeScreenWindow") {
			times++
			if !came {
				alarms++
			}
		}
		if !came && v.arrives() {
			return "", nil
		}
		v.shot(fmt.Sprintf("zone-%s-%s-%s-%.0f", p.held, p.app, strings.ReplaceAll(s.name, " ", "-"), along*100))
		return fmt.Sprintf("%s; the app says so: %v", strings.Join(names, " "), came), v.lies(p)
	}
	answers := map[string]any{}
	time.Sleep(3 * time.Second) // that second program needs a while
	for _, p := range positions {
		if err := v.lies(p); err != nil {
			return answers, err
		}
		v.shot("zone-" + p.held + "-" + p.app)
		var size []float64
		v.last("size", &size)
		sides := upright
		if len(size) == 2 && size[0] > size[1] {
			sides = sideways
		}
		var all []string
		for _, s := range sides {
			for _, along := range s.along {
				first, what := len(s.steps), "" // the first step from which iOS came, and what
				for i, depth := range s.steps {
					said, err := pull(p, s, along, depth, quick)
					if err != nil {
						return answers, err
					}
					if said != "" {
						first, what = i, said
						break
					}
				}
				for _, each := range []time.Duration{quick, slow, quick, slow} { // two for a step, and once more when one of them came
					if first == 0 || first == len(s.steps) {
						break
					}
					said, err := pull(p, s, along, s.steps[first-1], each)
					if err != nil {
						return answers, err
					}
					if said != "" {
						first, what = first-1, said+", not each time"
					}
				}
				line := fmt.Sprintf("%s at %.0f %%: nothing, not even from %.0f points", s.name, along*100, s.steps[len(s.steps)-1])
				switch {
				case first == 0:
					line = fmt.Sprintf("%s at %.0f %%: iOS already from %.0f points (%s)", s.name, along*100, s.steps[0], what)
				case first < len(s.steps):
					line = fmt.Sprintf("%s at %.0f %%: iOS from %.0f points (%s), nothing from %.0f", s.name, along*100, s.steps[first], what, s.steps[first-1])
				}
				all = append(all, line)
			}
		}
		answers[p.String()] = map[string]any{"size of the app": size, "sides": all}
		fmt.Fprintf(os.Stderr, "VERDICT: LOOK: iOS's zone, %s, size of the app %.0f: %s\n", p, size, strings.Join(all, "; "))
	}
	v.send(`{"t":"rotate","to":"portrait"}`)
	time.Sleep(2 * time.Second)
	fmt.Fprintf(os.Stderr, "VERDICT: LOOK: SBHomeScreenWindow got a touch after %d of those pulls, and after %d of them the app was in front all the time (a false alarm)\n", times, alarms)
	return answers, nil
}

// edges: through the device no finger from an edge brings something of iOS, in all positions that the app names.
func (v *visitor) edges() (any, error) {
	seen, end := v.windows()
	defer end()
	answers := map[string]any{}
	var wrong error
	all := positions
	if v.upright {
		all = []position{{"portrait", "portrait"}, {"landscape", "portrait"}}
	}
	from := []struct {
		name string
		at   [2]float64
	}{{"above", [2]float64{0.2, 0.001}}, {"above", [2]float64{0.93, 0.001}}, {"below", [2]float64{0.2, 0.999}}, {"below", [2]float64{0.93, 0.999}},
		{"left", [2]float64{0.001, 0.1}}, {"left", [2]float64{0.001, 0.9}}, {"right", [2]float64{0.999, 0.1}}, {"right", [2]float64{0.999, 0.9}}}
	for _, p := range all {
		if err := v.lies(p); err != nil {
			return answers, errors.Join(wrong, err)
		}
		shot := "edge-" + p.held + "-" + p.app
		v.shot(shot)
		var bad []string
		signs := 0
		for _, one := range from {
			at := time.Now()
			v.swipe(one.at[0], one.at[1], 0.3+one.at[0]*0.4, 0.3+one.at[1]*0.4, 0)
			time.Sleep(600 * time.Millisecond)
			if !v.came(at) && v.arrives() {
				continue
			}
			bad = append(bad, fmt.Sprintf("%s %v (%s)", one.name, one.at, strings.Join(seen.since(at), " ")))
			name := fmt.Sprintf("%s-%d", shot, len(bad))
			v.shot(name)
			if v.isSign(name) {
				signs++
			}
			if err := v.lies(p); err != nil {
				return answers, errors.Join(wrong, err)
			}
		}
		what := fmt.Sprintf("%s: %d pulls from its edges; something of iOS came after: %q; the sign: %d times (picture %s.png)", p, len(from), bad, signs, shot)
		answers[p.String()] = what
		v.verdict(len(bad) == 0, "%s", what)
		if len(bad) > 0 {
			wrong = errors.Join(wrong, errors.New(what))
		}
	}
	v.send(`{"t":"rotate","to":"portrait"}`)
	time.Sleep(2 * time.Second)
	return answers, wrong
}

// turnsInCode: the app names upright positions only and turns itself all the same. Then iOS may come from a long side, and the
// first touch has to take it away.
func (v *visitor) turnsInCode() (any, error) {
	answers := map[string]any{}
	var wrong error
	times := 0         // iOS came
	var last time.Time // when it did
	for _, p := range []position{{"portrait", "landscape-right"}, {"portrait", "landscape-left"}} {
		for _, at := range [][2]float64{{0.001, 0.15}, {0.001, 0.85}, {0.999, 0.15}, {0.999, 0.85}} {
			time.Sleep(time.Until(last.Add(16 * time.Second))) // sooner the sign would come first: it is not alone then
			if err := v.lies(p); err != nil {
				return answers, errors.Join(wrong, err)
			}
			from := time.Now()
			v.swipe(at[0], at[1], 0.3+at[0]*0.4, 0.3+at[1]*0.4, 0)
			time.Sleep(1200 * time.Millisecond)
			name := fmt.Sprintf("%s, a finger from %v", p, at)
			if !v.came(from) {
				answers[name] = "nothing of iOS"
				continue
			}
			times, last = times+1, time.Now()
			shot := fmt.Sprintf("code-%s-%.0f-%.0f", p.app, at[0], at[1]*100)
			v.shot(shot)
			touched := v.tap(0.5, 0.55)
			front, back := v.hears(from, "front", 10*time.Second)
			time.Sleep(700 * time.Millisecond)
			v.shot(shot + "-after")
			sign, answersIt := v.isSign(shot+"-after"), v.arrives()
			what := fmt.Sprintf("%s: iOS came; with one touch the app is back: %v, %.1f s after it (less than 0: while his finger still pulled); it answers: %v; the sign: %v (pictures %s.png, %s-after.png)",
				name, back, ms(front.time().Sub(touched))/1000, answersIt, sign, shot, shot)
			answers[name] = what
			right := back && answersIt && !sign
			v.verdict(right, "%s", what)
			if !right {
				wrong = errors.Join(wrong, errors.New(what))
			}
		}
	}
	if times == 0 {
		wrong = errors.Join(wrong, errors.New("NOT TRIED: iOS came after none of the fingers"))
	}
	v.verdict(wrong == nil, "an app that turns itself and does not name it: %d fingers from its long sides, iOS came after %d of them", len(answers), times)
	return answers, wrong
}

// honest: what an app has at its edges goes on working through the device.
func (v *visitor) honest() (any, error) {
	answers := map[string]any{}
	var wrong error
	for _, c := range []struct {
		name, way string
		does      func()
		hears     string
		right     func(raw json.RawMessage) bool
		look      bool // it may be lost where the long sides are closed
	}{
		{"a drawer that hears only a finger from the left edge", "drawers", func() { v.swipe(0.002, 0.5, 0.6, 0.5, 0) }, "drawer", is(`"left"`), !v.upright},
		{"a drawer that hears only a finger from the right edge", "drawers", func() { v.swipe(0.998, 0.5, 0.4, 0.5, 0) }, "drawer", is(`"right"`), !v.upright},
		{"a sheet that is pulled up by its handle, 32 points above the lower edge", "drawers", func() { v.swipe(0.5, 0.963, 0.5, 0.4, 0) }, "sheet-up", is(`true`), false},
		{"back to the page before, from the left edge", "pages", func() { v.swipe(0.005, 0.5, 0.85, 0.5, 0) }, "pages", is(`1`), false},
		{"a slider from its left end to its right one", "slider", func() { v.swipe(0.03, 0.525, 0.97, 0.525, 0) }, "slider", more(0.9), false},
		{"the last tab, in the lowest row", "tabs", func() { v.tap(0.84, 0.945) }, "tab", is(`3`), false},
		{"a map, dragged from the right edge", "map-edge", func() { v.swipe(0.998, 0.5, 0.3, 0.5, 0) }, "region", nil, false},
		{"a finger that rests at the left edge", "as-held", func() {
			v.touch("down", 0, 0.03, 0.5)
			time.Sleep(900 * time.Millisecond)
			v.touch("up", 0, 0.03, 0.5)
		}, "down", nil, false},
		{"a tap in the lowest points of the glass", "as-held", func() { v.tap(0.5, 0.992) }, "down", nil, false},
	} {
		if err := v.fresh(); err != nil {
			return answers, errors.Join(wrong, err)
		}
		shot := "honest-" + strings.ReplaceAll(strings.SplitN(c.name, ",", 2)[0], " ", "-")
		if !v.clear(shot + "-over") {
			wrong = errors.Join(wrong, fmt.Errorf("NOT TRIED: %s: something lies over the app", c.name))
			v.verdict(false, "NOT TRIED: %s: something lies over the app (picture %s-over.png)", c.name, shot)
			continue
		}
		at := time.Now()
		v.ask(c.way)
		if c.way != "as-held" {
			if _, ok := v.hears(at, "sheet", 6*time.Second); !ok {
				wrong = errors.Join(wrong, fmt.Errorf("the app does not show %s", c.way))
				continue
			}
		}
		time.Sleep(1200 * time.Millisecond)
		at = time.Now()
		c.does()
		e, heard := v.hears(at, c.hears, 2*time.Second)
		time.Sleep(500 * time.Millisecond)
		if all := v.events(at, c.hears); len(all) > 0 && c.hears == "slider" {
			e = all[len(all)-1]
		}
		right := heard && (c.right == nil || c.right(e.V)) && !v.came(at)
		v.shot(shot)
		what := fmt.Sprintf("%s: the app hears it: %v, %s; something of iOS: %v (picture %s.png)", c.name, right, e.V, v.came(at), shot)
		answers[c.name] = what
		if c.look {
			fmt.Fprintf(os.Stderr, "VERDICT: LOOK: the long sides are closed: %s\n", what)
			continue
		}
		v.verdict(right, "%s", what)
		if !right {
			wrong = errors.Join(wrong, errors.New(what))
		}
	}
	return answers, wrong
}

func is(want string) func(json.RawMessage) bool {
	return func(raw json.RawMessage) bool { return string(raw) == want }
}

func more(than float64) func(json.RawMessage) bool {
	return func(raw json.RawMessage) bool {
		var x float64
		return json.Unmarshal(raw, &x) == nil && x > than
	}
}

// upperEdge: a finger from there does in the app what it does on every iPhone.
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
func (v *visitor) hand() (swipe func(x, y, toX, toY float64, each time.Duration), stop func(), err error) {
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
	swipe = func(x, y, toX, toY float64, each time.Duration) {
		_, _ = fmt.Fprintf(in, "touch down 0 %f %f\n", x, y)
		const steps = 15
		for i := range steps {
			time.Sleep(each)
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
			swipe(c.x, 0.002, c.x, 0.7, 16*time.Millisecond)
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
