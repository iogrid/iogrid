package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// typist is a second keyboard of the trial, the same program as the visitor's: with it iOS can be asked what the device does not do.
type typist struct {
	in      io.WriteCloser
	answers *bufio.Scanner
}

func (v *visitor) typist(ctx context.Context) (*typist, error) {
	all, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "command=").Output()
	if err != nil {
		return nil, err
	}
	program := ""
	for line := range strings.Lines(string(all)) {
		if words := strings.Fields(line); len(words) > 0 && strings.HasSuffix(words[len(words)-1], "/letters") {
			program = words[len(words)-1] // its own line, or that of simctl, which has started it
		}
	}
	if program == "" {
		return nil, errors.New("the program for letters does not run")
	}
	cmd := exec.CommandContext(ctx, "xcrun", "simctl", "spawn", "booted", program)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	t := &typist{in, bufio.NewScanner(out)}
	if !t.answers.Scan() || !strings.HasPrefix(t.answers.Text(), "ready ") {
		return nil, fmt.Errorf("a second one does not start: %q", t.answers.Text())
	}
	return t, nil
}

func (t *typist) does(line string) error {
	if _, err := fmt.Fprintln(t.in, line); err != nil {
		return err
	}
	if !t.answers.Scan() || t.answers.Text() != "done" {
		return fmt.Errorf("%q: %q", line, t.answers.Text())
	}
	return nil
}

// glassStays: whoever uses a key has the keyboard of glass at the next field all the same. What iOS does is measured beside it, each time
// with the app started afresh and one tap into its field: after nothing, after a key, and after each way that could bring the glass back.
func (v *visitor) glassStays() (any, error) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Minute)
	defer stop()
	t, err := v.typist(ctx)
	if err != nil {
		return nil, err
	}
	answers := map[string]any{}
	// heights is the glass after a tap, and after a letter, with which the next one begins.
	heights := func(name string, before func() error) (float64, error) {
		if before != nil {
			if err := before(); err != nil {
				return 0, fmt.Errorf("%s: %w", name, err)
			}
		}
		time.Sleep(time.Second)
		if err := v.fresh(); err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		var place [2]float64
		v.last("field", &place)
		at := v.tap(place[0], place[1])
		if _, ok := v.hears(at, "focus", 10*time.Second); !ok {
			return 0, fmt.Errorf("%s: a tap on the field does not begin the typing", name)
		}
		glass := func() float64 {
			_, _ = v.hears(at, "keyboard", 3*time.Second)
			time.Sleep(700 * time.Millisecond) // it moves
			height := 0.0
			for _, e := range v.events(at, "keyboard") {
				_ = json.Unmarshal(e.V, &height)
			}
			return height
		}
		tapped := glass()
		setting, _ := exec.CommandContext(ctx, "xcrun", "simctl", "spawn", "booted", "defaults", "read", "com.apple.keyboard.preferences", "AutomaticMinimizationEnabled").CombinedOutput()
		v.shot("glass-" + strings.ReplaceAll(name, " ", "-"))
		err := t.does("text 61")
		answers[name] = map[string]any{"after_a_tap": tapped, "after_a_letter": glass(), "setting": strings.TrimSpace(string(setting))}
		return tapped, err
	}
	key := func(name string) func() error {
		return func() error { v.send(`{"t":"key","key":%q}`, name); return nil }
	}
	lines := func(all ...string) func() error {
		return func() (err error) {
			for _, one := range all {
				err = errors.Join(err, t.does(one))
			}
			return err
		}
	}
	var wrong error
	for _, one := range []struct {
		name   string
		before func() error
		must   bool
	}{
		{"nothing", nil, true},
		{"delete of the visitor", key("delete"), true},
		{"enter of the visitor", key("enter"), true},
		{"an arrow of the visitor", key("arrow-left"), true},
		{"delete", lines("key 42"), false},
		{"delete and the request again", lines("key 42", "glass"), false},
		{"delete as a letter", lines("text 08"), false},
		{"enter as a letter", lines("text 0d"), false},
		{"delete and then an empty letter", lines("key 42", "text 00"), false},
	} {
		height, err := heights(one.name, one.before)
		if wrong = errors.Join(wrong, err); one.must && err == nil && height == 0 {
			wrong = errors.Join(wrong, fmt.Errorf("after %s a tap into a field brings no keyboard", one.name))
		}
	}
	return answers, errors.Join(wrong, v.asLetters(t, answers))
}

// asLetters: what a delete and an enter do as letters, in a field and in a page of the web.
func (v *visitor) asLetters(t *typist, answers map[string]any) error {
	if err := v.fresh(); err != nil {
		return err
	}
	if err := v.begin(map[string]any{}); err != nil {
		return err
	}
	at := time.Now()
	if err := errors.Join(t.does("text 616263"), t.does("text 08"), t.does("text 0d")); err != nil {
		return err
	}
	_, entered := v.hears(at, "enter", 2*time.Second)
	var text string
	v.last("text", &text)
	answers["abc, delete and enter as letters in a field"] = map[string]any{"text": text, "enter": entered}

	if err := v.fresh(); err != nil {
		return err
	}
	at = v.tap(0.95, 0.95)
	e, ok := v.waits(at, "web")
	if !ok {
		return errors.New("the page does not open")
	}
	var place [2]float64
	_ = json.Unmarshal(e.V, &place)
	time.Sleep(500 * time.Millisecond) // it is loaded, and now it is drawn
	at = v.tap(place[0], place[1])
	if _, ok := v.waits(at, "web_focus"); !ok {
		return errors.New("a tap on the field of a page does not begin the typing")
	}
	time.Sleep(time.Second)
	if err := errors.Join(t.does("text 616263"), t.does("text 08"), t.does("text 0d"), t.does("text 64")); err != nil {
		return err
	}
	time.Sleep(time.Second)
	v.last("web_text", &text)
	var keys []string
	for _, e := range v.events(at, "web_key") {
		keys = append(keys, string(e.V))
	}
	answers["abc, delete, enter and d as letters in a page"] = map[string]any{"text": text, "the page heard the keys": strings.Join(keys, " ")}
	return nil
}
