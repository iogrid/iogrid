package main

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// twoHands: nothing of iOS comes over the app when somebody pulls with two fingers and the first one is at the app's upper edge as
// the second one comes. It came after one of six such pulls, so each is done more than once, and also with the next move close
// behind. At last the same past the device, to see what brings it.
func (v *visitor) twoHands() (any, error) {
	seen, end := v.windows("two")
	defer end()
	answers := map[string]any{}
	var wrong error
	const messages, switches = 0.7, 0.07
	for _, one := range []struct {
		p     position
		pulls []two
	}{
		{position{"portrait", "as-held"}, []two{{fromRight: switches}, {fromRight: switches, close: true}, {fromRight: messages}, {fromRight: 0.3}, {fromRight: switches}, {fromRight: switches, close: true}}},
		{position{"landscape", "as-held"}, []two{{fromRight: switches}, {fromRight: messages}}},
		{position{"portrait", "landscape-right"}, []two{{fromRight: switches}, {fromRight: messages}}},
		{position{"portrait", "landscape-left"}, []two{{fromRight: switches}, {fromRight: messages}}},
	} {
		if err := v.lies(one.p); err != nil {
			return answers, errors.Join(wrong, err)
		}
		var bad []string
		for n, how := range one.pulls {
			at := time.Now()
			withTwo(func(phase string, id int, x, y float64) { v.touch(phase, id, x, y) }, one.p, one.p.inPicture, how)
			time.Sleep(500 * time.Millisecond)
			came := v.came(at)
			seen.note("%s: %+v: something came: %v, windows: %q", one.p, how, came, seen.since(at))
			if !came && v.arrives() {
				continue
			}
			shot := fmt.Sprintf("two-%s-%s-%d", one.p.held, one.p.app, n+1)
			v.shot(shot)
			bad = append(bad, fmt.Sprintf("%+v (picture %s.png)", how, shot))
			if err := v.lies(one.p); err != nil {
				return answers, errors.Join(wrong, err)
			}
		}
		what := fmt.Sprintf("%s: %d pulls with two fingers; something of iOS came after %d of them: %q", one.p, len(one.pulls), len(bad), bad)
		answers[one.p.String()] = what
		v.verdict(len(bad) == 0, "%s", what)
		if len(bad) > 0 {
			wrong = errors.Join(wrong, errors.New(what))
		}
	}
	upright := position{"portrait", "as-held"}
	if err := v.lies(upright); err != nil {
		return answers, errors.Join(wrong, err)
	}
	say, stop, err := v.past()
	if err != nil {
		return answers, errors.Join(wrong, err)
	}
	defer stop()
	time.Sleep(3 * time.Second) // that second program needs a while
	pull := func(how two) (bool, error) {
		at := time.Now()
		withTwo(func(phase string, id int, x, y float64) { say("touch %s %d %f %f", phase, id, x, y) }, upright, func(x, y float64) [2]float64 { return [2]float64{x, y} }, how)
		time.Sleep(500 * time.Millisecond)
		came := v.came(at) || !v.arrives()
		seen.note("past the device: %+v: something came: %v, windows: %q", how, came, seen.since(at))
		if came {
			return true, v.lies(upright)
		}
		return false, nil
	}
	for _, ray := range []struct {
		name  string
		steps []two
	}{
		{"how deep, 28 points from its right end", []two{{below: 300, fromRight: switches}, {below: 220, fromRight: switches}, {below: 170, fromRight: switches}, {below: 130, fromRight: switches}, {below: 100, fromRight: switches},
			{below: 80, fromRight: switches}, {below: 60, fromRight: switches}, {below: 30, fromRight: switches}}},
		{"how far from its right end, 60 points below it", []two{{below: 60, fromRight: 0.6}, {below: 60, fromRight: 0.45}, {below: 60, fromRight: 0.3}, {below: 60, fromRight: 0.15}}},
	} {
		said := "nothing came, not even from the last one"
		for i, how := range ray.steps {
			came, err := pull(how)
			if err != nil {
				return answers, errors.Join(wrong, err)
			}
			if !came {
				continue
			}
			said = fmt.Sprintf("iOS came from %.0f points below the edge, %.0f from the right end", how.below, how.fromRight*wide)
			if i > 0 { // once more from the last place that brought nothing, with the move close behind
				how = ray.steps[i-1]
				how.close = true
				if came, err = pull(how); err != nil {
					return answers, errors.Join(wrong, err)
				}
				said += fmt.Sprintf(", and from %.0f and %.0f: %v", how.below, how.fromRight*wide, came)
			}
			break
		}
		answers[ray.name] = said
		fmt.Fprintf(os.Stderr, "VERDICT: LOOK: past the device, two fingers, %s: %s\n", ray.name, said)
	}
	return answers, wrong
}

// net: what belongs to the app does not bring it to the front. A page that iOS lays over the app for it stays open when somebody
// touches it, and typing goes on as it is.
func (v *visitor) net() (any, error) {
	seen, end := v.windows("net")
	defer end()
	answers := map[string]any{}
	var wrong error
	if err := v.fresh(); err != nil {
		return answers, err
	}
	at := time.Now()
	v.ask("photo")
	if _, there := v.hears(at, "sheet", 10*time.Second); !there {
		return answers, errors.New("NOT TRIED: the choice of a photo does not come")
	}
	time.Sleep(2500 * time.Millisecond)
	v.tap(0.33, 0.318) // Learn more
	time.Sleep(2500 * time.Millisecond)
	v.shot("net-page")
	at = time.Now()
	v.tap(0.5, 0.5) // its text
	time.Sleep(3200 * time.Millisecond)
	v.tap(0.5, 0.35)
	time.Sleep(1500 * time.Millisecond)
	v.shot("net-page-after-two-taps")
	stays, touched := v.same("net-page", "net-page-after-two-taps"), seen.since(at)
	v.tap(0.5, 0.926) // OK
	time.Sleep(1500 * time.Millisecond)
	v.shot("net-page-ok")
	goes := !v.same("net-page", "net-page-ok")
	what := fmt.Sprintf("the photo page's Learn more: it stays open when he touches it: %v, windows of iOS that got it: %q; it goes with its OK: %v (pictures net-page*.png)", stays, touched, goes)
	answers["learn more"] = what
	v.verdict(stays && goes, "%s", what)
	if !stays || !goes {
		wrong = errors.New(what)
	}

	if err := v.shows("keys"); err != nil {
		return answers, errors.Join(wrong, fmt.Errorf("NOT TRIED: typing: %w", err))
	}
	at = time.Now()
	for _, x := range []float64{0.012, 0.988, 0.012, 0.988, 0.012, 0.988} { // q and p, over more than 3 s: the net waits as long
		v.tap(x, 0.7)
		time.Sleep(650 * time.Millisecond)
	}
	var text string
	v.last("text", &text)
	v.shot("net-typing")
	touched = seen.since(at)
	right := text == "qpqpqp" && len(touched) == 0 && !v.came(at)
	what = fmt.Sprintf("typing on the keyboard on the glass: the app has %q, windows of iOS that got a touch: %q, something came or the app was away: %v (picture net-typing.png)", text, touched, v.came(at))
	answers["typing"] = what
	v.verdict(right, "%s", what)
	if !right {
		wrong = errors.Join(wrong, errors.New(what))
	}
	return answers, wrong
}
