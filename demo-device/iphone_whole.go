package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// The iPhone of its owner (whole.go). No program of iOS is covered, and no edge of the glass is closed. What the program has in front
// is the home screen, so none of its steps opens an app: he does that.

// homeScreen is the program of iOS that shows it. simctl "opens" it as an app, and then whatever was in front leaves the glass (iOS 26.5, measured).
const homeScreen = "com.apple.springboard"

// uncover takes away what an earlier demo on this machine has laid over programs of iOS.
func (p *phone) uncover(ctx context.Context) error {
	for _, o := range p.others {
		if o.info[signFile] == nil && o.there == nil {
			continue
		}
		if _, err := run(ctx, time.Minute, "", "sudo", "-n", "/sbin/umount", "-f", o.folder); err != nil {
			return err
		}
	}
	return nil
}

// connects tells a screen program that iOS is ready, and whose phone it is.
func (d *demo) connects(s eye) {
	s.tell("connect")
	if d.whole != nil {
		s.tell("whole")
	}
}

// installs puts the app into the phone, or all of them. One of the owner's that iOS does not take ends nothing: he has the others. last: iOS has
// finished its own start, so what it refuses now it does not take.
func (d *demo) installs(ctx context.Context, p *phone, most time.Duration, last bool) error {
	if d.whole == nil {
		return p.install(ctx, most)
	}
	for i, one := range d.whole.apps {
		if slices.Contains(p.apps, one.ID) || d.whole.words()[one.ID] != "" {
			continue
		}
		app := &phone{udid: p.udid}
		at := filepath.Join(d.work, fmt.Sprintf("app-%d", i+1))
		err := app.unpack(ctx, one.File, at)
		if err == nil && app.bundle != one.ID {
			err = fmt.Errorf("the file has the app %.100q", app.bundle)
		}
		bad := err != nil
		if !bad {
			err = app.install(ctx, most)
		}
		if gone := os.RemoveAll(at); gone != nil { // the phone has its own copy
			d.log("the files of an app are still there: %v", gone)
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil:
			p.apps = append(p.apps, one.ID)
		case bad || last:
			d.whole.refused(one, d.log, err)
		default:
			d.log("%s did not get in while iOS started: %v", one.ID, err)
		}
	}
	return nil
}

// comes and goes: what iOS writes into its log when an app is on the glass, or not any more, and when it puts one to rest.
const comesAndGoes = `(process == "SpringBoard" AND eventMessage BEGINSWITH "Application process state changed for ") OR (` + resting + `)`

var (
	itsState = regexp.MustCompile(`^Application process state changed for ([^:]+): .*\bpid: (\d+); taskState: (\w+); visibility: (\w+)\b`)
	isAtRest = regexp.MustCompile(`>:(\d+)\] Suspending task\.$`)
)

// awake are the apps that were on the glass, and that iOS has not put to rest since. Such a one may still write down what was done last.
type awake struct {
	mu      sync.Mutex
	apps    map[int]string // by their processes
	listens chan struct{}  // closed when nothing is missed any more
	first   sync.Once
	over    context.CancelFunc
	all     sync.WaitGroup
}

func newAwake() *awake { return &awake{apps: map[int]string{}, listens: make(chan struct{})} }

// toListenFirst is how long the phone waits for that before its owner gets it. Another one in tests.
var toListenFirst = 5 * time.Second

func (a *awake) ready(ctx context.Context) bool {
	select {
	case <-a.listens:
		return true
	case <-ctx.Done():
	case <-time.After(toListenFirst):
	}
	return false
}

// follows reads that from now on, also after the visit has ended.
func (p *phone) follows(ctx context.Context, log func(string, ...any)) *awake {
	a := newAwake()
	ctx, a.over = context.WithCancel(context.WithoutCancel(ctx))
	a.all.Go(func() {
		for ends := 1; ; ends++ {
			err := p.hears(ctx, comesAndGoes, a.hears)
			if ctx.Err() != nil {
				return
			}
			if ends <= 5 {
				log("iOS does not say any more which app is at rest: %v", err)
			}
			wait(ctx, toAskAgain)
		}
	})
	return a
}

// hears: iOS says of each program what it does and whether it is seen. Its own ones, as for a widget, also run without ever being on the
// glass, so of them only those count that were seen there. Any other app counts also when the message of its beginning was missed.
func (a *awake) hears(message string) {
	a.first.Do(func() { close(a.listens) })
	a.mu.Lock()
	defer a.mu.Unlock()
	if is := itsState.FindStringSubmatch(message); is != nil {
		pid, _ := strconv.Atoi(is[2])
		switch {
		case is[3] == "Suspended":
			delete(a.apps, pid)
		case is[4] == "Foreground" || !strings.HasPrefix(is[1], "com.apple."):
			a.apps[pid] = is[1]
		}
	} else if rests := isAtRest.FindStringSubmatch(message); rests != nil {
		pid, _ := strconv.Atoi(rests[1])
		delete(a.apps, pid)
	}
}

// names are those that still run. ofIOS says which programs of iOS itself count.
func (a *awake) names(ofIOS func(name string) bool) []string {
	a.mu.Lock()
	maps.DeleteFunc(a.apps, func(pid int, name string) bool { return !alive(pid) || name == homeScreen })
	all := slices.Sorted(maps.Values(a.apps))
	a.mu.Unlock()
	return slices.DeleteFunc(all, func(name string) bool { return strings.HasPrefix(name, "com.apple.") && !ofIOS(name) })
}

// shows tells whether a person can have a program of iOS in front of him. Its log says also of the one that draws the widgets that it is in
// the foreground, and iOS need not put that to rest (seen in the image with macOS 15). apps is iOS's own list; without it each one counts.
func shows(ctx context.Context, apps map[string]any, name string) bool {
	if apps == nil {
		return true
	}
	about, there := apps[name].(map[string]any)
	if !there || hidden(about) {
		return false
	}
	folder, _ := about["Path"].(string)
	info, err := infoOf(ctx, folder)
	return err != nil || !hidden(info)
}

func (a *awake) stop() {
	a.over()
	a.all.Wait()
}

// So long we wait for a program of iOS to be put to rest: the calendar needed 0.2 s, but one of its own may go on for something else.
// Another one in tests.
var forItsOwn = 10 * time.Second

// On an iPad an app may lie in a window. Whoever opens the home screen only moves that aside, where the app goes on, and as often as one likes;
// the button takes it off the glass, the second time at the latest (measured with iPadOS 26.5). It is not pressed more than a few times: an app
// may also go on for something of its own. Not faster either, for two at once are another order for iOS. Another one in tests.
var toPressAgain = 2 * time.Second

const presses = 4

// allLeave takes the app in front off the glass (leaves, iphone_stay.go) and returns when all that were there are at rest. apps is iOS's list,
// and home presses the button of an iPad.
func (p *phone) allLeave(ctx context.Context, a *awake, apps map[string]any, home func()) error {
	ctx, cancel := context.WithTimeout(ctx, toRest)
	defer cancel()
	from := time.Now()
	_, err := p.open(ctx, toRest, p.udid, homeScreen)
	for err != nil && ctx.Err() == nil {
		wait(ctx, time.Second)
		_, err = p.open(ctx, toRest, p.udid, homeScreen)
	}
	asked := map[string]bool{}
	seen := func(name string) bool {
		is, before := asked[name]
		if !before {
			is = shows(ctx, apps, name)
			asked[name] = is
		}
		return is
	}
	for pressed, last := 0, time.Now(); ; wait(ctx, 100*time.Millisecond) {
		late := time.Since(from) >= forItsOwn
		left := a.names(func(name string) bool { return !late && seen(name) })
		if len(left) == 0 {
			if own := a.names(seen); len(own) > 0 {
				p.keeps.log("iOS has not put its own %s to rest, and nobody waits any longer for that", strings.Join(own, ", "))
			}
			p.keeps.log("all apps are at rest after %.1f s", time.Since(from).Seconds())
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("iOS has not put %s to rest in %.0f s", strings.Join(left, ", "), time.Since(from).Seconds())
		}
		if home != nil && pressed < presses && time.Since(last) >= toPressAgain {
			home()
			pressed, last = pressed+1, time.Now()
		}
	}
}

// offWhole is off for the phone of its owner: all apps leave the glass, end, and then iOS. When he has switched it off himself all of that is
// done.
func (p *phone) offWhole(ctx context.Context, w *whole, a *awake, home func()) error {
	all, err := processes(ctx)
	if err == nil && len(p.of(all)) == 0 {
		p.keeps.log("the phone is off already")
		return nil
	}
	var apps map[string]any
	if said, err := p.names(ctx, 0); err != nil {
		p.keeps.log("which apps he has removed is not known: %v", err)
	} else if apps, err = known(ctx, said); err == nil {
		w.gone(slices.Collect(maps.Keys(apps)))
	} else {
		apps = nil
	}
	if err := p.allLeave(ctx, a, apps, home); err != nil {
		p.keeps.log("what an app writes when it leaves the glass may not be in this save: %v", err)
	}
	a.stop() // iOS says nothing more when it goes off, and that is no fault
	if all, err = processes(ctx); err != nil {
		p.keeps.log("the apps do not end before iOS does: %v", err)
	} else {
		ends(p.of(all), func(command string) bool { return strings.HasPrefix(command, p.data+"/Containers/Bundle/Application/") })
	}
	return p.goesOff(ctx)
}

// errSwitchedOff is a visit that its owner has ended on the phone.
var errSwitchedOff = errors.New("its owner has switched the phone off")

// watchWhole looks whether the home screen is there. iOS starts its program again when that has ended, and we have to know the new one.
func (d *demo) watchWhole(ctx context.Context) error {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var asked time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		if _, changed := d.pace.again(time.Now()); changed {
			d.tune()
		}
		d.mu.Lock()
		late := d.unseen && d.open()
		d.mu.Unlock()
		if late {
			d.log("the home screen is on the glass after all")
			d.opened(true)
		}
		if alive(d.process()) || time.Since(asked) < toUncover {
			continue
		}
		asked = time.Now()
		if all, err := processes(ctx); err == nil && len(d.phone.of(all)) == 0 {
			return errSwitchedOff
		}
		d.log("the home screen has ended and comes again")
		d.hands.put(wire.Message{T: back})
	}
}
