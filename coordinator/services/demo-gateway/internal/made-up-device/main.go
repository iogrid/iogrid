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
// A restart takes its time, as on a Mac: the old part goes on until the app is there again, and
// what the visitor does meanwhile is done after it.
//
// The recording was made by web/tests/demo/record.mjs. It has each part in H.264 and JPEG.
// What the visitor does is printed as a number of events, never as itself: the maker of an
// app can read the log.
//
// It is not under cmd/: what lies there is a service, with files for its secrets.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// opensFor is how long the app needs to start again. A Mac was measured with 3 to 11 s.
const opensFor = 5 * time.Second

type part struct {
	Name   string `json:"name"`
	Codec  string `json:"codec"` // as in hello
	Width  int    `json:"width"`
	Height int    `json:"height"`
	FPS    int    `json:"fps"`
	Sizes  []int  `json:"sizes"`
	Keys   []int  `json:"keys"` // which of them are key frames; the first one is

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

type device struct {
	conn  *websocket.Conn
	parts map[string]*part
	name  string
	kind  string

	android bool
	next    int
	shown   uint32
	begun   time.Time
	did     int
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
	if info, err := os.Stat(app); err != nil || info.Size() == 0 {
		return fmt.Errorf("DEMO_APP: there is no app at %q", app)
	}
	seconds, err := strconv.Atoi(os.Getenv("DEMO_SECONDS"))
	if err != nil {
		return errors.New("DEMO_SECONDS is not a number")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	ctx, cancelTime := context.WithTimeout(ctx, time.Duration(seconds+60)*time.Second)
	defer cancelTime()

	conn, err := connect(ctx, os.Getenv("DEMO_URL"), os.Getenv("DEMO_DEVICE_KEY"))
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseNow() }()
	log.Print("made-up device: connected")
	d := &device{conn: conn, parts: parts, name: "start", kind: "h264", begun: time.Now(), android: filepath.Ext(app) == ".apk"}
	if err := errors.Join(d.hello(ctx), d.state(ctx, "running")); err != nil {
		return err
	}
	in := make(chan map[string]any)
	ended := make(chan error, 1)
	go func() {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				ended <- err
				return
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				ended <- err
				return
			}
			select {
			case in <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTimer(0)
	var opened <-chan time.Time
	for {
		wishes := in
		if opened != nil {
			wishes = nil // one thing after the other
		}
		select {
		case err := <-ended:
			log.Printf("made-up device: over after %d pictures and %d events", d.shown, d.did)
			if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
				return nil
			}
			return err
		case m := <-wishes:
			if err := d.answer(ctx, m); err != nil {
				return err
			}
			if m["t"] == "restart" {
				opened = time.After(opensFor)
			}
		case <-opened:
			opened = nil
			if err := errors.Join(d.to(ctx, "start"), d.state(ctx, "running")); err != nil {
				return err
			}
		case <-tick.C:
			if err := d.show(ctx); err != nil {
				return err
			}
			tick.Reset(time.Second / time.Duration(d.part().FPS))
		}
	}
}

// connect tries again when the entry does not answer. An answer that says no is final.
func connect(ctx context.Context, url, key string) (*websocket.Conn, error) {
	for try := 1; ; try++ {
		conn, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{
			Subprotocols: []string{"iogrid-demo.v1"}, HTTPHeader: http.Header{"Authorization": {"Bearer " + key}}})
		if err == nil {
			conn.SetReadLimit(4 << 10)
			return conn, nil
		}
		if res != nil && res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests || try == 10 {
			return nil, err
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (d *device) part() *part { return d.parts[d.name+" "+d.kind] }

func (d *device) hello(ctx context.Context) error {
	p := d.part()
	if p == nil {
		return fmt.Errorf("the recording has no part %q in %s", d.name, d.kind)
	}
	hello := map[string]any{"t": "hello", "width": p.Width, "height": p.Height, "scale": 1, "codec": p.Codec, "device": "Made-up iPhone"}
	if d.android {
		hello["device"], hello["platform"] = "Made-up Android", "android"
	}
	return d.say(ctx, hello)
}

func (d *device) say(ctx context.Context, m map[string]any) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return d.conn.Write(ctx, websocket.MessageText, raw)
}

func (d *device) state(ctx context.Context, now string) error {
	return d.say(ctx, map[string]any{"t": "state", "state": now})
}

// show sends the next picture. Each part begins with a key frame and goes round.
func (d *device) show(ctx context.Context) error {
	p := d.part()
	i := d.next % len(p.frames)
	d.next = i + 1
	d.shown++
	b := make([]byte, 16, 16+len(p.frames[i]))
	b[0] = 1
	if p.Codec == "jpeg" {
		b[0], b[1] = 2, 1
	}
	for _, k := range p.Keys {
		if k == i {
			b[1] = 1
		}
	}
	binary.BigEndian.PutUint32(b[4:], d.shown)
	binary.BigEndian.PutUint64(b[8:], uint64(time.Since(d.begun).Microseconds()))
	return d.conn.Write(ctx, websocket.MessageBinary, append(b, p.frames[i]...))
}

// to goes on with another part of the recording.
func (d *device) to(ctx context.Context, name string) error {
	before := d.part()
	if d.parts[name+" "+d.kind] == nil {
		name = "tapped" // the recording has fewer parts in JPEG
	}
	d.name, d.next = name, 0
	if after := d.part(); after == nil || before.Width != after.Width || before.Height != after.Height || before.Codec != after.Codec {
		return d.hello(ctx)
	}
	return nil
}

func (d *device) answer(ctx context.Context, m map[string]any) error {
	kind, _ := m["t"].(string)
	d.did++
	switch kind {
	case "touch":
		if m["phase"] != "up" {
			return nil
		}
		// A tap into the lower part of the app is one into its text field.
		y, _ := m["y"].(float64)
		return errors.Join(d.to(ctx, "tapped"), d.say(ctx, map[string]any{"t": "keyboard", "shown": y > 0.7}))
	case "text", "key":
		return d.to(ctx, "typed")
	case "button":
		to := map[bool]string{false: "home", true: "start"}[d.android]
		if (m["name"] == "back") != d.android {
			return nil // the button of the other kind of phone
		}
		return errors.Join(d.to(ctx, to), d.say(ctx, map[string]any{"t": "keyboard", "shown": false}))
	case "restart":
		return errors.Join(d.state(ctx, "launching"), d.say(ctx, map[string]any{"t": "keyboard", "shown": false}))
	case "rotate":
		if m["to"] == "landscape" {
			return d.to(ctx, "wide")
		}
		return d.to(ctx, "start")
	case "codec":
		want, _ := m["want"].(string)
		if d.parts[d.name+" "+want] == nil {
			d.name = "start"
		}
		d.kind, d.next = strings.Clone(want), 0
		return d.hello(ctx)
	case "keyframe":
		d.next = 0
	}
	return nil
}
