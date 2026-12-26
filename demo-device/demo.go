package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/direct"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// The states of the contract.
const (
	booting    = "booting"
	installing = "installing"
	launching  = "launching"
	running    = "running"
	appStopped = "app_stopped"
)

// scale is how many points of the picture one point of the phone has.
const scale = 2

type settings struct {
	url, key string
	app      string // the zip
	sources  string // the folder with our programs in Swift
	work     string // an empty folder
	reports  string // the folder for all that the compiler says
	// again is how long a lost connection is tried again.
	again time.Duration
	kept  *stay // the data of a phone that stays, or nil
}

type demo struct {
	settings
	begun time.Time
	out   *outbox
	pace  *pace
	hands *hands
	// letters types what has no key.
	letters *letters

	// visit prepares the phone and gives it to the visitor: show for an iPhone, or the one for Android (android.go).
	visit func(context.Context) error

	mu      sync.Mutex
	device  wire.Device
	form    wire.Form
	codec   string
	wide    bool
	state   string
	phone   *phone
	pid     int
	dark    bool       // nothing is on the glass but the clock
	lit     time.Time  // since when something is
	looks   int        // how often that has changed
	began   [2]first   // the visitor's fingers; only act uses them
	glass   [2]onGlass // and those that iOS has
	unseen  bool       // the app runs, and for the visitor it has stopped: iOS does not show it
	screen  eye        // nil as long as the visitor sees nothing
	number  uint32
	did     int
	ways    *direct.Ways // of this connection to the relay (ways.go)
	goes    direct.Way   // by which of them the pictures go
	carries int          // kbit/s of the direct one

	telling sync.Mutex // so the last order to the screen about its rate or its codec is the right one

	spent     chan struct{} // closed when the relay has our hello
	spentOnce sync.Once
	sent      atomic.Int64 // when the last message to the relay was given to the system; in the time to come while it is not
	sign      string       // the file that says: the visitor sees the sign, not the app

	// Only act has these.
	inside bool      // the last thing went in through the program inside the phone
	last   time.Time // when that was
	pasted bool      // it is in the log that this program does not run
}

// eye makes the pictures. The orders for it: show, keyframe, kbps, codec, and those that only the iPhone's has.
type eye interface {
	tell(format string, args ...any)
}

func newDemo(s settings) *demo {
	d := &demo{settings: s, begun: time.Now(), pace: newPace(), hands: newHands(), letters: newLetters(), spent: make(chan struct{}), state: booting, codec: "h264",
		device: wire.Device{Name: "iPhone", Scale: scale, Direct: direct.Allowed()},
		// The size and codec that an iPhone 17 will have. The first picture brings the real ones.
		form: wire.Form{Width: 800, Height: longestSide, Codec: "avc1.42e028"}, sign: filepath.Join(s.work, "sign-is-seen")}
	d.visit = d.show
	if d.kept != nil {
		d.kept.log = d.log
	}
	d.out = newOutbox(d.slower, func() { d.tell("keyframe") })
	return d
}

func (d *demo) log(format string, args ...any) {
	log.Printf("+%4.0fs "+format, append([]any{time.Since(d.begun).Seconds()}, args...)...)
}

// run shows the app until the relay says that the demo is over.
func (d *demo) run(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// The connection comes first: the visitor sees what happens, and the key is used up before any
	// program that is not ours runs on this machine.
	failed := make(chan error, 1)
	var all sync.WaitGroup
	all.Go(func() {
		if err := d.visit(ctx); err != nil {
			failed <- err
			cancel(err)
		}
	})
	err := d.connection(ctx)
	cancel(nil)
	all.Wait()
	sent, dropped, bytes := d.out.counts()
	d.log("over: %d pictures sent through the relay, %d left out, %d KB, %d events of the visitor", sent, dropped, bytes>>10, d.did)
	select {
	case first := <-failed:
		if !errors.Is(first, context.Canceled) {
			return first
		}
	default:
	}
	return err
}

// show prepares the phone, and gives it to the visitor as soon as the app is open.
func (d *demo) show(ctx context.Context) (err error) {
	ctx, stop := context.WithCancelCause(ctx)
	var beside sync.WaitGroup
	p := &phone{}
	defer func() {
		// A step that was stopped knows only that it was stopped.
		if cause := context.Cause(ctx); err != nil && cause != nil {
			err = cause
		}
		stop(nil)
		beside.Wait()
		if lost := d.kept.end(ctx, p.takeAtOnce, func(ctx context.Context) error { return p.off(ctx, d.process()) }, p.take); lost != nil {
			err = lost
		}
	}()
	// Beside what comes before the phone. Without the screen program and the sign nothing of that is of use any more.
	screenProgram, lettersProgram, signProgram := filepath.Join(d.work, "screen"), filepath.Join(d.work, "letters"), filepath.Join(d.work, "sign")
	compiled := make(chan struct{})
	beside.Go(func() {
		defer close(compiled)
		from := time.Now()
		var three sync.WaitGroup
		for _, s := range sources {
			three.Go(func() {
				err := s.compile(ctx, d.sources, d.work, d.reports)
				switch {
				case err == nil || ctx.Err() != nil:
				case s.file == lettersSource:
					d.log("what is typed will go in from outside: %v", err)
				default:
					stop(err)
				}
			})
		}
		three.Wait()
		if ctx.Err() == nil {
			d.log("our programs are compiled: %.0f s", time.Since(from).Seconds())
		}
	})

	if err := p.unpack(ctx, d.app, filepath.Join(d.work, "app")); err != nil {
		return err
	}
	if p.mayTurn {
		d.log("the app names positions on its side, or none: the long sides of the glass are closed too")
	} else {
		d.log("the app names upright positions only: just the top of the glass is closed")
	}
	from := time.Now()
	if err := makeCache(ctx); err != nil && ctx.Err() == nil {
		// It costs time, not the demo.
		d.log("no shared cache of the libraries: %v", err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	d.log("shared cache of the libraries: %.0f s", time.Since(from).Seconds())
	if err := p.find(ctx); err != nil {
		return err
	}
	came := make(chan error, 1)
	var keeps *belongings
	if d.kept != nil {
		keeps = &belongings{work: d.work, log: d.log}
		beside.Go(func() { came <- d.comesBack(ctx, keeps, p.system) })
	} else {
		came <- nil
	}
	// Alone the compiler needs 2 to 8 s. Beside a phone that starts it needed 49.
	<-compiled
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if p.isNew {
		from = time.Now()
		if err := p.learn(ctx, d.log); err != nil {
			return err
		}
		d.log("the first start of this phone, for its list of programs: %.0f s", time.Since(from).Seconds())
	}
	from = time.Now()
	if err := d.close(ctx, p, signProgram); err != nil {
		return err
	}
	d.log("the visitor can use the app and nothing else of the phone: %.1f s", time.Since(from).Seconds())
	if err := <-came; err != nil {
		return err
	}
	p.keeps = keeps // each start from here on begins with the data
	from = time.Now()
	if err := p.begin(ctx); err != nil {
		return d.kept.because(err)
	}
	d.mu.Lock()
	d.device.Name, d.phone = p.name, p
	d.mu.Unlock()
	d.log("%s is on: %.1f s", p.name, time.Since(from).Seconds())

	// The screen program needs up to 34 s on a machine that has all its processors in use, and most of
	// that it needs no iOS for. So it begins now, and the app does not wait for it.
	up := make(chan struct{}) // iOS is ready for apps
	type opened struct {
		screen *screen
		ended  <-chan error
		err    error
	}
	screens := make(chan opened, 1)
	beside.Go(func() {
		from := time.Now()
		var o opened
		o.screen, o.ended, o.err = d.openScreen(ctx, screenProgram)
		select {
		case <-up:
		case <-ctx.Done():
		}
		if o.err != nil && ctx.Err() == nil {
			d.log("too early for the screen: %v", o.err)
			o.screen, o.ended, o.err = d.openScreen(ctx, screenProgram)
		}
		if o.err == nil {
			o.screen.tell("connect")
			d.log("the screen is open: %.1f s", time.Since(from).Seconds())
		}
		screens <- o
	})
	beside.Go(func() {
		select {
		case <-up:
		case <-ctx.Done():
		}
		from := time.Now()
		if err := d.letters.start(ctx, p.udid, lettersProgram); err == nil {
			d.log("letters can be typed: %.1f s", time.Since(from).Seconds())
		} else if ctx.Err() == nil {
			d.log("what is typed will go in from outside: %v", err)
		}
	})
	// iOS takes an app before it has finished its own start. That start keeps all processors busy for a
	// minute, and an install behind it took 22 s of the visitor's time.
	installed := make(chan error, 1)
	beside.Go(func() {
		// From here on iOS may start what is in the app, and that can read the key where this program began. By then
		// the key has to be worth nothing.
		select {
		case <-d.spent:
			installed <- p.install(ctx, 2*time.Minute)
		case <-ctx.Done():
			installed <- ctx.Err()
		}
	})
	if err := p.ready(ctx); err != nil {
		return err
	}
	said, err := p.names(ctx, soon)
	d.keep(said)
	if errors.Is(err, errForgot) && !p.isNew {
		d.log("this phone ran before and names no Safari: it is erased, and has its first start once more")
		if said, err = d.anew(ctx, p, signProgram, installed); err == nil {
			beside.Go(func() { installed <- p.install(ctx, 5*time.Minute) })
		}
		d.keep(said)
	}
	if err != nil && (said == "" || errors.Is(err, errForgot)) {
		return fmt.Errorf("%w: the phone does not say which programs it has: %w", errOpen, err)
	}
	close(up)
	d.log("%s has started: %.1f s", p.name, time.Since(from).Seconds())
	proved := make(chan error, 1)
	beside.Go(func() {
		from := time.Now()
		err := p.proof(ctx, said, d.sign)
		if err == nil {
			d.log("the phone shows the sign for Safari: %.1f s", time.Since(from).Seconds())
		}
		proved <- err
	})

	d.say(installing)
	if err := <-installed; err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d.log("the app did not get in while iOS started: %v", err)
		if err := p.install(ctx, 5*time.Minute); err != nil {
			return err
		}
	}
	d.log("the app is installed: %.1f s", time.Since(from).Seconds())
	if err := <-proved; err != nil {
		return err
	}
	if err := p.moveIn(ctx); err != nil {
		return fmt.Errorf("the app does not get what it had: %w", err)
	}
	d.say(launching)
	from = time.Now()
	pid, err := p.launch(ctx)
	if err != nil {
		return err
	}
	if d.kept != nil {
		d.kept.opened = true
	}
	d.log("the app has started: %.1f s", time.Since(from).Seconds())
	started := time.Now()
	now := <-screens
	if now.err != nil {
		return now.err
	}
	s, ended := now.screen, now.ended

	d.mu.Lock()
	d.pid = pid
	d.mu.Unlock()
	_ = os.Remove(d.sign) // that was the proof
	wait(ctx, toSettle-time.Since(started))
	seen := d.appears(ctx, d.comeBack)
	d.give(s)
	d.opened(seen)
	d.log("the visitor has the phone")

	var all sync.WaitGroup
	defer all.Wait()
	visit, cancel := context.WithCancel(ctx)
	defer cancel()
	all.Go(func() {
		if err := d.watch(visit); err != nil {
			stop(err)
		}
	})
	all.Go(func() { d.act(visit) })
	all.Go(func() { d.landings(visit) })
	all.Go(func() { d.kept.inUse(visit, p.takeInUse) })
	for tries := 0; ; tries++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ended:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if tries == 5 {
				return err
			}
			d.log("%v; it starts again", err)
			if s, ended, err = d.openScreen(ctx, screenProgram); err != nil {
				return err
			}
			s.tell("connect")
			d.give(s)
		}
	}
}

// comesBack fetches what the phone had the last time.
func (d *demo) comesBack(ctx context.Context, keeps *belongings, system string) error {
	select { // what the relay has to know of us first, as for the app itself
	case <-d.spent:
	case <-ctx.Done():
		return ctx.Err()
	}
	head, err := d.kept.fetch(ctx, keep.RecipeIPhone, system)
	if err != nil || head == nil {
		return err
	}
	keeps.file, keeps.groups = d.kept.file, head.Groups
	d.log("the phone gets %d things, %.1f MB", head.Things, float64(head.Bytes)/1e6)
	return nil
}

// keep puts iOS's list of its programs into the results of the order.
func (d *demo) keep(list string) {
	if list == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(d.reports, "listapps.txt"), []byte(list), 0o644); err != nil {
		d.log("the list of the phone could not be kept: %v", err)
	}
}

// close covers the other programs of the phone. The list of them is a result of the order.
func (d *demo) close(ctx context.Context, p *phone, signProgram string) error {
	if err := os.WriteFile(filepath.Join(d.reports, "closed.txt"), list(p), 0o644); err != nil {
		d.log("the list of what is closed could not be kept: %v", err)
	}
	sign, err := os.ReadFile(signProgram)
	if err != nil {
		return fmt.Errorf("%w: %w", errOpen, err)
	}
	return cover(ctx, p.others, sign, d.sign)
}

func (d *demo) openScreen(ctx context.Context, program string) (*screen, <-chan error, error) {
	return startScreen(ctx, program, d.phone.udid, d.pace.kbps(), d.said, d.picture)
}

// give lets the visitor see the phone and touch it.
func (d *demo) give(s eye) {
	d.mu.Lock()
	d.screen = s
	wide := d.wide
	d.mu.Unlock()
	d.tune()
	d.paint()
	if wide {
		s.tell("turn landscape")
	}
	s.tell("show")
}

// tell passes an order on to the phone, when the visitor has it already.
func (d *demo) tell(format string, args ...any) {
	d.mu.Lock()
	s := d.screen
	d.mu.Unlock()
	if s != nil {
		s.tell(format, args...)
	}
}

func (d *demo) say(state string) {
	d.mu.Lock()
	d.state = state
	d.mu.Unlock()
	d.out.message(wire.State(state))
}

func (d *demo) said(h heard) {
	d.mu.Lock()
	if h.Dark != nil {
		d.dark = *h.Dark
		if !d.dark {
			d.lit = time.Now()
		}
		d.looks++
		if d.looks <= 10 {
			d.log("on the glass is something: %t", !d.dark)
		}
		d.mu.Unlock()
		return
	}
	d.form = h.Form
	hello := wire.Hello(h.Form, d.device)
	d.mu.Unlock()
	d.out.message(hello)
}

func (d *demo) picture(kind byte, key bool, data []byte) {
	d.number++ // only the reader of the screen comes here
	if !d.shows(kind, key, data) {
		return
	}
	d.out.picture(wire.Picture(kind, key, d.number, uint64(time.Since(d.begun).Microseconds()), data), key)
}

func (d *demo) slower() {
	if _, changed := d.pace.less(time.Now()); changed {
		d.tune()
	}
}

// toRead is how long the visitor has for the words of the sign.
const toRead = 3 * time.Second

// back is a message of our own in the queue of the visitor's: the app comes to the front again.
const back = "back"

// watch looks whether the app still runs, whether the visitor sees the sign, and whether the connection can carry more again.
// When the phone is not closed any more the demo is over.
func (d *demo) watch(ctx context.Context) error {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var seen time.Time // the sign, for the first time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		if err := d.phone.stillClosed(); err != nil {
			return err
		}
		if _, changed := d.pace.again(time.Now()); changed {
			d.tune()
		}
		d.mu.Lock()
		ended := d.state == running && !alive(d.pid)
		if ended {
			d.state = appStopped
		}
		late := d.unseen && d.open() && alive(d.pid)
		d.mu.Unlock()
		if ended {
			d.log("the app has stopped")
			d.out.message(wire.State(appStopped))
		}
		if late {
			d.log("the app is on the glass after all")
			d.opened(true)
		}
		switch err := os.Remove(d.sign); {
		case err == nil && seen.IsZero():
			d.log("something led out of the app, to the sign")
			seen = time.Now()
		case !seen.IsZero() && time.Since(seen) >= toRead:
			seen = time.Time{}
			d.hands.put(wire.Message{T: back})
		}
	}
}

// process is that of the app.
func (d *demo) process() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pid
}

// inApp is false when the app has ended: then the home screen is there, and that is not for the visitor.
func (d *demo) inApp() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state == running && alive(d.pid)
}

// comeBack brings the app to the front, as it was.
func (d *demo) comeBack(ctx context.Context) {
	for range 3 {
		pid, err := d.phone.open(ctx, 30*time.Second, d.phone.udid, d.phone.bundle)
		if err == nil {
			d.mu.Lock()
			d.pid = pid
			d.mu.Unlock()
			return
		}
		if ctx.Err() != nil {
			return
		}
		d.log("the app does not come back: %v", err)
	}
}

// act does what the visitor wants, one thing after the other.
func (d *demo) act(ctx context.Context) {
	var down [2]bool // fingers
	for {
		m, err := d.hands.take(ctx)
		if err != nil {
			return
		}
		if m.T == "touch" && (m.ID < 0 || m.ID >= len(down)) {
			continue
		}
		// Behind the app is the home screen, and that is not for him. Only a finger that was in the app is still lifted.
		if lifts := m.T == "touch" && m.Phase == "up" && down[m.ID]; m.T != "restart" && !lifts && !d.inApp() {
			continue
		}
		switch m.T {
		case "touch":
			if m.Phase == "down" || m.Phase == "move" || m.Phase == "up" {
				down[m.ID] = m.Phase != "up"
				d.touch(ctx, &d.began[m.ID], m)
			}
		case "text":
			d.write(ctx, m.Text)
		case "key":
			if key, ok := named[m.Key]; ok {
				d.press(ctx, key)
			}
		case "button":
			// There is no home screen for him. He sees the sign, which says so, and then the app again.
			if m.Name == "home" {
				if _, err := d.phone.open(ctx, 30*time.Second, d.phone.udid, safari); err != nil && ctx.Err() == nil {
					d.log("there is no sign: %v", err)
				}
			}
		case held:
			d.rests(ctx, &d.began[m.ID], m.ID)
		case back:
			d.comeBack(ctx)
		case "rotate":
			d.mu.Lock()
			d.wide = m.To == "landscape"
			d.mu.Unlock()
			if m.To == "landscape" || m.To == "portrait" {
				d.glass = [2]onGlass{} // the screen program forgets them, too
				d.fromOutside(ctx, "turn %s", m.To)
			}
		case "restart":
			d.restart(ctx)
		}
	}
}

// An app needs a moment for each key and for a paste.
const (
	betweenKeys = 12 * time.Millisecond
	betweenWays = 40 * time.Millisecond
	afterPaste  = 250 * time.Millisecond
	// The program in the phone needs 4 ms for a letter and has 30 s for a line (letters.go), also on a busy machine.
	longestLine = 200
)

// Fingers and buttons go into the phone from outside, all that is typed through the program inside it. The
// two ways know nothing of each other, so when it changes, what went before gets a moment to arrive.
func (d *demo) way(ctx context.Context, inside bool) {
	if d.inside != inside {
		wait(ctx, betweenWays-time.Since(d.last))
	}
}

func (d *demo) fromOutside(ctx context.Context, format string, args ...any) {
	d.way(ctx, false)
	d.tell(format, args...)
	d.inside, d.last = false, time.Now()
}

// fromInside is false when the program does not run. Then it has to go in from outside. A line that the program had must not:
// it would be there twice.
func (d *demo) fromInside(ctx context.Context, line string) bool {
	d.way(ctx, true)
	err := d.letters.do(ctx, line)
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, errNoLetters):
		if !d.pasted {
			d.pasted = true
			d.log("what is typed goes in from outside: %v", err)
		}
		return false
	case err != nil:
		d.log("something that was typed may not be there as a whole: %v", err)
	}
	d.inside, d.last = true, time.Now()
	return true
}

func (d *demo) press(ctx context.Context, key int) {
	if !d.fromInside(ctx, fmt.Sprintf("key %d", key)) {
		d.fromOutside(ctx, "press %d 0", key)
	}
}

var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// write types a text. The ends of its lines and fields are keys for an app, never letters.
func (d *demo) write(ctx context.Context, text string) {
	letters := []rune(lineEnds.Replace(text))
	for len(letters) > 0 && ctx.Err() == nil {
		n := slices.IndexFunc(letters, func(r rune) bool { return r == '\n' || r == '\t' })
		switch {
		case n == 0 && letters[0] == '\n':
			d.press(ctx, enterKey)
			n = 1
		case n == 0:
			d.press(ctx, tabKey)
			n = 1
		default:
			if n < 0 {
				n = len(letters)
			}
			n = min(n, longestLine)
			d.writeLine(ctx, string(letters[:n]))
		}
		letters = letters[n:]
	}
}

func (d *demo) writeLine(ctx context.Context, text string) {
	if d.fromInside(ctx, fmt.Sprintf("text %x", text)) {
		return
	}
	if keys, ok := strokes(text); ok {
		for _, key := range keys {
			d.fromOutside(ctx, "press %d %d", key.usage, key.held)
			wait(ctx, betweenKeys)
		}
		return
	}
	if err := d.phone.paste(ctx, text); err != nil {
		if ctx.Err() == nil {
			d.log("a text did not get into the phone: %v", err)
		}
		return
	}
	d.fromOutside(ctx, "press %d %d", pasteKey.usage, pasteKey.held)
	wait(ctx, afterPaste) // the app reads it only now
}

func (d *demo) restart(ctx context.Context) {
	d.mu.Lock()
	d.unseen = false
	d.mu.Unlock()
	d.say(launching)
	if err := d.startAgain(ctx); err != nil {
		if ctx.Err() == nil {
			d.log("the app does not start again: %v", err)
			d.say(appStopped)
		}
		return
	}
	d.opened(d.appears(ctx, func(ctx context.Context) { _ = d.startAgain(ctx) }, d.comeBack))
}

// startAgain ends the app and starts it from its beginning, in two steps. When the app ends while iOS has a page of another program
// over it, as the photo picker's "Learn more", iOS takes the page away and starts the app again by itself. Only then it clears up
// after the one that has ended, and with that takes away what the new one is shown in: that one runs, the glass is black but for
// the clock, and no touch gets to it, for as long as nobody ends it (iOS 26.5, read in its log three times of three). iOS was
// through with that 0.6 s after the end. The second step ends that one as well, and what it starts is shown.
func (d *demo) startAgain(ctx context.Context) error {
	d.phone.end(ctx)
	wait(ctx, toEnd)
	pid, err := d.phone.launch(ctx)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.pid = pid
	d.mu.Unlock()
	wait(ctx, toSettle)
	return nil
}

// After toEnd iOS is through with the end of an app. For toSettle after a start the glass still shows what was there before. After
// toAppear without the app something is done. From the first thing on a black glass iOS needs up to toOpen to open the app: before
// that no touch gets to it.
var (
	toEnd    = 800 * time.Millisecond // others in tests
	toSettle = 1500 * time.Millisecond
	toAppear = 2 * time.Second
	toOpen   = time.Second
)

// open says that something is on the glass, and not only since a moment ago; with the lock.
func (d *demo) open() bool { return !d.dark && time.Since(d.lit) >= toOpen }

// appears waits until something is on the glass. When it takes too long there are helps, the first one is that which has helped
// before. An app that has ended has nothing to show; that is for watch.
func (d *demo) appears(ctx context.Context, helps ...func(context.Context)) bool {
	for n := 0; ; n++ {
		dark := true
		var lit time.Time // something was there after this start; what blinks on black does not begin anew each time
		for end := time.Now().Add(toAppear); !dark || time.Now().Before(end); wait(ctx, 50*time.Millisecond) {
			d.mu.Lock()
			dark = d.dark
			if !dark && lit.IsZero() {
				lit = time.Now()
			}
			seen := d.open() || !alive(d.pid) || !dark && time.Since(lit) >= toOpen
			d.mu.Unlock()
			if seen || ctx.Err() != nil {
				if n > 0 {
					d.log("the app is on the glass, helps: %d", n)
				}
				return true
			}
		}
		if n == len(helps) {
			d.log("the app runs, and iOS does not show it")
			return false
		}
		d.log("the app has started, and nothing is on the glass")
		helps[n](ctx)
	}
}

// opened says how a start has ended. The sentence that the visitor has for an app that has stopped is the right one for an app
// that he does not see, too: start it again. When it comes all the same, watch says that it runs.
func (d *demo) opened(seen bool) {
	d.mu.Lock()
	d.unseen = !seen
	d.mu.Unlock()
	if seen {
		d.say(running)
	} else {
		d.say(appStopped)
	}
}

func wait(ctx context.Context, long time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(long):
	}
}

// The connection.

var errOver = errors.New("the demo is over")

// connection holds the socket until the demo is over. The relay takes a device once: when it has said
// hello, another try only helps when the relay itself has asked for it.
func (d *demo) connection(ctx context.Context) error {
	for {
		conn, err := d.connect(ctx)
		if errors.Is(err, errOver) {
			return nil
		}
		if err != nil {
			return err
		}
		d.log("connected")
		err = d.serve(ctx, conn)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch code := websocket.CloseStatus(err); code {
		case websocket.StatusNormalClosure:
			return nil
		case -1, websocket.StatusGoingAway, websocket.StatusServiceRestart, websocket.StatusTryAgainLater, websocket.StatusInternalError:
			d.log("the connection is lost, another try")
		default:
			return fmt.Errorf("the relay has ended the connection: code %d", code)
		}
	}
}

func (d *demo) connect(ctx context.Context) (*websocket.Conn, error) {
	// What waits in the memory of the system cannot be dropped any more. So there is little of it.
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, _ string, c syscall.RawConn) error {
		var set error
		err := c.Control(func(fd uintptr) { set = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 128<<10) })
		return errors.Join(err, set)
	}}
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: handshake},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // the key is for this address only
	}
	end := time.Now().Add(d.again)
	for {
		conn, res, err := websocket.Dial(ctx, d.url, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{wire.Protocol}, OnPingReceived: d.answers,
			HTTPHeader: http.Header{"Authorization": {"Bearer " + d.key}}})
		if err == nil {
			conn.SetReadLimit(wire.MaxMessage)
			return conn, nil
		}
		if res != nil {
			switch {
			case res.StatusCode == http.StatusGone:
				return nil, errOver
			case res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests:
				return nil, fmt.Errorf("the relay does not take this device: %d", res.StatusCode)
			}
		}
		if time.Now().After(end) {
			return nil, fmt.Errorf("no connection to the relay: %s", why(err, res))
		}
		wait(ctx, time.Second)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}

// handshake is how long the relay may think about a connection.
var handshake = 10 * time.Second // another one in tests

// why is the reason without the addresses that an error of the network names: the maker of the app reads the log.
func why(err error, res *http.Response) string {
	var number syscall.Errno
	var name *net.DNSError
	var late net.Error
	var trust *tls.CertificateVerificationError
	switch {
	case res != nil:
		return res.Status
	case errors.As(err, &trust):
		return "its certificate is not good"
	case errors.As(err, &name):
		return "its name is not known"
	case errors.As(err, &number):
		return number.Error()
	case errors.As(err, &late) && late.Timeout():
		return "no answer in time"
	}
	return "it does not speak as it should"
}

// serve sends and reads until one of the two ends.
func (d *demo) serve(ctx context.Context, conn *websocket.Conn) error {
	defer func() { _ = conn.CloseNow() }()
	d.mu.Lock()
	d.out.restart(wire.Hello(d.form, d.device), wire.State(d.state))
	d.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sending := make(chan struct{})
	go func() {
		defer close(sending)
		defer cancel()
		for {
			p, err := d.out.take(ctx)
			if err != nil {
				return
			}
			kind := websocket.MessageText
			if p.picture {
				kind = websocket.MessageBinary
			}
			if err := d.send(ctx, conn, kind, p.data); err != nil {
				return
			}
			d.spentOnce.Do(func() { close(d.spent) }) // the first one is our hello
		}
	}()
	ways, end := d.reach()
	err := d.read(ctx, conn, ways)
	end()
	cancel()
	<-sending
	return err
}

// pictureTime is for one message. A relay that takes a picture so slowly shows the visitor nothing any more.
var pictureTime = 20 * time.Second // another one in tests

// send gives the relay one message, a picture in parts: then a short word of the library gets in between.
func (d *demo) send(ctx context.Context, conn *websocket.Conn, kind websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, pictureTime)
	defer cancel()
	d.sent.Store(math.MaxInt64)
	defer func() { d.sent.Store(time.Now().UnixNano()) }()
	w, err := conn.Writer(ctx, kind)
	if err != nil {
		return err
	}
	for part := range slices.Chunk(data, 16<<10) {
		if _, err := w.Write(part); err != nil {
			return err
		}
	}
	return w.Close()
}

// answers says whether the relay gets an answer to its ping. The library ends the connection when the answer is not on its
// way within 5 s, and on a slow line that is full of pictures it may not be. But for the relay a device that sends is there
// (contract, "silence"). So as long as something goes out, that is the answer.
func (d *demo) answers(context.Context, []byte) bool {
	d.mu.Lock()
	ways := d.ways
	d.mu.Unlock()
	if ways != nil {
		ways.Heard()
	}
	return time.Now().UnixNano()-d.sent.Load() > int64(5*time.Second)
}

func (d *demo) read(ctx context.Context, conn *websocket.Conn, ways *direct.Ways) error {
	for {
		kind, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		m, err := wire.Read(raw)
		if err != nil || kind != websocket.MessageText {
			d.log("a message that is none")
			continue
		}
		if ways.Relayed(m) { // all that he does with the phone, and what is about the direct way
			continue
		}
		switch m.T {
		case "keyframe":
			d.tell("keyframe")
		case "quality":
			d.mu.Lock()
			d.did++
			d.mu.Unlock()
			d.pace.ask(m.Kbps)
			d.tune()
		case "codec":
			if m.Want == "h264" || m.Want == "jpeg" {
				d.mu.Lock()
				d.did++
				d.codec = m.Want
				d.mu.Unlock()
				d.paint()
			}
		default:
			d.log("a message that is none")
		}
	}
}
