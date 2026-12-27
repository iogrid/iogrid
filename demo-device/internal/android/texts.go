package android

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// node is one thing in a window, as Reader.java says it.
type node struct {
	In       int    `json:"p"` // the one that it is in, by its place in the list; -1 for the first one
	Class    string `json:"c"`
	Is       string `json:"i"` // a letter for each: p to press, e to type in, c to tick, o ticked, f has the cursor, s a password, d switched off
	Box      box    `json:"b"`
	Text     string `json:"t"`
	About    string `json:"d"` // what the app says of it for people who hear their phone
	Hint     string `json:"h"`
	Name     string `json:"n"` // the app's own one: package:id/name
	Selected string `json:"s"` // the part of Text that is selected
	Order    int    `json:"z"` // of two in the same thing the one with the higher number is drawn later. 0: Android does not say it
}

func (n node) is(letter string) bool { return strings.Contains(n.Is, letter) }

// touched says whether a finger on it is for it, and not for what lies below.
func (n node) touched() bool { return n.is("p") || n.is("e") || n.is("c") }

const (
	mostTexts   = 400
	mostParts   = 50  // of the windows above, by which each thing is cut
	longestText = 300 // characters
	// together is how many texts in a thing that can be pressed, and has none of its own, are its label. One with more is a whole list, or the
	// ground of a page that puts the keyboard away, and there each text stands for itself.
	together = 3
	// sliver: what others lie over is there as long as a 60th of the width of the glass can be seen of it, 12 of 720 points.
	sliver = 60
)

// Texts asks for the texts that are on the glass, and for what else the phone says of it.
func (e *Eye) Texts(ctx context.Context) (wire.Seen, error) {
	said, err := e.ask(ctx)
	if err != nil {
		return wire.Seen{}, err
	}
	return textsOf(said)
}

var errNoTexts = errors.New("the phone does not say its texts")

// ask waits for the answer to this question. One that comes later is for nobody.
func (e *Eye) ask(ctx context.Context) (string, error) {
	answer := make(chan string, 1)
	e.mu.Lock()
	e.asked++
	n := e.asked
	e.answer = answer
	e.mu.Unlock()
	e.tell("texts %d", n)
	select {
	case said := <-answer:
		if said == "" {
			return "", errNoTexts
		}
		return said, nil
	case <-time.After(textsTime):
		return "", fmt.Errorf("%w in %v", errNoTexts, textsTime)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// textsTime is for an app to say its texts. One that does nothing at all lets Android wait for 5 s. Another one in tests.
var textsTime = 3 * time.Second

// answers gives an answer to whoever still waits for it.
func (e *Eye) answers(said string) {
	number, list, _ := strings.Cut(said, " ")
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.answer != nil && number == fmt.Sprint(e.asked) {
		e.answer <- list
		e.answer = nil
	}
}

// window is one that is on the glass.
type window struct {
	Keyboard bool   `json:"k"`
	At       []box  `json:"at"` // where a finger is for it. An app says it of its own windows
	All      []node `json:"all"`
}

// textsOf makes of the windows what a person would read and press, the ones on top first: each text once, with the place of what is pressed
// for it.
func textsOf(said string) (s wire.Seen, err error) {
	var glass struct {
		W       int      `json:"w"`
		H       int      `json:"h"`
		Cut     bool     `json:"cut"`
		Cursor  bool     `json:"cursor"`
		Windows []window `json:"windows"` // from the top down to the one that has the glass
	}
	if err := json.Unmarshal([]byte(said), &glass); err != nil || glass.W <= 0 || glass.H <= 0 {
		return s, fmt.Errorf("%w: a list that is none", errNoTexts)
	}
	s = wire.Seen{Texts: []wire.Text{}, Cut: glass.Cut, Cursor: &glass.Cursor}
	size := [2]int{glass.W, glass.H}
	var above []box // where nobody sees or touches what is below
	for _, w := range glass.Windows {
		if !w.Keyboard {
			all, cut, err := w.texts(size, above, mostTexts-len(s.Texts))
			if err != nil {
				return wire.Seen{}, err
			}
			s.Texts, s.Cut = append(s.Texts, all...), s.Cut || cut
		} else if at := around(w.At); !at.empty() {
			s.Keyboard, glass.Cursor = &wire.Place{}, true
			s.Keyboard.X, s.Keyboard.Y, s.Keyboard.W, s.Keyboard.H = at.in(size)
		}
		if len(above)+len(w.At) > mostParts { // an app says of its own windows where they are
			w.At = []box{around(w.At)}
		}
		above = append(above, w.At...)
	}
	return s, nil
}

// texts are those of one window, at most so many.
func (w window) texts(size [2]int, above []box, most int) (all []wire.Text, cut bool, err error) {
	inside := make([][]int, len(w.All))
	for i, n := range w.All {
		if n.In >= i || n.In < -1 {
			return nil, false, fmt.Errorf("%w: a tree that is none", errNoTexts)
		}
		if n.In >= 0 {
			inside[n.In] = append(inside[n.In], i)
		}
	}
	is := words{tree: w.All, inside: inside, taken: make([]bool, len(w.All))}
	for i, n := range w.All {
		if is.taken[i] {
			continue
		}
		at := n.Box.free(above)
		if at != n.Box && sliver*min(at[2]-at[0], at[3]-at[1]) < size[0] {
			continue // nobody sees it, or only its edge
		}
		one := wire.Text{Text: written(n.Text, n.is("e")), Kind: kindOf(n), Press: n.is("p"), Focus: n.is("f"), Disabled: n.is("d"), Secret: n.is("s"),
			Hint: printable(n.Hint), Selected: written(n.Selected, true)}
		if one.Text == "" {
			one.Text = printable(n.About)
		}
		if one.Text == "" && one.Hint == "" && (one.Press || n.is("c")) && !n.is("e") {
			one.Text = is.label(i)
		}
		if n.is("c") {
			on := n.is("o")
			one.On = &on
		}
		if one.Text == "" && one.Hint == "" {
			if !one.Press && one.On == nil && !n.is("e") || len(inside[i]) > 0 && !n.is("e") && one.On == nil {
				continue // it holds others, and they are in the list
			}
			_, one.Name, _ = strings.Cut(n.Name, ":id/")
			one.Name = printable(one.Name)
		}
		if one.Hint == one.Text {
			one.Hint = ""
		}
		if n.touched() && covered(w.All, i, at) {
			one.Press, one.Covered = false, true
		}
		one.X, one.Y, one.W, one.H = at.in(size)
		if len(all) >= most {
			return all, true, nil
		}
		all = append(all, one)
	}
	return all, false, nil
}

type words struct {
	tree   []node
	inside [][]int
	taken  []bool // its text is the label of what it is in
}

// label is made of the texts in a thing that has none, but for those in it that can be pressed by themselves.
func (w words) label(of int) string {
	var found []int
	var look func(int)
	look = func(i int) {
		for _, one := range w.inside[i] {
			n := w.tree[one]
			if n.is("p") || n.is("c") || n.is("e") {
				continue
			}
			if printable(n.Text) != "" || printable(n.About) != "" {
				found = append(found, one)
			}
			look(one)
		}
	}
	look(of)
	if len(found) > together {
		return ""
	}
	var label []string
	for _, one := range found {
		w.taken[one] = true
		text := printable(w.tree[one].Text)
		if text == "" {
			text = printable(w.tree[one].About)
		}
		label = append(label, text)
	}
	return printable(strings.Join(label, " "))
}

// kindOf says what a thing is, by the class that the app names for it.
func kindOf(n node) string {
	class := n.Class[strings.LastIndex(n.Class, ".")+1:]
	switch {
	case n.is("e"):
		return "field"
	case n.is("c") && strings.Contains(class, "Radio"):
		return "choice"
	case n.is("c") && (strings.Contains(class, "Switch") || strings.Contains(class, "Toggle")):
		return "switch"
	case n.is("c"):
		return "checkbox"
	case n.is("p"), strings.HasSuffix(class, "Button"):
		return "button"
	case strings.HasPrefix(class, "Image"):
		return "image"
	}
	return "text"
}

func part(of, whole int) float64 { return math.Round(float64(of)/float64(whole)*1e4) / 1e4 }

// printable is a text as one line: without what cannot be seen, and not longer than somebody needs who looks for it.
func printable(s string) string { return strings.Join(strings.Fields(seen(s)), " ") }

// written is a text with its lines. In a field each space counts: somebody has typed it, or wants to know whether it is there.
func written(s string, field bool) string {
	s = seen(s)
	if field {
		return s
	}
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.Join(strings.Fields(lines[i]), " ")
	}
	return strings.Join(slices.DeleteFunc(lines, func(one string) bool { return one == "" }), "\n")
}

// seen is what can be seen of a text, up to longestText.
func seen(s string) string {
	n := 0
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n', r == '\u2028', r == '\u2029':
			r = '\n'
		case unicode.IsSpace(r):
			r = ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), r == unicode.ReplacementChar:
			return -1
		}
		if n++; n > longestText {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
}
