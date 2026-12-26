package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// glassStays: whoever uses a key has the keyboard of glass at the next field all the same. Each time the app starts afresh, and he taps into
// its field once. Without what letters.swift does about it, a key had taken the keyboard away until the next letter (measured with iOS 26.5).
func (v *visitor) glassStays() (any, error) {
	answers := map[string]any{}
	var wrong error
	for _, key := range []string{"", "delete", "enter", "arrow-left"} {
		if key != "" {
			v.send(`{"t":"key","key":%q}`, key)
		}
		time.Sleep(time.Second)
		if err := v.fresh(); err != nil {
			return answers, fmt.Errorf("after %q: %w", key, err)
		}
		var place [2]float64
		v.last("field", &place)
		at := v.tap(place[0], place[1])
		if _, ok := v.hears(at, "focus", 10*time.Second); !ok {
			return answers, fmt.Errorf("after %q a tap on the field does not begin the typing", key)
		}
		_, _ = v.hears(at, "keyboard", 3*time.Second)
		time.Sleep(700 * time.Millisecond) // it moves
		height := 0.0
		for _, e := range v.events(at, "keyboard") {
			_ = json.Unmarshal(e.V, &height)
		}
		setting, _ := exec.Command("xcrun", "simctl", "spawn", "booted", "defaults", "read", "com.apple.keyboard.preferences", "AutomaticMinimizationEnabled").CombinedOutput()
		v.shot("glass-after-" + key)
		answers["after "+key] = map[string]any{"height": height, "setting": strings.TrimSpace(string(setting))}
		v.verdict(height > 0, "a tap into a field after the key %q: the keyboard of glass is %.0f points high", key, height)
		if height == 0 {
			wrong = errors.Join(wrong, fmt.Errorf("after the key %q a tap into a field brings no keyboard", key))
		}
		v.send(`{"t":"text","text":"a"}`) // with a letter it comes back, so the next one begins as this one
		time.Sleep(time.Second)
	}
	return answers, errors.Join(wrong, v.keysInAPage(answers))
}

// keysInAPage: a page of the web hears a delete and an enter as the keys that they are.
func (v *visitor) keysInAPage(answers map[string]any) error {
	if err := v.fresh(); err != nil {
		return err
	}
	at := v.tap(0.95, 0.95)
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
	v.send(`{"t":"text","text":"abc"}`)
	v.send(`{"t":"key","key":"delete"}`)
	v.send(`{"t":"key","key":"enter"}`)
	v.send(`{"t":"text","text":"d"}`)
	time.Sleep(2 * time.Second)
	var text string
	v.last("web_text", &text)
	var keys []string
	for _, e := range v.events(at, "web_key") {
		keys = append(keys, string(e.V))
	}
	heard := strings.Join(keys, " ")
	answers["abc, delete, enter and d in a page"] = map[string]any{"text": text, "keys": heard}
	v.verdict(text == "ab\nd", "abc, delete, enter and d in a page: %q, and it heard the keys %s", text, heard)
	return nil
}
