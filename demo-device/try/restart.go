package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// restarts: he presses "start again" while something stands over the app, and hears of an app that runs only when he can use it.
// Out of the page that explains the choice of a photo iOS once started the app and did not show it, for nine seconds.
// RESTARTS names the ones to try, each as often as it stands there, "photo photo list"; without it all, three times.
func (v *visitor) restarts() (any, error) {
	answers := map[string]any{}
	var wrong error
	for _, page := range []struct {
		name, shot, way string
		further         func()
	}{
		{"the photo page, Learn more", "restart-photo", "photo", func() { v.tap(0.33, 0.318) }},
		{"the card of a contact", "restart-contact", "contact", func() { v.tap(0.5, 0.35) }},
		{"a plain page", "restart-plain", "list", nil},
	} {
		times := 3
		if only := strings.Fields(os.Getenv("RESTARTS")); len(only) > 0 {
			times = len(slices.DeleteFunc(only, func(way string) bool { return way != page.way }))
		}
		var list []any
		for n := 1; n <= times; n++ {
			at := time.Now()
			v.ask(page.way)
			if _, there := v.hears(at, "sheet", 10*time.Second); !there {
				wrong = errors.Join(wrong, fmt.Errorf("NOT TRIED: %s does not come", page.name))
				v.verdict(false, "NOT TRIED: restart out of %s: it does not come", page.name)
				break
			}
			if page.further != nil {
				time.Sleep(2500 * time.Millisecond)
				page.further()
			}
			time.Sleep(1500 * time.Millisecond)
			shot := fmt.Sprintf("%s-%d", page.shot, n)
			v.shot(shot + "-before")
			one, right := v.restarted(shot)
			list = append(list, one)
			what := fmt.Sprintf("restart out of %s, %d: %s", page.name, n, one)
			v.verdict(right, "%s (pictures %s-before.png, %s.png)", what, shot, shot)
			if !right {
				wrong = errors.Join(wrong, errors.New(what))
			}
		}
		if times > 0 {
			answers[page.name] = list
		}
	}
	return answers, wrong
}

// restarted presses "start again" and touches the app from the moment on in which it is said to run, as he does who waits for it.
func (v *visitor) restarted(shot string) (said string, right bool) {
	at := v.send(`{"t":"restart"}`)
	v.until(40*time.Second, func() bool { return v.seen(at, "running")() || v.seen(at, "app_stopped")() })
	v.mu.Lock()
	state := v.state()
	v.mu.Unlock()
	runs := time.Now()
	pictured := make(chan struct{})
	go func() {
		defer close(pictured)
		v.shot(shot)
	}()
	var heard float64
	lost := -1 // so many taps nobody has heard
	for end := runs.Add(20 * time.Second); time.Now().Before(end) && heard == 0; lost++ {
		if e, ok := v.hears(v.tap(0.5, 0.3), "down", 400*time.Millisecond); ok {
			heard = e.time().Sub(at).Seconds()
		}
	}
	late := time.Since(runs).Seconds()
	<-pictured
	if heard == 0 {
		return fmt.Sprintf("he hears %q after %.1f s, and the app hears NO touch in 20 s", state, runs.Sub(at).Seconds()), false
	}
	if took := runs.Sub(at); took > 5*time.Second || late > 1.5 {
		v.logOf(shot, time.Since(at)+2*time.Second)
	}
	return fmt.Sprintf("he hears %q after %.1f s, the first touch is heard %.1f s after he pressed, taps before it that nobody heard: %d", state, runs.Sub(at).Seconds(), heard, lost),
		state == "running" && lost == 0
}

// logOf keeps what the home screen of iOS did in this time: it is the one that shows an app.
func (v *visitor) logOf(shot string, long time.Duration) {
	ctx, stop := context.WithTimeout(context.Background(), 40*time.Second)
	defer stop()
	said, err := exec.CommandContext(ctx, "xcrun", "simctl", "spawn", "booted", "log", "show", "--last", fmt.Sprintf("%.0fs", long.Seconds()+1), "--style", "compact",
		"--predicate", `process == "SpringBoard" AND (subsystem == "com.apple.FrontBoard" OR subsystem == "com.apple.SpringBoard")`).CombinedOutput()
	if most := 4 << 20; len(said) > most {
		said = said[len(said)-most:]
	}
	if err != nil {
		said = fmt.Appendf(said, "\n%v\n", err)
	}
	_ = os.WriteFile(filepath.Join(v.folder, shot+"-log.txt"), said, 0o644)
}

// darkPage: the device takes a black glass for one. It says so in its log, and there it has to be looked up.
func (v *visitor) darkPage() (any, error) {
	at := time.Now()
	v.ask("dark")
	if _, there := v.hears(at, "sheet", 10*time.Second); !there {
		return nil, errors.New("the black page does not come")
	}
	time.Sleep(5 * time.Second) // the bar of iOS goes
	v.shot("dark-page")
	fmt.Fprintf(os.Stderr, "VERDICT: LOOK: a black page without the bar of iOS stands since second %.0f (picture dark-page.png)\n", v.second(at))
	return nil, nil
}
