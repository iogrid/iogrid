//go:build linux || windows

package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// What ioGrid's own program does here for others, beside the clock, as the menu on the Mac has it. Any program in this
// person's account can have switched something on there, so the sign says when it is not what the person has read here the
// last time. That program often runs in an account of its own, and says it at an address that only this computer reaches
// (daemon/crates/core/src/does.rs). On Windows it does not say it yet, so nobody asks there.
const doesAt = "http://127.0.0.1:7777/does"

// services are the names of that program, and our words. The same as in installer/macos/statusbar, IPC.swift.
var services = []struct{ name, words string }{
	{"iphone", "iPhone"}, {"android", "Android"}, {"connection", "your internet connection"},
	{"share_internet", "your internet for people at our VPN"},
	{"own_devices", "the way home for your own devices"},
	{"programs", "voice and other AI"}, {"programs_of_others", "programs of other people"},
	{"help", "help with signing in to Apple"}, {"help_others", "help other people sign in to Apple"},
}

// toRead is for how long the menu still says "Changed" once somebody has opened it.
const toRead = 20 * time.Second

// others is what the sign knows of that program. It is under the lock of the agent.
type others struct {
	at       string // where the program says it
	memory   string // the file with what this person has read
	toRead   time.Duration
	poke     chan struct{}
	isThere  bool     // the program answers, and knows the question
	does     []string // its last answer
	seen     []string // what this person has read; nil: nothing yet
	isOpened bool     // the menu with that change was open a moment ago
}

func newOthers(memory string) others {
	o := others{at: doesAt, memory: memory, toRead: toRead, poke: make(chan struct{}, 1)}
	if text, err := os.ReadFile(memory); err == nil && json.Unmarshal(text, &o.seen) != nil {
		o.seen = nil
	}
	return o
}

func (o *others) hasChanged() bool { return o.isThere && !slices.Equal(o.does, o.seen) }

func (o *others) see(does []string) {
	o.seen = does
	text, err := json.Marshal(does)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(o.memory), 0o700)
	}
	if err == nil {
		err = os.WriteFile(o.memory, text, 0o600)
	}
	if err != nil {
		log.Print("what you have read: ", err)
	}
}

// watchOthers asks every minute, and when somebody opens the menu.
func (a *agent) watchOthers(ctx context.Context) {
	// No way around by a proxy, and to no other address: whatever listens there only gets this one question.
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for ctx.Err() == nil {
		if a.tray.isThere() {
			a.hear(ask(ctx, &c, a.others.at))
		}
		select {
		case <-ctx.Done():
		case <-a.others.poke:
		case <-time.After(time.Minute):
		}
	}
}

// ask gives the names of what is on, in an order that stays. An error: there is no such program, or an older one.
func ask(ctx context.Context, c *http.Client, at string) ([]string, error) {
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, err
	}
	r, err := c.Do(q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Body.Close() }()
	var said map[string]bool
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&said); err != nil {
		return nil, err
	}
	if r.StatusCode != http.StatusOK || said == nil {
		return nil, errors.New("it does not say what it does")
	}
	does := []string{}
	for name, isOn := range said {
		if isOn {
			does = append(does, name)
		}
	}
	slices.Sort(does)
	return does, nil
}

// hear takes an answer. Whoever has never looked has nothing to compare it with, as on the Mac.
func (a *agent) hear(does []string, err error) {
	a.mu.Lock()
	o := &a.others
	isNew := err == nil && !slices.Equal(does, o.does)
	o.isThere = err == nil
	if err == nil {
		o.does = does
		if o.seen == nil {
			o.see(does)
		}
	}
	isNew = isNew && o.hasChanged()
	a.mu.Unlock()
	a.draw()
	if isNew {
		a.tell("What this computer does for others has changed", forOthers(does)+". Was it not you? Look at iogrid.org/macs")
	}
}

// opens is called when somebody opens the menu. The line "Changed" stays until it is read.
func (a *agent) opens() {
	a.look()
	select {
	case a.others.poke <- struct{}{}:
	default:
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	o := &a.others
	if !o.hasChanged() || o.isOpened {
		return
	}
	o.isOpened = true
	shown := o.does
	time.AfterFunc(o.toRead, func() {
		a.mu.Lock()
		o.isOpened = false
		o.see(shown)
		a.mu.Unlock()
		a.draw()
	})
}

// entries are its lines in the menu: none where there is no such program.
func (o *others) entries() []entry {
	if !o.isThere {
		return nil
	}
	all := []entry{{id: "others", words: forOthers(o.does)}, {id: "line 3"}}
	if o.hasChanged() {
		all = append([]entry{{id: "changed", words: "Changed since you last looked here:"}}, all...)
	}
	return all
}

func forOthers(does []string) string {
	on, left := []string{}, slices.Clone(does)
	for _, s := range services {
		if slices.Contains(does, s.name) {
			on = append(on, s.words)
			left = slices.DeleteFunc(left, func(name string) bool { return name == s.name })
		}
	}
	if len(left) > 0 { // that program is newer than this one
		on = append(on, "something new")
	}
	if len(on) == 0 {
		return "For others: nothing"
	}
	return "For others: " + strings.Join(on, ", ")
}
