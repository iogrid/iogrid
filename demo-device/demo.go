package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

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
}

type demo struct {
	settings
	begun time.Time
	out   *outbox
	pace  *pace
	hands *hands
	// letters types what has no key.
	letters *letters

	mu     sync.Mutex
	device string
	form   wire.Form
	codec  string
	wide   bool
	state  string
	phone  *phone
	pid    int
	screen *screen // nil as long as the visitor sees nothing
	number uint32
	did    int

	// Only act has these.
	inside bool      // the last thing went in through the program inside the phone
	last   time.Time // when that was
	pasted bool      // it is in the log that this program does not run
}

func newDemo(s settings) *demo {
	d := &demo{settings: s, begun: time.Now(), pace: newPace(), hands: newHands(), letters: newLetters(), device: "iPhone", state: booting, codec: "h264",
		// The size and codec that an iPhone 17 will have. The first picture brings the real ones.
		form: wire.Form{Width: 800, Height: longestSide, Codec: "avc1.640028"}}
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
		if err := d.show(ctx); err != nil {
			failed <- err
			cancel(err)
		}
	})
	err := d.connection(ctx)
	cancel(nil)
	all.Wait()
	sent, dropped, bytes := d.out.counts()
	d.log("over: %d pictures sent, %d left out, %d KB, %d events of the visitor", sent, dropped, bytes>>10, d.did)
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
	defer func() {
		// A step that was stopped knows only that it was stopped.
		if cause := context.Cause(ctx); err != nil && cause != nil {
			err = cause
		}
		stop(nil)
		beside.Wait()
	}()
	// Beside what comes before the phone. Without the screen program nothing of that is of use any more.
	screenProgram, lettersProgram := filepath.Join(d.work, "screen"), filepath.Join(d.work, "letters")
	compiled := make(chan struct{})
	beside.Go(func() {
		defer close(compiled)
		from := time.Now()
		var both sync.WaitGroup
		both.Go(func() {
			if err := compile(ctx, false, filepath.Join(d.sources, "screen.swift"), screenProgram, filepath.Join(d.reports, "compile.txt")); err != nil {
				stop(err)
			}
		})
		both.Go(func() {
			if err := compile(ctx, true, filepath.Join(d.sources, "letters.swift"), lettersProgram, filepath.Join(d.reports, "compile-letters.txt")); err != nil && ctx.Err() == nil {
				d.log("what is typed will go in from outside: %v", err)
			}
		})
		both.Wait()
		if ctx.Err() == nil {
			d.log("our programs are compiled: %.0f s", time.Since(from).Seconds())
		}
	})

	p := &phone{}
	if err := p.unpack(ctx, d.app, filepath.Join(d.work, "app")); err != nil {
		return err
	}
	from := time.Now()
	if err := makeCache(ctx); err != nil {
		// It costs time, not the demo.
		d.log("no shared cache of the libraries: %v", err)
	}
	d.log("shared cache of the libraries: %.0f s", time.Since(from).Seconds())
	// Alone the compiler needs 2 to 8 s. Beside a phone that starts it needed 49.
	<-compiled
	if ctx.Err() != nil {
		return ctx.Err()
	}

	from = time.Now()
	if err := p.begin(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	d.device, d.phone = p.name, p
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
	beside.Go(func() { installed <- p.install(ctx, 2*time.Minute) })
	if err := p.ready(ctx); err != nil {
		return err
	}
	close(up)
	d.log("%s has started: %.1f s", p.name, time.Since(from).Seconds())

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
	d.say(launching)
	from = time.Now()
	pid, err := p.launch(ctx)
	if err != nil {
		return err
	}
	d.log("the app has started: %.1f s", time.Since(from).Seconds())
	now := <-screens
	if now.err != nil {
		return now.err
	}
	s, ended := now.screen, now.ended

	d.mu.Lock()
	d.pid = pid
	d.mu.Unlock()
	d.give(s)
	d.say(running)
	d.log("the visitor has the phone")

	var all sync.WaitGroup
	defer all.Wait()
	visit, cancel := context.WithCancel(ctx)
	defer cancel()
	all.Go(func() { d.watch(visit) })
	all.Go(func() { d.act(visit) })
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

func (d *demo) openScreen(ctx context.Context, program string) (*screen, <-chan error, error) {
	return startScreen(ctx, program, d.phone.udid, d.pace.kbps(), d.newForm, d.picture)
}

// give lets the visitor see the phone and touch it.
func (d *demo) give(s *screen) {
	d.mu.Lock()
	d.screen = s
	codec, wide := d.codec, d.wide
	d.mu.Unlock()
	s.tell("kbps %d", d.pace.kbps())
	s.tell("codec %s", codec)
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

func (d *demo) newForm(f wire.Form) {
	d.mu.Lock()
	d.form = f
	hello := wire.Hello(f, scale, d.device)
	d.mu.Unlock()
	d.out.message(hello)
}

func (d *demo) picture(kind byte, key bool, data []byte) {
	d.number++ // only the reader of the screen comes here
	d.out.picture(wire.Picture(kind, key, d.number, uint64(time.Since(d.begun).Microseconds()), data), key)
}

func (d *demo) slower() {
	if kbps, changed := d.pace.less(time.Now()); changed {
		d.tell("kbps %d", kbps)
	}
}

// watch looks whether the app still runs, and whether the connection can carry more again.
func (d *demo) watch(ctx context.Context) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if kbps, changed := d.pace.again(time.Now()); changed {
			d.tell("kbps %d", kbps)
		}
		d.mu.Lock()
		ended := d.state == running && !alive(d.pid)
		stopped := d.state == appStopped
		if ended {
			d.state = appStopped
		}
		d.mu.Unlock()
		switch {
		case ended:
			d.log("the app has stopped")
			d.out.message(wire.State(appStopped))
		case stopped && n%6 == 0:
			// The visitor can open it from the home screen himself.
			if pid := d.phone.find(ctx); pid != 0 {
				d.back(pid)
			}
		}
	}
}

// back is when the app runs again. A restart may have been quicker.
func (d *demo) back(pid int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == appStopped {
		d.pid, d.state = pid, running
		d.out.message(wire.State(running))
	}
}

// act does what the visitor wants, one thing after the other.
func (d *demo) act(ctx context.Context) {
	for {
		m, err := d.hands.take(ctx)
		if err != nil {
			return
		}
		switch m.T {
		case "touch":
			if m.Phase == "down" || m.Phase == "move" || m.Phase == "up" {
				d.fromOutside(ctx, "touch %s %d %.5f %.5f", m.Phase, m.ID, m.X, m.Y)
			}
		case "text":
			d.write(ctx, m.Text)
		case "key":
			if key, ok := named[m.Key]; ok {
				d.press(ctx, key)
			}
		case "button":
			d.fromOutside(ctx, "home")
		case "rotate":
			d.mu.Lock()
			d.wide = m.To == "landscape"
			d.mu.Unlock()
			if m.To == "landscape" || m.To == "portrait" {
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
	// The program in the phone needs 4 ms for a letter and has 10 s for a line, also on a busy machine.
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

// fromInside is false when the program does not run. Then it has to go in from outside.
func (d *demo) fromInside(ctx context.Context, line string) bool {
	d.way(ctx, true)
	err := d.letters.do(ctx, line)
	if err == nil {
		d.inside, d.last = true, time.Now()
	} else if ctx.Err() == nil && !d.pasted {
		d.pasted = true
		d.log("what is typed goes in from outside: %v", err)
	}
	return err == nil || ctx.Err() != nil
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
	d.say(launching)
	pid, err := d.phone.launch(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.log("the app does not start again: %v", err)
			d.say(appStopped)
		}
		return
	}
	d.mu.Lock()
	d.pid = pid
	d.mu.Unlock()
	d.say(running)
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
		Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // the key is for this address only
	}
	end := time.Now().Add(d.again)
	for {
		conn, res, err := websocket.Dial(ctx, d.url, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{wire.Protocol},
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
			return nil, fmt.Errorf("no connection to the relay: %w", err)
		}
		wait(ctx, time.Second)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}

// serve sends and reads until one of the two ends.
func (d *demo) serve(ctx context.Context, conn *websocket.Conn) error {
	defer func() { _ = conn.CloseNow() }()
	d.mu.Lock()
	d.out.restart(wire.Hello(d.form, scale, d.device), wire.State(d.state))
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
			if err := send(ctx, conn, kind, p.data); err != nil {
				return
			}
		}
	}()
	err := d.read(ctx, conn)
	cancel()
	<-sending
	return err
}

func send(ctx context.Context, conn *websocket.Conn, kind websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return conn.Write(ctx, kind, data)
}

func (d *demo) read(ctx context.Context, conn *websocket.Conn) error {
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
		switch m.T {
		case "keyframe":
			d.tell("keyframe")
		case "quality":
			d.did++
			d.tell("kbps %d", d.pace.ask(m.Kbps))
		case "codec":
			d.did++
			if m.Want == "h264" || m.Want == "jpeg" {
				d.mu.Lock()
				d.codec = m.Want
				d.mu.Unlock()
				d.tell("codec %s", m.Want)
			}
		default:
			d.did++
			d.mu.Lock()
			has := d.screen != nil
			d.mu.Unlock()
			if has { // nobody can touch what he does not see
				d.hands.put(m)
			}
		}
	}
}
