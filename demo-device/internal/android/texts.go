package android

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// node is one thing in the window that has the glass, as Reader.java says it.
type node struct {
	In    int    `json:"p"` // the one that it is in, by its place in the list; -1 for the first one
	Class string `json:"c"`
	Is    string `json:"i"` // a letter for each: p to press, e to type in, c to tick, o ticked, f has the cursor, s a password, d switched off
	Box   [4]int `json:"b"` // left, top, right, bottom
	Text  string `json:"t"`
	About string `json:"d"` // what the app says of it for people who hear their phone
	Hint  string `json:"h"`
	Name  string `json:"n"` // the app's own one: package:id/name
}

func (n node) is(letter string) bool { return strings.Contains(n.Is, letter) }

const (
	mostTexts   = 400
	longestText = 300 // characters
	// together is how many texts in a thing that can be pressed, and has none of its own, are its label. One with more is a whole list, or the
	// ground of a page that puts the keyboard away, and there each text stands for itself.
	together = 3
)

// Texts asks for the texts that are on the glass. cut: there were more.
func (e *Eye) Texts(ctx context.Context) (all []wire.Text, cut bool, err error) {
	said, err := e.ask(ctx)
	if err != nil {
		return nil, false, err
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

// textsOf makes of the tree what a person would read and press: each text once, with the place of what is pressed for it.
func textsOf(said string) (all []wire.Text, cut bool, err error) {
	var tree struct {
		W   int    `json:"w"`
		H   int    `json:"h"`
		Cut bool   `json:"cut"`
		All []node `json:"all"`
	}
	if err := json.Unmarshal([]byte(said), &tree); err != nil || tree.W <= 0 || tree.H <= 0 {
		return nil, false, fmt.Errorf("%w: a list that is none", errNoTexts)
	}
	inside := make([][]int, len(tree.All))
	for i, n := range tree.All {
		if n.In >= i || n.In < -1 {
			return nil, false, fmt.Errorf("%w: a tree that is none", errNoTexts)
		}
		if n.In >= 0 {
			inside[n.In] = append(inside[n.In], i)
		}
	}
	w := words{tree: tree.All, inside: inside, taken: make([]bool, len(tree.All))}
	all = []wire.Text{}
	for i, n := range tree.All {
		if w.taken[i] {
			continue
		}
		one := wire.Text{Text: printable(n.Text), Kind: kindOf(n), Press: n.is("p"), Focus: n.is("f"), Disabled: n.is("d"), Secret: n.is("s"), Hint: printable(n.Hint)}
		if one.Text == "" {
			one.Text = printable(n.About)
		}
		if one.Text == "" && one.Hint == "" && (one.Press || n.is("c")) && !n.is("e") {
			one.Text = w.label(i)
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
		one.X, one.Y = part(n.Box[0]+n.Box[2], 2*tree.W), part(n.Box[1]+n.Box[3], 2*tree.H)
		one.W, one.H = part(n.Box[2]-n.Box[0], tree.W), part(n.Box[3]-n.Box[1], tree.H)
		if len(all) == mostTexts {
			return all, true, nil
		}
		all = append(all, one)
	}
	return all, tree.Cut, nil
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
func printable(s string) string {
	n := 0
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			r = ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), r == unicode.ReplacementChar:
			return -1
		}
		if n++; n > longestText {
			return -1
		}
		return r
	}, s)), " ")
}
