// made-up-device stands in for the program that shows an iPhone app (docs/contracts/demo-v1),
// so that everything around it can be tested without a Mac. It takes the same settings from
// the order, plays a recording, and answers what a visitor does with another part of it:
//
//	start  the app, something moves
//	tapped after a tap
//	typed  after a text or a key
//	home   after the Home button
//	wide   after a turn
//
// With an .apk for its app it is a phone with Android: Back leads to `start`, and Home does nothing.
//
// A phone that stays goes on with the part that it showed at its last save (stay.go).
//
// The phone of its owner (whole.go) begins at `home`, on Android too. A tap there opens the app, with the part that it showed last, if there
// is one to be seen.
//
// A restart takes its time, as on a Mac: the old part goes on until the app is there again, and
// what the visitor does meanwhile is done after it.
//
// It comes back when its line breaks, as the real one does and with the same code (internal/line), and goes on where it was.
// With MADE_UP_COMES_BACK=no it is a program from before that.
//
// The direct way to the visitor is the real one (internal/direct). For a browser on the same machine
// this program and demo-gateway have to be built with the tag demo_inner.
//
// The recording is coordinator/services/demo-gateway/testdata/recording.bin, made by
// web/tests/demo/record.mjs. It has each part in H.264 and JPEG.
// What the visitor does is printed as a number of events, never as itself: the maker of an
// app can read the log.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/direct"
	"github.com/iogrid/iogrid/demo-device/internal/line"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// opensFor is how long the app needs to start again. A Mac was measured with 3 to 11 s.
const opensFor = 5 * time.Second

type part struct {
	Name string `json:"name"`
	wire.Form
	FPS   int   `json:"fps"`
	Sizes []int `json:"sizes"`
	Keys  []int `json:"keys"` // which of them are key frames; the first one is

	frames [][]byte
}

// The file is one line of JSON, then the pictures one after the other.
func open(file string) (map[string]*part, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	head, data, ok := bytes.Cut(raw, []byte("\n"))
	var parts []*part
	if err := json.Unmarshal(head, &parts); err != nil || !ok {
		return nil, fmt.Errorf("%s is no recording: %w", file, err)
	}
	all := map[string]*part{}
	for _, p := range parts {
		for _, size := range p.Sizes {
			if size > len(data) {
				return nil, fmt.Errorf("%s is cut off", file)
			}
			p.frames = append(p.frames, data[:size])
			data = data[size:]
		}
		all[p.Name+" "+p.kind()] = p
	}
	return all, nil
}

func (p *part) kind() string {
	if p.Codec == "jpeg" {
		return "jpeg"
	}
	return "h264"
}

// device is what the visitor sees. Only the loop in run touches it: all others put a step into one of its rows.
type device struct {
	conn  *websocket.Conn
	line  *line.Line
	state string
	ways  *direct.Ways
	parts map[string]*part
	name  string
	kind  string // that goes out
	asked string // by the page: h264, jpeg
	goes  direct.Way
	next  int
	shown uint32
	begun time.Time
	did   int
	types bool // the keyboard is there

	stay    *stay            // nil when nothing of it is kept
	whole   *whole           // nil when it is locked to its app
	saves   <-chan time.Time // something was done since the last save
	opened  <-chan time.Time // the app starts again, and is there then
	visitor row              // what he does, one after the other
	between row              // what the two ways have to say
	android bool
}

type step func(context.Context) error

// row lets nobody wait who puts something into it.
type row struct {
	mu   sync.Mutex
	all  []step
	more chan struct{}
}

func newRow() row { return row{more: make(chan struct{}, 1)} }

func (r *row) put(s step) {
	r.mu.Lock()
	r.all = append(r.all, s)
	r.mu.Unlock()
	r.wake()
}

func (r *row) wake() {
	select {
	case r.more <- struct{}{}:
	default:
	}
}

// do takes the next step, after a word from more. The word can come late, for a step that is done already.
func (r *row) do(ctx context.Context) error {
	r.mu.Lock()
	if len(r.all) == 0 {
		r.mu.Unlock()
		return nil
	}
	s := r.all[0]
	r.all = r.all[1:]
	left := len(r.all)
	r.mu.Unlock()
	if left > 0 {
		r.wake()
	}
	return s(ctx)
}

// reached is what the direct way needs of a phone (direct.Phone).
type reached struct{ d *device }

func (r reached) Do(m wire.Message) {
	r.d.visitor.put(func(ctx context.Context) error { return r.d.answer(ctx, m) })
}
func (r reached) Rate(int) {} // the recording is as it is

func (r reached) Say(message []byte) {
	r.d.between.put(func(ctx context.Context) error { return r.d.say(ctx, message) })
}

func (r reached) KeyFrame() {
	r.d.between.put(func(context.Context) error {
		r.d.next = 0
		return nil
	})
}

func (r reached) Way(to direct.Way) {
	r.d.between.put(func(ctx context.Context) error {
		r.d.goes = to
		if to == direct.Direct {
			return nil
		}
		return r.d.paint(ctx)
	})
}

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		log.Fatal("made-up device: ", err)
	}
}

func run() error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	parts, err := open(cmp.Or(os.Getenv("DEMO_RECORDING"), filepath.Join(filepath.Dir(program), "recording.bin")))
	if err != nil {
		return err
	}
	app := os.Getenv("DEMO_APP")
	whole, err := newWhole(os.Getenv("DEMO_HOME"), os.Getenv("DEMO_APPS"), app)
	if err != nil {
		return err
	}
	if info, err := os.Stat(app); (whole == nil || len(whole.apps) > 0) && (err != nil || info.Size() == 0) {
		return fmt.Errorf("DEMO_APP: there is no app at %q", app)
	}
	seconds, err := strconv.Atoi(os.Getenv("DEMO_SECONDS"))
	if err != nil {
		return errors.New("DEMO_SECONDS is not a number")
	}
	address, phoneKey := os.Getenv("PHONE_DATA_URL"), os.Getenv("PHONE_KEY")
	if err := os.Unsetenv("PHONE_KEY"); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	ctx, cancelTime := context.WithTimeout(ctx, time.Duration(seconds+60)*time.Second)
	defer cancelTime()

	d := &device{parts: parts, name: "start", kind: "h264", asked: "h264", begun: time.Now(), visitor: newRow(), between: newRow(),
		android: filepath.Ext(app) == ".apk", state: "running", line: line.New(os.Getenv("DEMO_URL"), os.Getenv("DEMO_DEVICE_KEY"), 20*time.Second)}
	if d.whole = whole; whole != nil {
		d.name = "home"
	}
	d.ways = direct.New(reached{d}, func(format string, args ...any) { log.Printf("made-up device: "+format, args...) })
	defer d.ways.Close()
	err = d.lives(ctx, address, phoneKey)
	if d.stay != nil { // whatever has ended it, it is saved
		err = errors.Join(err, d.stay.end(context.WithoutCancel(ctx), d))
	}
	return err
}

// lives until the visit is over, on as many connections as that takes.
func (d *device) lives(ctx context.Context, address, phoneKey string) (err error) {
	for {
		d.conn, err = d.line.Connect(ctx, func(context.Context, []byte) bool {
			d.ways.Heard()
			return true
		})
		if errors.Is(err, line.ErrOver) {
			return nil
		}
		if err != nil {
			return err
		}
		log.Print("made-up device: connected")
		if d.stay == nil {
			if d.stay, err = stays(ctx, address, phoneKey); err != nil {
				return err
			}
			if d.stay != nil && d.parts[d.stay.data.Shows+" "+d.kind] != nil && d.whole == nil {
				d.name = d.stay.data.Shows
			}
		}
		if d.whole != nil && d.whole.has == nil {
			if d.stay != nil {
				d.whole.begins(d.stay.data.Shows, d.stay.data.Apps)
				if err := d.stay.Came(ctx, d.whole.refused()); err != nil {
					return err
				}
			} else {
				d.whole.begins("", nil)
			}
		}
		err = d.serve(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		again, err := line.Again(err)
		if !again || os.Getenv("MADE_UP_COMES_BACK") == "no" {
			return err
		}
		log.Print("made-up device: the connection is lost, another try")
		d.ways.Lost()
		d.line.Pause(ctx)
	}
}

// serve is one connection.
func (d *device) serve(ctx context.Context) error {
	var here wire.Line
	if os.Getenv("MADE_UP_COMES_BACK") != "no" {
		here = d.line.Next()
	}
	if err := errors.Join(d.say(ctx, wire.FirstHello(d.part().Form, d.phone(), here)), d.say(ctx, wire.State(d.state))); err != nil {
		return err
	}
	d.line.Greeted()
	d.next = 0
	d.ways.Back()
	ended, read := make(chan error, 1), make(chan struct{})
	defer func() {
		_ = d.conn.CloseNow()
		<-read
	}()
	go func() {
		defer close(read)
		for {
			_, raw, err := d.conn.Read(ctx)
			if err != nil {
				ended <- err
				return
			}
			m, err := wire.Read(raw)
			if err != nil {
				ended <- err
				return
			}
			d.line.Heard()
			switch {
			case m.T == "kept":
				d.line.Kept()
			case m.T == "clock":
				_ = d.say(ctx, wire.Clock) // when that fails, so does the next Read
			case !d.ways.Relayed(m):
				reached{d}.Do(m)
			}
		}
	}()
	tick := time.NewTimer(0)
	for {
		does := d.visitor.more
		if d.opened != nil {
			does = nil // one thing after the other
		}
		var err error
		select {
		case err := <-ended:
			log.Printf("made-up device: this connection is over after %d pictures and %d events", d.shown, d.did)
			return err
		case <-does:
			before := d.did
			if err = d.visitor.do(ctx); d.stay != nil && d.did > before {
				d.saves = time.After(saveAfter)
			}
		case <-d.saves:
			d.saves = nil
			if err := d.stay.save(ctx, d, time.Now().Add(5*time.Second)); err != nil {
				log.Printf("made-up device: not saved: %v", err) // the next one, or the one at the end
			}
		case <-d.between.more:
			err = d.between.do(ctx)
		case <-d.opened:
			d.opened = nil
			err = errors.Join(d.to(ctx, "start"), d.says(ctx, "running"))
		case <-tick.C:
			err = d.show(ctx)
			tick.Reset(time.Second / time.Duration(d.part().FPS))
		}
		if err != nil {
			return err
		}
	}
}

// says is the state, which each connection begins with.
func (d *device) says(ctx context.Context, state string) error {
	d.state = state
	return d.say(ctx, wire.State(state))
}

func (d *device) part() *part { return d.parts[d.name+" "+d.kind] }

func (d *device) hello(ctx context.Context) error {
	p := d.part()
	if p == nil {
		return fmt.Errorf("the recording has no part %q in %s", d.name, d.kind)
	}
	return d.say(ctx, wire.Hello(p.Form, d.phone()))
}

func (d *device) phone() wire.Device {
	phone := wire.Device{Name: "Made-up iPhone", Scale: 1, Direct: direct.Allowed()}
	if d.android {
		phone.Name, phone.Platform = "Made-up Android", wire.Android
	}
	if d.whole != nil {
		phone.Buttons, phone.Browser, phone.Still = []string{"home"}, true, d.can()
		if d.android {
			phone.Buttons = []string{"back", "home"}
		}
	}
	return phone
}

func (d *device) say(ctx context.Context, message []byte) error {
	return d.conn.Write(ctx, websocket.MessageText, message)
}

// paint goes on from a key frame in what the page has asked for, and directly always in H.264.
func (d *device) paint(ctx context.Context) error {
	kind := d.asked
	if d.goes != direct.Relay {
		kind = "h264"
	}
	d.next = 0
	if kind == d.kind {
		return nil
	}
	if d.parts[d.name+" "+kind] == nil {
		d.name = "start"
	}
	d.kind = kind
	return d.hello(ctx)
}

// show sends the next picture. Each part begins with a key frame and goes round.
func (d *device) show(ctx context.Context) error {
	p := d.part()
	i := d.next % len(p.frames)
	d.next = i + 1
	d.shown++
	kind, key := byte(wire.JPEG), true
	if d.kind == "h264" {
		kind, key = wire.H264, slices.Contains(p.Keys, i)
		d.ways.Show(direct.Picture{Key: key, At: time.Now(), Data: p.frames[i]})
	}
	if d.goes == direct.Direct {
		return nil
	}
	return d.conn.Write(ctx, websocket.MessageBinary, wire.Picture(kind, key, d.shown, uint64(time.Since(d.begun).Microseconds()), p.frames[i]))
}

// to goes on with another part of the recording.
func (d *device) to(ctx context.Context, name string) error {
	before := d.part()
	if d.parts[name+" "+d.kind] == nil {
		name = "tapped" // the recording has fewer parts in JPEG
	}
	d.name, d.next = name, 0
	if after := d.part(); after == nil || before.Form != after.Form {
		return d.hello(ctx)
	}
	return nil
}

// keyboard says it only when it is new. The relay gives up a visitor for whom 64 short messages wait.
func (d *device) keyboard(ctx context.Context, shown bool) error {
	if d.types == shown {
		return nil
	}
	d.types = shown
	return d.say(ctx, wire.Keyboard(shown))
}

func (d *device) answer(ctx context.Context, m wire.Message) error {
	if !slices.Contains([]string{"codec", "keyframe", "quality", "zone", "still"}, m.T) { // his page says those by itself, and "still" only looks
		d.did++
	}
	switch m.T {
	case "zone": // it shows a recording, which has no clock. Which one it is stands in no log
		log.Print("made-up device: the time zone of the visitor has come")
	case "touch":
		if m.Phase != "up" {
			return nil
		}
		if d.whole != nil && d.whole.home {
			if len(d.whole.icons) == 0 {
				return nil // there is nothing under his finger
			}
			d.whole.home = false
			return d.to(ctx, cmp.Or(d.whole.left, "start"))
		}
		// A tap into the lower part of the app is one into its text field.
		return errors.Join(d.to(ctx, "tapped"), d.keyboard(ctx, m.Y > 0.7))
	case "text", "key":
		if d.whole != nil {
			if m.Key == "clear" {
				d.whole.wrote = ""
			}
			d.whole.typed(m.Text)
		}
		return d.to(ctx, "typed")
	case "button":
		if d.whole != nil && m.Name == "home" {
			d.whole.goesHome(d.name)
			return errors.Join(d.to(ctx, "home"), d.keyboard(ctx, false))
		}
		if (m.Name == "back") != d.android {
			return nil // the button of the other kind of phone
		}
		to := "home"
		if d.android {
			to = "start"
		}
		return errors.Join(d.to(ctx, to), d.keyboard(ctx, false))
	case "still":
		return d.still(ctx, m)
	case "start":
		return d.start(ctx, m)
	case "restart":
		if d.whole != nil { // it has a home screen for that
			return d.says(ctx, "running")
		}
		d.opened = time.After(opensFor)
		return errors.Join(d.says(ctx, "launching"), d.keyboard(ctx, false))
	case "link":
		// Its app has the links of one scheme, and it goes to another screen with each. The phone of its owner opens pages of the web too.
		if wire.SchemeOf(m.Link) != "example" && !(d.whole != nil && wire.IsPage(m.Link)) {
			return d.say(ctx, wire.Linked(m.ID, wire.NotOfThisApp))
		}
		if d.whole != nil {
			d.whole.home = false
		}
		return errors.Join(d.to(ctx, "tapped"), d.say(ctx, wire.Linked(m.ID, wire.Opened)))
	case "rotate":
		if m.To == "landscape" {
			return d.to(ctx, "wide")
		}
		return d.to(ctx, "start")
	case "codec":
		d.asked = m.Want
		return d.paint(ctx)
	case "keyframe":
		d.next = 0
	}
	return nil
}
