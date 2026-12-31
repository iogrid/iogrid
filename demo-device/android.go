//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // a machine can have no zone files, or not the old names that browsers still say, as Asia/Calcutta

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/direct"
	"github.com/iogrid/iogrid/demo-device/internal/h264"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
	"github.com/iogrid/iogrid/demo-device/internal/paint"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// The phone with Android (docs/contracts/demo-v1, "Which phone"). The connection, the direct way, the queue of the visitor's
// fingers and the pace of the pictures are the same as for an iPhone. What is different is here: the phone itself
// (internal/android) and that its pictures are encoded in this program (internal/paint).

// robot is that phone in a demo.
type robot struct {
	*demo
	phone *android.Phone
	paint *paint.Painter
	hand  *android.Eye
	app   android.App

	before []string // the apps that the order had the last time
	all    bool     // each app of this order has had its turn. Until then one that is not in the phone has not come yet, and nobody has removed it

	news  chan struct{} // one of the next two has changed
	sight sync.Mutex    // around them
	front string        // the activity on the glass
	runs  bool          // the app

	shut bool // the phone has opened at the lock of its owner

	backs []time.Time // when the app was brought back lately; only watch has it
}

func (d *demo) forAndroid() error {
	form := android.Sized(d.size)
	r := &robot{demo: d, news: make(chan struct{}, 1), phone: &android.Phone{Form: form, Style: android.CleanBar, Programs: d.sources, Log: d.log}}
	r.paint = &paint.Painter{New: encoder(d.sources), Picture: d.picture, Form: func(f wire.Form) { d.said(heard{Form: f}) }}
	r.paint.Start(d.pace.kbps())
	d.device = wire.Device{Name: "Android 14", Scale: float64(form.DPI) / 160, Direct: direct.Allowed(), Platform: wire.Android}
	d.form = wire.Form{Width: form.Width, Height: form.Height, Codec: "avc1.42c01f"} // the first picture brings the real one
	d.visit = r.show
	if d.kept != nil {
		d.kept.rest = android.AtRest
	}
	if d.whole != nil {
		d.device.Buttons, d.device.Browser = []string{"back", "home"}, true
		d.glance = glance{since: r.paint.Since, picture: r.now, texts: r.says}
		d.device.Still = d.glance.can()
		r.phone.Style, r.phone.Listed = android.Modern, d.whole.ids()
	}
	return nil
}

// says is what the phone says of its glass, with the app that has it.
func (r *robot) says(ctx context.Context) (wire.Seen, error) {
	s, err := r.hand.Texts(ctx)
	r.sight.Lock()
	app, _, _ := strings.Cut(r.front, "/")
	r.sight.Unlock()
	if isApp(app) { // "-": there is none at the moment
		s.App = app
	}
	return s, err
}

// tell takes the orders that an iPhone's screen program takes as well.
func (r *robot) tell(format string, args ...any) {
	switch format {
	case "show":
		r.paint.Show()
	case "keyframe":
		r.paint.Key()
	case "kbps %d":
		r.paint.Rate(args[0].(int))
	case "codec %s":
		r.paint.JPEG(args[0] == "jpeg")
	}
}

// show prepares the phone, and gives it to the visitor as soon as the app is open.
func (r *robot) show(ctx context.Context) (err error) {
	ctx, stop := context.WithCancelCause(ctx)
	var beside sync.WaitGroup
	defer func() {
		// A step that was stopped knows only that it was stopped.
		if cause := context.Cause(ctx); err != nil && cause != nil {
			err = cause
		}
		stop(nil)
		beside.Wait()
		if lost := r.kept.end(ctx, r.phone.TakeAtOnce, r.off, r.phone.Take); lost != nil {
			err = lost
		}
		// The machine is there for this one demo, so nobody needs what Android has not written down yet.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := r.phone.Stop(ctx, false); err != nil {
			r.log("the phone is not off: %v", err)
		}
	}()
	fetched, err := r.comesBack(ctx)
	if err != nil {
		return err
	}
	from := time.Now()
	if err := r.phone.Start(ctx); err != nil {
		if fetched && errors.Is(err, android.ErrNoStart) && ctx.Err() == nil {
			return r.kept.because(fmt.Errorf("%w: %w", keep.ErrUnreadable, err))
		}
		return err
	}
	r.hasTime(ctx, r.phone.Zone)
	beside.Go(func() { r.followsTime(ctx, r.phone.Zone) })
	if r.whole != nil {
		err = r.phone.Whole(ctx)
	} else if err = r.phone.Ours(ctx); err == nil {
		err = r.phone.Rest(ctx)
	}
	if err != nil {
		return err
	}
	if r.hand, err = r.phone.Look(ctx, android.Seen{Glass: r.sees, Front: r.isFront, Alive: r.isAlive}); err != nil {
		return err
	}
	r.log("the phone is ready: %.1f s", time.Since(from).Seconds())

	// What is in the app can read the key where this program began. By then the key has to be worth nothing.
	select {
	case <-r.line.Spent():
	case <-ctx.Done():
		return ctx.Err()
	}
	r.say(installing)
	seen := true
	if r.whole != nil {
		err = r.brings(ctx)
	} else {
		seen, err = r.opens(ctx)
	}
	if err != nil {
		return err
	}
	r.give(r)
	r.opened(seen)
	r.log("the visitor has the phone")

	beside.Go(func() {
		if err := r.paint.Run(ctx); err != nil {
			stop(err)
		}
	})
	beside.Go(func() { r.watch(ctx) })
	if r.shut {
		beside.Go(func() { r.isUnlocked(ctx) })
	}
	beside.Go(func() { r.act(ctx) })
	beside.Go(func() { r.answersAll(ctx) })
	beside.Go(func() { r.kept.inUse(ctx, r.phone.TakeInUse) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-r.hand.Ended:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
}

// opens puts the one app into the phone, and it on the glass.
func (r *robot) opens(ctx context.Context) (seen bool, err error) {
	if r.app, err = r.phone.Install(ctx, r.demo.app, r.work); err != nil {
		return false, err
	}
	r.hand.App(r.app.Package)
	// It may open whole the next time, and what is not in its order then goes, with its data.
	if !slices.Contains(r.before, r.app.Package) {
		r.before = append(r.before, r.app.Package)
	}
	r.phone.Listed = r.before
	r.say(launching)
	from := time.Now()
	if err := r.phone.Open(ctx, r.app, true); err != nil {
		return false, err
	}
	if r.kept != nil {
		r.kept.opened = true
	}
	seen = r.appears(ctx)
	r.log("the app has started: %.1f s", time.Since(from).Seconds())
	return seen, nil
}

// brings gives the phone of its owner the apps of the order, and no app but the home screen is on the glass. One that the phone does not take
// ends nothing: he has the others.
func (r *robot) brings(ctx context.Context) error {
	from := time.Now()
	if r.kept != nil {
		r.kept.opened = true // an app of his may have begun with Android
	}
	is, err := r.phone.All(ctx)
	if err != nil {
		return err
	}
	for _, app := range r.before {
		if !r.whole.has(app) && slices.Contains(is, app) {
			r.log("%s is not in the order any more: it goes, with its data", app)
			if err := r.phone.Remove(ctx, app); ctx.Err() != nil {
				return ctx.Err()
			} else if err != nil { // as one that he has made an administrator of the phone. The next opening tries again
				r.log("%s does not go: %v", app, err)
				r.phone.Listed = append(r.phone.Listed, app)
			}
		}
	}
	// An app that has gone since then gets a new icon when it comes back.
	r.phone.Placed = slices.DeleteFunc(r.phone.Placed, func(app string) bool { return !r.whole.has(app) || !slices.Contains(is, app) })
	var icons []string
	for _, one := range r.whole.apps {
		icons = append(icons, one.ID)
		if err := r.phone.Bring(ctx, one.ID, one.File, r.work); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.whole.refused(one, r.log, err)
		}
	}
	r.all = true
	r.kept.came(ctx)
	if err := r.phone.Icons(ctx, icons); ctx.Err() != nil {
		return ctx.Err()
	} else if err != nil { // they are in the list of all apps
		r.log("his apps are not on the home screen: %v", err)
	}
	r.log("the phone has its apps: %.1f s", time.Since(from).Seconds())
	r.say(launching)
	if shut, err := r.phone.Shut(ctx); err != nil {
		return err
	} else if shut {
		r.log("its owner has set a screen lock, and opens it himself")
		r.shut = true
		return nil
	}
	if err := r.phone.Home(ctx); err != nil {
		return err
	}
	r.isDrawn(ctx)
	return nil
}

// isDrawn sees to it that the home screen is not black. One that stays so ends nothing: its owner has the rest of the phone.
func (r *robot) isDrawn(ctx context.Context) {
	if err := r.phone.Drawn(ctx); err != nil && ctx.Err() == nil {
		r.log("the home screen may be black: %v", err)
	}
}

// isUnlocked is for a phone that has opened at the lock of its owner: its home screen begins when they have opened that.
func (r *robot) isUnlocked(ctx context.Context) {
	for each := time.NewTicker(time.Second); ; {
		select {
		case <-ctx.Done():
			return
		case <-each.C:
		}
		if shut, err := r.phone.Shut(ctx); err == nil && !shut {
			r.isDrawn(ctx)
			return
		}
	}
}

// comesBack gives the phone the data that it had the last time. fetched: there was some.
func (r *robot) comesBack(ctx context.Context) (fetched bool, err error) {
	if r.kept == nil {
		return false, nil
	}
	// The apps in the data begin with Android, so both keys have to be worth nothing before that.
	select {
	case <-r.line.Spent():
	case <-ctx.Done():
		return false, ctx.Err()
	}
	head, err := r.kept.fetch(ctx, keep.Android14, keep.RecipeAndroid)
	if err != nil || head == nil {
		return false, err
	}
	from := time.Now()
	r.phone.Signer, r.phone.Placed, r.phone.Grid, r.before = head.Signer, head.Placed, android.Grid(head.Grid), head.Apps
	if err := r.phone.Put(ctx, r.kept.file); err != nil {
		return false, r.kept.because(err)
	}
	r.log("the phone has it: %d things, %.1f MB, %.1f s", head.Things, float64(head.Bytes)/1e6, time.Since(from).Seconds())
	return true, nil
}

// off ends the phone so that its data can be taken. An app writes down what was done last when it leaves the glass, and Android what it has in
// its memory after a while or when it is told to, but not when its container ends: then the data is that of a phone whose battery has died.
func (r *robot) off(ctx context.Context) error {
	if r.whole != nil {
		if err := r.phone.Reached(ctx); err != nil {
			r.log("before the last save: %v", err)
		}
		if !r.all {
			r.log("it ends before it had all its apps: he has removed none")
		} else if is, err := r.phone.All(ctx); err != nil {
			r.log("which apps he has removed is not known: %v", err)
		} else {
			r.whole.gone(is)
		}
	}
	if shut, err := r.phone.Shut(ctx); err == nil && shut {
		r.log("its owner has not opened his screen lock, so no app of his has begun")
	} else if err := r.phone.Leave(ctx); err != nil {
		r.log("what the app writes when it leaves the glass may not be in this save: %v", err)
	}
	r.kept.still(ctx)
	r.phone.Writes(ctx, android.ToOrder)
	err := r.phone.Stop(ctx, true)
	if err == nil {
		return nil
	}
	r.log("the phone does not end by itself: %v", err)
	return r.phone.Stop(ctx, false)
}

func (r *robot) sees(g android.Glass) { r.paint.Take(g.Width, g.Height, g.Stride, g.Pixels) }

func (r *robot) isAlive(yes bool) {
	r.sight.Lock()
	r.runs = yes
	r.sight.Unlock()
	r.look()
}

func (r *robot) isFront(component string) {
	r.sight.Lock()
	r.front = component
	r.sight.Unlock()
	r.look()
}

func (r *robot) look() {
	select {
	case r.news <- struct{}{}:
	default:
	}
}

// here says whether the app has the glass, or something of Android that belongs to it, and whether it runs.
func (r *robot) here() (front, runs bool) {
	r.sight.Lock()
	defer r.sight.Unlock()
	if r.whole != nil { // all of it is his, and there is always something on the glass
		return true, true
	}
	return strings.HasPrefix(r.front, r.app.Package+"/") || android.Beside(r.front), r.runs
}

var toBeSeen = 15 * time.Second // after a start; another one in tests

// appears waits until the app is on the glass.
func (r *robot) appears(ctx context.Context) bool {
	for end := time.Now().Add(toBeSeen); time.Now().Before(end) && ctx.Err() == nil; wait(ctx, 50*time.Millisecond) {
		if front, runs := r.here(); front && runs {
			return true
		}
	}
	return false
}

// watch says when the app has stopped, and brings it back when the visitor has left it.
func (r *robot) watch(ctx context.Context) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.news:
		case <-tick.C:
			if _, changed := r.pace.again(time.Now()); changed {
				r.tune()
			}
		}
		r.mu.Lock()
		state := r.state
		r.mu.Unlock()
		front, runs := r.here()
		switch {
		case state == running && !runs:
			r.log("the app has stopped")
			r.say(appStopped)
		case state == appStopped && runs && front:
			r.log("the app is on the glass after all")
			r.say(running)
		case state == running && !front:
			r.left()
		}
	}
}

// left brings the app back: something else is on the glass, and that is not for the visitor.
func (r *robot) left() {
	now := time.Now()
	r.backs = slices.DeleteFunc(r.backs, func(at time.Time) bool { return now.Sub(at) > 10*time.Second })
	switch n := len(r.backs); {
	case n >= 5:
		r.log("the app does not stay on the glass")
		r.say(appStopped)
	case n > 0 && now.Sub(r.backs[n-1]) < time.Second: // it is still on its way
	default:
		r.backs = append(r.backs, now)
		r.hands.put(wire.Message{T: back})
	}
}

var androidKeys = map[string]int{
	"enter": android.Enter, "delete": android.Delete, "tab": android.Tab, "escape": android.Escape,
	"arrow-up": android.Up, "arrow-down": android.Down, "arrow-left": android.Left, "arrow-right": android.Right,
}

// his says whether what the visitor does is for the app: it has the glass, and nobody has said that it stopped.
func (r *robot) his() bool {
	r.mu.Lock()
	state := r.state
	r.mu.Unlock()
	front, runs := r.here()
	return state == running && front && runs
}

// act does what the visitor wants, one thing after the other.
func (r *robot) act(ctx context.Context) {
	var down [2]bool // fingers
	var hand time.Time
	for {
		m, err := r.hands.take(ctx)
		if err != nil {
			return
		}
		if m.T == "still" {
			if r.whole != nil {
				r.ask(m, hand)
			}
			continue
		}
		if m.T == "touch" && (m.ID < 0 || m.ID >= len(down)) {
			continue
		}
		// An app can open another program of the phone, and that one is not for him. Only a finger that was in the app is still lifted.
		// To turn the phone or to start the app again does nothing in that program.
		if lifts := m.T == "touch" && m.Phase == "up" && down[m.ID]; (m.T == "touch" || m.T == "text" || m.T == "key" || m.T == "button") && !lifts && !r.his() {
			continue
		}
		switch m.T {
		case "touch":
			if m.Phase == "down" || m.Phase == "move" || m.Phase == "up" {
				down[m.ID] = m.Phase != "up"
				r.hand.Touch(m.Phase, m.ID, m.X, m.Y)
			}
		case "text":
			r.write(m.Text)
		case "key":
			if code, ok := androidKeys[m.Key]; ok {
				r.hand.Key(code)
			} else if m.Key == "clear" {
				r.hand.Clear()
			}
		case "button":
			switch {
			case m.Name == "back":
				r.hand.Key(android.Back)
			case m.Name == "home" && r.whole != nil: // else there is none for him
				r.hand.Key(android.Home)
			}
		case back:
			if err := r.phone.Open(ctx, r.app, false); err != nil && ctx.Err() == nil {
				r.log("the app does not come back: %v", err)
			}
		case "rotate":
			if m.To == "landscape" || m.To == "portrait" {
				if err := r.phone.Turn(ctx, m.To == "landscape"); err != nil && ctx.Err() == nil {
					r.log("the phone does not turn: %v", err)
				}
			}
		case "restart":
			if r.whole != nil {
				r.say(running) // it is not about an app, and the page waits for this word
				continue
			}
			r.restart(ctx)
		case "link":
			r.openLink(ctx, m)
		case "start":
			r.startsApp(ctx, m, r.openApp)
		}
		hand = time.Now()
	}
}

// now is what is on the glass: the eye brings each change, so it is here already.
func (r *robot) now(context.Context) (*image.RGBA, error) {
	if is := r.paint.Now(); is != nil {
		return is, nil
	}
	return nil, errors.New("nothing has come from the phone yet")
}

// openApp opens an app of the phone, also one that came with Android or that its owner has installed himself.
func (r *robot) openApp(ctx context.Context, name string) error {
	if shut, err := r.phone.Shut(ctx); err != nil {
		return err
	} else if shut {
		return errors.New("its owner has set a screen lock, and has not opened it")
	}
	app, err := r.phone.Named(ctx, name)
	if errors.Is(err, android.ErrNoActivity) {
		return errNotThere
	}
	if err != nil {
		return err
	}
	return r.phone.Open(ctx, app, false)
}

// write types a text. The ends of its lines and fields are keys for an app, never letters.
func (r *robot) write(text string) {
	text = lineEnds.Replace(text)
	for text != "" {
		n := strings.IndexAny(text, "\n\t")
		switch {
		case n < 0:
			r.hand.Text(text)
			return
		case n > 0:
			r.hand.Text(text[:n])
		}
		if text[n] == '\n' {
			r.hand.Key(android.Enter)
		} else {
			r.hand.Key(android.Tab)
		}
		text = text[n+1:]
	}
}

// restart is as on an iPhone: what he presses before he hears how it went is this one.
func (r *robot) restart(ctx context.Context) {
	r.say(launching)
	err := r.phone.Open(ctx, r.app, true)
	seen := err == nil && r.appears(ctx)
	r.hands.forget("restart")
	switch {
	case err == nil:
		r.opened(seen)
	case ctx.Err() == nil:
		r.log("the app does not start again: %v", err)
		r.say(appStopped)
	}
}

func encoder(folder string) func(width, height, fps, kbps int) (paint.Encoder, error) {
	return func(width, height, fps, kbps int) (paint.Encoder, error) {
		e, err := h264.Open(filepath.Join(folder, h264.Library), width, height, fps, kbps)
		if err != nil {
			return nil, err // not an Encoder that is nil
		}
		return e, nil
	}
}
