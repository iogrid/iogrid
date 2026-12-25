package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// sides: a finger in the outermost points of the glass's left or right side says of itself that it came in over the edge. When it
// goes nowhere it has to be a plain tap all the same, and a list has to follow it along the side.
func (v *visitor) sides() (any, error) {
	const left, right = 0.012, 0.988 // 5 of 402 points from the side
	answers := map[string]any{}
	var wrong error
	tap := func(x, y float64) func() time.Time { return func() time.Time { return v.tap(x, y) } }
	along := func(x float64) func() time.Time {
		return func() time.Time {
			at := time.Now()
			v.swipe(x, 0.7, x, 0.3, 0)
			return at
		}
	}
	rests := func(x float64) func() time.Time {
		return func() time.Time {
			at := v.touch("down", 0, x, 0.5)
			time.Sleep(900 * time.Millisecond)
			v.touch("up", 0, x, 0.5)
			return at
		}
	}
	page := "" // the one that he has before him
	for _, one := range []struct {
		name, way string
		does      func() time.Time
		hears     string
		right     func(json.RawMessage) bool
	}{
		// Beside it one in the middle, to compare how soon it is heard.
		{"a tap in the middle of a page", "as-held", tap(0.5, 0.5), "down", nil},
		{"a tap at the left side of a page", "as-held", tap(left, 0.5), "down", nil},
		{"a tap at the right side of a page", "as-held", tap(right, 0.5), "down", nil},
		{"a finger that rests at the left side", "as-held", rests(left), "down", nil},
		{"a finger that rests at the right side", "as-held", rests(right), "down", nil},
		{"a button at the left side", "side-buttons", tap(left, 0.5), "button", is(`"left"`)},
		{"a button at the right side", "side-buttons", tap(right, 0.5), "button", is(`"right"`)},
		{"a row of a list, at the left side", "list", tap(left, 0.5), "row", more(0)},
		{"a row of a list, at the right side", "list", tap(right, 0.6), "row", more(0)},
		{"a list that is pulled along the left side", "list", along(left), "offset", more(150)},
		{"a list that is pulled along the right side", "list", along(right), "offset", more(150)},
		{"the letter q", "keys", tap(left, 0.7), "text", is(`"q"`)}, // where they are: a picture of iOS 26.5
		{"the letter p, behind it", "keys", tap(right, 0.7), "text", is(`"qp"`)},
	} {
		if one.way != page {
			page = ""
			if err := v.shows(one.way); err != nil {
				wrong = errors.Join(wrong, fmt.Errorf("NOT TRIED: %s: %w", one.name, err))
				v.verdict(false, "NOT TRIED: %s: %v", one.name, err)
				continue
			}
			page = one.way
		}
		at := one.does()
		time.Sleep(700 * time.Millisecond)
		heard := v.events(at, one.hears)
		ok, soon, what := len(heard) > 0, 0.0, "nothing"
		if ok {
			last := heard[len(heard)-1]
			soon, what = ms(heard[0].time().Sub(at)), string(last.V)
			ok = one.right == nil || one.right(last.V)
		}
		lost := len(v.events(at, "cancelled")) > 0 // iOS has taken it away from the app
		ok = ok && !lost && !v.came(at)
		answers[one.name] = map[string]any{"right": ok, "ms": soon, "heard": what, "taken_away": lost, "something_of_ios": v.came(at)}
		if !ok {
			page = "" // whatever is there now, the next one begins afresh
			shot := "side-" + strings.ReplaceAll(strings.ReplaceAll(one.name, ",", ""), " ", "-")
			v.shot(shot)
			said := fmt.Sprintf("%s, 5 points from it: the app hears %s, taken away: %v, something of iOS: %v (picture %s.png)", one.name, what, lost, v.came(at), shot)
			v.verdict(false, "%s", said)
			wrong = errors.Join(wrong, errors.New(said))
		}
	}
	var times []string
	for name, answer := range answers {
		times = append(times, fmt.Sprintf("%s %.0f ms", name, answer.(map[string]any)["ms"]))
	}
	slices.Sort(times)
	fmt.Fprintf(os.Stderr, "VERDICT: LOOK: until the app hears it: %s\n", strings.Join(times, "; "))
	v.verdict(wrong == nil && len(answers) == 13, "what a finger does in the outermost points of the left and the right side: %d things tried", len(answers))
	return answers, wrong
}

// shows starts the app afresh and brings it to one of its pages, or into its field with the keyboard on the glass.
func (v *visitor) shows(way string) error {
	if err := v.fresh(); err != nil {
		return err
	}
	if !v.clear("side-over") {
		return errors.New("something lies over the app (picture side-over.png)")
	}
	at := time.Now()
	switch way {
	case "as-held":
		return nil
	case "keys":
		if err := v.begin(map[string]any{}); err != nil {
			return err
		}
	default:
		v.ask(way)
		if _, ok := v.hears(at, "sheet", 6*time.Second); !ok {
			return fmt.Errorf("the app does not show %s", way)
		}
	}
	time.Sleep(700 * time.Millisecond) // it moves
	return nil
}
