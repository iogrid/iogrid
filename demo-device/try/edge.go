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

// windows writes down which window of iOS gets a touch, as the device reads it, but every one of them, and takes a picture when
// a window gets its first one since the last mark.
type windows struct {
	mu    sync.Mutex
	all   []landed
	known map[string]bool // since the mark
	shots []string
	notes *os.File
}

type landed struct {
	at     time.Time
	window string
}

var toWindow = regexp.MustCompile(`to window: <([^:>]+)`)

func (v *visitor) windows(part string) (*windows, func()) {
	w := &windows{known: map[string]bool{}}
	var pictures sync.WaitGroup
	w.notes, _ = os.Create(filepath.Join(v.folder, "pulls-"+part+".txt"))
	cmd := exec.Command("xcrun", "simctl", "spawn", "booted", "log", "stream", "--style", "ndjson", "--predicate",
		`process == "SpringBoard" AND subsystem == "com.apple.UIKit" AND category == "EventDispatch" AND eventMessage BEGINSWITH "Sending UIEvent type: 0; subtype: 0; to window:"`)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return w, func() {}
	}
	kept, err := os.Create(filepath.Join(v.folder, "windows-"+part+".ndjson"))
	if err != nil {
		return w, func() { _ = cmd.Process.Kill() }
	}
	go func() {
		for lines := bufio.NewScanner(io.TeeReader(out, kept)); lines.Scan(); {
			var line struct {
				Message string `json:"eventMessage"` // its pattern stands in the line too, with no name in it
			}
			if json.Unmarshal(lines.Bytes(), &line) != nil {
				continue
			}
			if found := toWindow.FindStringSubmatch(line.Message); found != nil {
				w.mu.Lock()
				w.all = append(w.all, landed{time.Now(), found[1]})
				isNew := !w.known[found[1]]
				w.known[found[1]] = true
				shot := fmt.Sprintf("window-%s-%d-%s", part, len(w.shots)+1, found[1])
				if isNew = isNew && found[1] != gestures; isNew {
					w.shots = append(w.shots, shot+".png")
				}
				w.mu.Unlock()
				if isNew {
					pictures.Go(func() { v.shot(shot) })
				}
			}
		}
	}()
	time.Sleep(2 * time.Second) // until it hears
	return w, func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		late := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		late.Stop()
		pictures.Wait()
		_ = kept.Close()
		_ = w.notes.Close()
		w.mu.Lock()
		defer w.mu.Unlock()
		times := map[string]int{}
		for _, l := range w.all {
			times[l.window]++
		}
		fmt.Fprintf(os.Stderr, "VERDICT: LOOK: %s: every window of iOS that got a touch, and how many events: %v, pictures %v\n", part, times, w.shots)
	}
}

// gestures is the window that hears each touch beside the one that gets it. It shows nothing.
const gestures = "_UISystemGestureWindow"

// mark: from now on each window counts as new.
func (w *windows) mark() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.known = map[string]bool{}
}

// note is a line for whoever compares the pulls with the log of iOS.
func (w *windows) note(format string, args ...any) {
	if w.notes != nil {
		_, _ = fmt.Fprintf(w.notes, time.Now().UTC().Format("15:04:05.000")+" "+format+"\n", args...)
	}
}

// since says which windows got a touch. Each touch goes to that of the gestures too, so it says nothing.
func (w *windows) since(at time.Time) (names []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.all {
		if l.at.After(at) && l.window != gestures && !slices.Contains(names, l.window) {
			names = append(names, l.window)
		}
	}
	return names
}

// lying is how the app lies on the glass, however he holds the phone.
func (p position) lying() string {
	switch {
	case p.app != "as-held":
		return p.app
	case p.held == "landscape":
		return "landscape-left"
	}
	return "portrait"
}

// wide and high are the points of the glass of an iPhone 17.
const wide, high = 402.0, 874.0

// onGlass is a place as the app sees it, so many points below its upper edge and from its right end, as a part of the glass.
func onGlass(lying string, below, fromRight float64) (x, y float64) {
	switch lying {
	case "landscape-right": // its upper edge is the glass's right side, and its right end is the glass's bottom
		return 1 - below/wide, 1 - fromRight/high
	case "landscape-left":
		return below / wide, fromRight / high
	}
	return 1 - fromRight/wide, below / high
}

// inPicture is that place in the visitor's picture.
func (p position) inPicture(x, y float64) [2]float64 {
	if p.held == "landscape" {
		return [2]float64{1 - y, x}
	}
	return [2]float64{x, y}
}

// zones: from how far below the app's upper edge iOS takes a finger for its own, and how far from the app's right end that is
// deep. The fingers go to iOS as they are, without the device. From where nothing comes, step by step, until something of iOS
// does. Then two more from the last place that brought nothing, one of them slow and towards the middle: the strips of the demo
// will be as wide as that. When something came, the app starts afresh; when nothing came, it has to answer a touch.
func (v *visitor) zones() (any, error) {
	swipe, stop, err := v.hand()
	if err != nil {
		return nil, err
	}
	defer stop()
	seen, end := v.windows("zones")
	defer end()
	const quick, slow = 16 * time.Millisecond, 80 * time.Millisecond
	var named time.Time // when a touch last went to something of iOS
	var wrong error
	// pull says what of iOS came after a finger from there, and starts the app afresh then.
	pull := func(p position, below, fromRight float64, each time.Duration) (string, error) {
		aside := 60.0
		if p.lying() == "portrait" && fromRight > wide/2 || fromRight > high/2 {
			aside = -aside
		}
		if each == slow {
			aside *= 3
		}
		at := time.Now()
		x, y := onGlass(p.lying(), below, fromRight)
		toX, toY := onGlass(p.lying(), below+200, fromRight+aside)
		swipe(x, y, toX, toY, each)
		time.Sleep(600 * time.Millisecond)
		came := v.came(at)
		seen.note("%s: %.0f points below its edge, %.0f from its right end, %v a step: something came: %v, windows: %q", p, below, fromRight, each, came, seen.since(at))
		if !came && v.arrives() {
			return "", nil
		}
		v.shot(fmt.Sprintf("zone-%s-%s-%.0f-%.0f", p.held, p.app, below, fromRight))
		what := "see its picture"
		if time.Since(named) > 17*time.Second { // sooner the sign would come: that is another part
			named = v.tap(0.5, 0.5)
			_, back := v.hears(named, "front", 8*time.Second)
			what = fmt.Sprintf("%s, one touch, and the app is back: %v", strings.Join(seen.since(named), " "), back)
			if !back {
				wrong = errors.Join(wrong, fmt.Errorf("%s: %s", p, what))
			}
		}
		return what, v.lies(p)
	}
	// ray goes from the first of its steps to the last one.
	ray := func(p position, steps []float64, from func(step float64) (below, fromRight float64)) (string, error) {
		first, what := len(steps), ""
		for i, step := range steps {
			below, fromRight := from(step)
			said, err := pull(p, below, fromRight, quick)
			if err != nil {
				return "", err
			}
			if said != "" {
				first, what = i, said
				break
			}
		}
		for _, each := range []time.Duration{quick, slow, quick, slow} { // two for a step, and once more when one of them came
			if first == 0 || first == len(steps) {
				break
			}
			below, fromRight := from(steps[first-1])
			said, err := pull(p, below, fromRight, each)
			if err != nil {
				return "", err
			}
			if said != "" {
				first, what = first-1, what+", not each time"
			}
		}
		switch first {
		case 0:
			return fmt.Sprintf("iOS already from %.0f points (%s)", steps[0], what), nil
		case len(steps):
			return fmt.Sprintf("nothing, not even from %.0f points", steps[len(steps)-1]), nil
		}
		return fmt.Sprintf("iOS from %.0f points (%s), nothing from %.0f", steps[first], what, steps[first-1]), nil
	}
	answers := map[string]any{}
	time.Sleep(3 * time.Second) // that second program needs a while
	depths := []float64{120, 100, 85, 75, 70, 65, 60, 55, 50, 45, 40, 35, 30, 25, 20, 10, 1}
	for _, one := range []struct {
		p         position
		fromRight []float64 // where along the app's upper edge its depth is measured
	}{
		// First the two in which 11c had a pull that iOS took.
		{position{"portrait", "landscape-right"}, []float64{1, 40, 131, 437}},
		{position{"landscape", "as-held"}, []float64{1, 131}},
		{position{"portrait", "as-held"}, []float64{1}},
	} {
		if err := v.lies(one.p); err != nil {
			return answers, errors.Join(wrong, err)
		}
		var all []string
		for _, fromRight := range one.fromRight {
			said, err := ray(one.p, depths, func(step float64) (float64, float64) { return step, fromRight })
			if err != nil {
				return answers, errors.Join(wrong, err)
			}
			all = append(all, fmt.Sprintf("%.0f points from its right end, below its upper edge: %s", fromRight, said))
		}
		if one.p.lying() != "portrait" { // there the whole upper edge is closed that deep
			said, err := ray(one.p, []float64{743, 640, 540, 480, 437, 400, 360, 320, 280, 240, 200, 160, 131}, func(step float64) (float64, float64) { return 35, step })
			if err != nil {
				return answers, errors.Join(wrong, err)
			}
			all = append(all, "35 points below its upper edge, from its right end: "+said)
		}
		answers[one.p.String()] = all
		fmt.Fprintf(os.Stderr, "VERDICT: LOOK: iOS's zone, %s: %s\n", one.p, strings.Join(all, "; "))
	}
	v.send(`{"t":"rotate","to":"portrait"}`)
	time.Sleep(2 * time.Second)
	v.verdict(wrong == nil, "what came over the app in the zones goes away with one touch")
	return answers, wrong
}

// two is how somebody pulls with two fingers.
type two struct {
	fromRight float64 // where the first one is, as a part of the app's upper edge
	below     float64 // points: so near to the edge it is when the second one comes; 0: at the edge
	close     bool    // its first move comes at once after the second finger
}

// withTwo pulls with two fingers. The first one goes from the middle towards the app's upper edge, the second one comes down in the
// middle, and both go down. For iOS the first one begins anew when the second one comes, so there it begins near the edge.
func withTwo(touch func(phase string, id int, x, y float64), p position, picture func(x, y float64) [2]float64, how two) {
	deep, long := float64(high), float64(wide)
	if p.lying() != "portrait" {
		deep, long = long, deep
	}
	do := func(phase string, id int, below, fromRight float64) {
		at := picture(onGlass(p.lying(), max(1, below*deep), fromRight*long))
		touch(phase, id, at[0], at[1])
	}
	const steps, each = 15, 8 * time.Millisecond
	near := how.below / deep
	do("down", 0, 0.5, how.fromRight)
	for i := range steps {
		time.Sleep(each)
		do("move", 0, 0.5+(near-0.5)*float64(i+1)/steps, how.fromRight)
	}
	time.Sleep(100 * time.Millisecond)
	do("down", 1, 0.5, 0.4)
	for i := range steps {
		if !how.close || i > 0 {
			time.Sleep(each)
		}
		part := float64(i+1) / steps
		do("move", 0, near+(0.8-near)*part, how.fromRight)
		time.Sleep(each)
		do("move", 1, 0.5+0.3*part, 0.4)
	}
	time.Sleep(each)
	do("up", 0, 0.8, how.fromRight)
	do("up", 1, 0.8, 0.4)
}

// takesTwo says whether iOS takes such a pull when it gets it as it is, without the device. Only then it is a proof that nothing
// comes through the device.
func (v *visitor) takesTwo(p position, seen *windows, fromRight float64) (string, error) {
	say, stop, err := v.past()
	if err != nil {
		return "", err
	}
	defer stop()
	time.Sleep(3 * time.Second) // that second program needs a while
	at := time.Now()
	withTwo(func(phase string, id int, x, y float64) { say("touch %s %d %f %f", phase, id, x, y) }, p, func(x, y float64) [2]float64 { return [2]float64{x, y} }, two{fromRight: fromRight})
	time.Sleep(600 * time.Millisecond)
	came := v.came(at)
	name := fmt.Sprintf("two-past-the-device-%.0f", 100*fromRight)
	v.shot(name)
	return fmt.Sprintf("%.0f of 100 from the right end: something came: %v, windows: %q (picture %s.png)", 100*fromRight, came, seen.since(at), name), v.lies(p)
}

// edges: through the device no finger from an edge brings something of iOS, in all positions that the app names. EDGES names
// the ones to try, in this order, "portrait/landscape-right landscape/as-held".
func (v *visitor) edges() (any, error) {
	seen, end := v.windows("edges")
	defer end()
	answers := map[string]any{}
	var wrong error
	all := positions
	if v.upright {
		all = []position{{"portrait", "portrait"}, {"landscape", "portrait"}}
	}
	if only := strings.Fields(os.Getenv("EDGES")); len(only) > 0 {
		place := func(p position) int { return slices.Index(only, p.held+"/"+p.app) }
		all = slices.DeleteFunc(slices.Clone(all), func(p position) bool { return place(p) < 0 })
		slices.SortFunc(all, func(a, b position) int { return place(a) - place(b) })
	}
	type start struct {
		name string
		at   [2]float64 // in his picture
	}
	from := []start{{"above", [2]float64{0.2, 0.001}}, {"above", [2]float64{0.93, 0.001}}, {"below", [2]float64{0.2, 0.999}}, {"below", [2]float64{0.93, 0.999}},
		{"left", [2]float64{0.001, 0.1}}, {"left", [2]float64{0.001, 0.9}}, {"right", [2]float64{0.999, 0.1}}, {"right", [2]float64{0.999, 0.9}}}
	for _, p := range all {
		if err := v.lies(p); err != nil {
			return answers, errors.Join(wrong, err)
		}
		shot := "edge-" + p.held + "-" + p.app
		v.shot(shot)
		var bad []string
		signs := 0
		starts := slices.Clone(from)
		// 37 points from a long side is right behind the strip where it is thin, 52 in it where iOS's switches are, 62 right behind it
		// there; and 61 from the top.
		for _, glass := range [][2]float64{{0.092, 0.01}, {0.13, 0.15}, {0.154, 0.15}, {0.092, 0.205}, {0.092, 0.55}, {0.092, 0.99},
			{0.908, 0.01}, {0.908, 0.45}, {0.908, 0.795}, {0.846, 0.85}, {0.87, 0.85}, {0.908, 0.99}, {0.9, 0.07}} {
			starts = append(starts, start{fmt.Sprintf("glass %v", glass), p.inPicture(glass[0], glass[1])})
		}
		for _, one := range starts {
			at := time.Now()
			v.swipe(one.at[0], one.at[1], 0.3+one.at[0]*0.4, 0.3+one.at[1]*0.4, 0)
			time.Sleep(600 * time.Millisecond)
			came := v.came(at)
			seen.note("%s: %s %.3f: something came: %v, windows: %q", p, one.name, one.at, came, seen.since(at))
			if !came && v.arrives() {
				continue
			}
			bad = append(bad, fmt.Sprintf("%s %.3f", one.name, one.at))
			name := fmt.Sprintf("%s-%d", shot, len(bad))
			v.shot(name)
			if v.isSign(name) {
				signs++
			}
			if err := v.lies(p); err != nil {
				return answers, errors.Join(wrong, err)
			}
		}
		// And with two fingers: where its messages are, and where its switches.
		both := []float64{0.7, 0.07}
		for _, fromRight := range both {
			at := time.Now()
			withTwo(func(phase string, id int, x, y float64) { v.touch(phase, id, x, y) }, p, p.inPicture, two{fromRight: fromRight})
			time.Sleep(600 * time.Millisecond)
			came := v.came(at)
			seen.note("%s: two fingers, %.2f from its right end: something came: %v, windows: %q", p, fromRight, came, seen.since(at))
			if !came && v.arrives() {
				continue
			}
			bad = append(bad, fmt.Sprintf("two fingers, %.2f from its right end", fromRight))
			v.shot(fmt.Sprintf("%s-%d", shot, len(bad)))
			if err := v.lies(p); err != nil {
				return answers, errors.Join(wrong, err)
			}
		}
		if p.held == "portrait" && p.lying() == "portrait" {
			for _, fromRight := range both {
				said, err := v.takesTwo(p, seen, fromRight)
				if err != nil {
					return answers, errors.Join(wrong, err)
				}
				fmt.Fprintf(os.Stderr, "VERDICT: LOOK: two fingers past the device, the first one at the edge when the second one comes, %s\n", said)
			}
		}
		what := fmt.Sprintf("%s: %d pulls from its edges, two of them with two fingers; something of iOS came after: %q; the sign: %d times (picture %s.png)", p, len(starts)+len(both), bad, signs, shot)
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

// turnsInCode: the app names upright positions only and turns itself all the same. Then iOS may come from a long side: from the one
// that is the app's upper edge its messages and switches, from the one that is its lower edge the home screen, for a finger there
// says that it came in over the edge. The first touch has to take it away. In an app that names them those sides are closed.
func (v *visitor) turnsInCode() (any, error) {
	seen, end := v.windows("code")
	defer end()
	answers := map[string]any{}
	var wrong error
	times := 0         // iOS came
	var last time.Time // when it did
	for _, p := range []position{{"portrait", "landscape-right"}, {"portrait", "landscape-left"}} {
		all := map[string][]string{}
		logged := map[string]bool{}
		upper, lower := 0.001, 0.999
		if p.app == "landscape-right" {
			upper, lower = lower, upper
		}
		for _, one := range []struct {
			x, y  float64
			rests time.Duration // before it is lifted: so somebody gets the row of the open apps on an iPhone
		}{{lower, 0.5, 0}, {lower, 0.5, 700 * time.Millisecond}, {lower, 0.15, 0}, {lower, 0.85, 0}, {upper, 0.15, 0}, {upper, 0.85, 0}} {
			at, edge, held := [2]float64{one.x, one.y}, "lower", ""
			if one.x == upper {
				edge = "upper"
				time.Sleep(time.Until(last.Add(16 * time.Second))) // sooner the sign would come first: it is not alone then
			}
			if one.rests > 0 {
				held = ", held at its end"
			}
			if err := v.lies(p); err != nil {
				return answers, errors.Join(wrong, err)
			}
			seen.mark()
			from := time.Now()
			toX, toY := 0.3+at[0]*0.4, 0.3+at[1]*0.4
			if at[1] == 0.5 { // far and straight, as somebody goes to the home screen
				toX, toY = 0.8-at[0]*0.6, 0.5
			}
			v.swipe(at[0], at[1], toX, toY, one.rests)
			time.Sleep(1200 * time.Millisecond)
			name := fmt.Sprintf("%s, a finger from %v, its %s edge%s", p, at, edge, held)
			gone := len(v.events(from, "away")) > 0
			came := v.came(from)
			seen.note("%s: something came: %v, the app was away: %v, windows: %q", name, came, gone, seen.since(from))
			if !came {
				answers[name] = "nothing of iOS"
				all[edge] = append(all[edge], fmt.Sprintf("%v%s: nothing", at, held))
				v.shot(fmt.Sprintf("code-%s-%s-%.0f%s-nothing", p.app, edge, at[1]*100, strings.ReplaceAll(strings.TrimPrefix(held, ","), " ", "-")))
				continue
			}
			times, last = times+1, time.Now()
			shot := fmt.Sprintf("code-%s-%s-%.0f%s", p.app, edge, at[1]*100, strings.ReplaceAll(strings.TrimPrefix(held, ","), " ", "-"))
			v.shot(shot)
			shown, before := v.isSign(shot), len(v.events(from, "front")) > 0
			touched := v.tap(0.5, 0.55)
			front, back := v.hears(from, "front", 10*time.Second)
			time.Sleep(700 * time.Millisecond)
			v.shot(shot + "-after")
			sign, answersIt := v.isSign(shot+"-after"), v.arrives()
			after := "never"
			if back {
				after = fmt.Sprintf("%.1f s after it (less than 0: while his finger still pulled)", ms(front.time().Sub(touched))/1000)
			}
			what := fmt.Sprintf("%s: iOS came; with one touch the app is back: %v, %s; it answers: %v; the sign: %v (pictures %s.png, %s-after.png)",
				name, back, after, answersIt, sign, shot, shot)
			answers[name] = what
			all[edge] = append(all[edge], fmt.Sprintf("%v%s: windows %q, the app was away: %v, it was back by itself: %v, the sign: %v (%s.png)", at, held, seen.since(from), gone, before, shown, shot))
			if edge == "lower" && !logged[p.app] {
				logged[p.app] = true
				v.logOf(shot, time.Since(from)+time.Second)
			}
			right := back && answersIt && !sign
			v.verdict(right, "%s", what)
			if !right {
				wrong = errors.Join(wrong, errors.New(what))
			}
		}
		for _, edge := range []string{"upper", "lower"} {
			fmt.Fprintf(os.Stderr, "VERDICT: LOOK: %s and turned itself, what came from its %s edge: %s\n", p, edge, strings.Join(all[edge], "; "))
		}
	}
	what := "an app that turns itself and does not name it"
	if !v.upright { // it names positions on its side, so its long sides are closed, and nothing may come
		what = "an app that names it and turns itself"
		if times > 0 {
			wrong = errors.Join(wrong, fmt.Errorf("iOS came after %d of the fingers, and the long sides are closed", times))
		}
	} else if times == 0 {
		wrong = errors.Join(wrong, errors.New("NOT TRIED: iOS came after none of the fingers"))
	}
	v.verdict(wrong == nil, "%s: %d fingers from its long sides, iOS came after %d of them", what, len(answers), times)
	return answers, wrong
}

// drawers: only what an app hears with iOS's own mark in the touch, that the finger came in over the edge.
func (v *visitor) drawers() (any, error) { return v.honestly("drawer", "pages") }

// honest: what an app has at its edges goes on working through the device.
func (v *visitor) honest() (any, error) { return v.honestly() }

func (v *visitor) honestly(only ...string) (any, error) {
	answers := map[string]any{}
	var wrong error
	for _, c := range []struct {
		name, way string
		does      func()
		hears     string
		right     func(raw json.RawMessage) bool
		look      bool // it may be lost where the long sides are closed
	}{
		{"a drawer that hears only a finger from the left edge", "drawers", func() { v.swipe(0.015, 0.5, 0.6, 0.5, 0) }, "drawer", is(`"left"`), !v.upright},
		{"a drawer that hears only a finger from the right edge", "drawers", func() { v.swipe(0.998, 0.5, 0.4, 0.5, 0) }, "drawer", is(`"right"`), !v.upright},
		{"a sheet that is pulled up by its handle, 32 points above the lower edge", "drawers", func() { v.swipe(0.5, 0.963, 0.5, 0.4, 0) }, "sheet-up", is(`true`), false},
		{"back to the page before, from the left edge", "pages", func() { v.swipe(0.005, 0.5, 0.85, 0.5, 0) }, "pages", is(`1`), false},
		{"back to the page before in an app that has only the edge for it", "pages-edge", func() { v.swipe(0.002, 0.5, 0.85, 0.5, 0) }, "pages", is(`1`), !v.upright},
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
		if len(only) > 0 && !slices.Contains(only, c.hears) {
			continue
		}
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

// past is a second program for the screen, and what is said to it goes past the device: its fingers go to iOS as they are.
func (v *visitor) past() (say func(format string, args ...any), stop func(), err error) {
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
	return func(format string, args ...any) { _, _ = fmt.Fprintf(in, format+"\n", args...) },
		func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }, nil
}

// hand pulls with one finger past the device. So this trial can lay something over the app, which the visitor cannot.
func (v *visitor) hand() (swipe func(x, y, toX, toY float64, each time.Duration), stop func(), err error) {
	say, stop, err := v.past()
	if err != nil {
		return nil, nil, err
	}
	swipe = func(x, y, toX, toY float64, each time.Duration) {
		say("touch down 0 %f %f", x, y)
		const steps = 15
		for i := range steps {
			time.Sleep(each)
			part := float64(i+1) / steps
			say("touch move 0 %f %f", x+(toX-x)*part, y+(toY-y)*part)
		}
		say("touch up 0 %f %f", toX, toY)
	}
	return swipe, stop, nil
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

// question: iOS asks the visitor whether the app may do something. Which window that has must be known before anything takes away
// every window that is not the app's.
func (v *visitor) question() (any, error) {
	seen, end := v.windows("question")
	defer end()
	at := time.Now()
	v.ask("may-notify")
	if _, there := v.hears(at, "covered", 6*time.Second); !there {
		return nil, errors.New("NOT TRIED: iOS does not ask")
	}
	time.Sleep(1500 * time.Millisecond)
	v.shot("question")
	touched := v.tap(0.5, 0.45) // on its words: nothing is answered
	time.Sleep(1500 * time.Millisecond)
	v.shot("question-after-a-touch")
	stands := !v.arrives()
	names := seen.since(touched)
	fmt.Fprintf(os.Stderr, "VERDICT: LOOK: a question of iOS over the app: a touch on it goes to %q, it stands there after that: %v (pictures question.png, question-after-a-touch.png)\n", names, stands)
	goes := v.clear("question-stays")
	v.verdict(stands && goes, "a question of iOS stays until the visitor answers it: %v, and goes with his answer: %v", stands, goes)
	if !stands || !goes {
		return names, errors.New("a question of iOS does not stay, or does not go")
	}
	return names, nil
}
