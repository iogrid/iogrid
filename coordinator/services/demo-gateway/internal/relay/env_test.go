package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

const (
	demoID    = "0123456789abcdef0123456789abcdef"
	viewerKey = "the-key-of-the-visitor"
	deviceKey = "the-key-of-the-device"
	secondKey = "the-key-with-which-it-comes-back"
	site      = "https://site.example"
	// All times of the package are this much shorter. It is long enough for the race detector.
	second = 60 * time.Millisecond
)

var bg = context.Background()

// gateway is build-gateway for one demo: who has it, and what was said about it. The real
// one is under test in coordinator/tests/builds.
type gateway struct {
	mu     sync.Mutex
	holder string
	epoch  int64
	till   time.Time
	spent  bool
	again  string          // the hash of the key to come back with
	said   control.Request // everything that was true once
	answer control.Answer
	away   bool // it does not answer
	calls  int
	viewer bool // what the last renewal said of him
	gaps   []control.Gap

	anyDemo bool // each has its own, and all are held by who asks
}

func (g *gateway) Hold(_ context.Context, id string, r control.Request) (*control.Answer, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	if g.away {
		return nil, fault.Away("no answer")
	}
	a := g.answer
	if g.anyDemo {
		a.Mine, a.Epoch = true, 1
		return &a, nil
	}
	if r.Epoch == 0 {
		key := map[string]string{control.AsViewer: viewerKey, control.AsDevice: deviceKey}[r.As]
		a.Again, a.Had = r.As == control.AsDevice && g.again != "" && r.KeySHA256 == g.again, g.again != ""
		if id != demoID || r.KeySHA256 != control.Hash(key) && !a.Again {
			return nil, control.ErrUnknown
		}
		if r.As == control.AsDevice && g.spent && !a.Again {
			return nil, control.ErrSpent
		}
		if a.State.State == control.Ended {
			return &a, nil
		}
		if time.Now().Before(g.till) {
			a.Epoch, a.Holder = g.epoch, g.holder
			return &a, nil
		}
		g.epoch++
		if g.holder != r.Relay {
			a.Before = g.holder
		}
		g.holder = r.Relay
		if g.again != "" {
			if g.open() == nil {
				g.gaps = append(g.gaps, control.Gap{From: g.till.Add(-time.Duration(a.LeaseSeconds) * second)})
			}
			since := g.open().From.UTC().Truncate(time.Microsecond)
			g.open().From = since
			a.AwaySince = &since
		}
	} else if r.Epoch != g.epoch || r.Relay != g.holder {
		if r.End != control.EndedByVisitor {
			return nil, control.ErrLost
		}
		g.answer.State.State, g.answer.State.Reason = control.Ended, r.End
		a.State = g.answer.State
		return &a, nil
	}
	g.till = time.Now().Add(time.Duration(a.LeaseSeconds) * second)
	for _, said := range r.Gaps {
		if i := slices.IndexFunc(g.gaps, func(has control.Gap) bool { return has.From.Equal(said.From) }); i >= 0 {
			g.gaps[i] = said
		} else {
			g.gaps = append(g.gaps, said)
		}
	}
	if r.Release {
		g.till = time.Now()
		g.said.Release = true
		if g.open() == nil && g.again != "" {
			g.gaps = append(g.gaps, control.Gap{From: g.till})
		}
	}
	if r.Device && !g.spent {
		g.again = r.AgainSHA256
	}
	g.spent = g.spent || r.Device
	g.viewer = r.Viewer
	g.said.Device, g.said.Picture = g.spent, g.said.Picture || r.Picture
	if g.answer.State.State != control.Ended {
		if r.Picture {
			g.answer.State.State = "running"
		}
		if r.End != "" {
			g.answer.State.State, g.answer.State.Reason = control.Ended, r.End
		}
	}
	a.State, a.IdleSeconds = g.answer.State, g.answer.IdleSeconds
	a.Mine, a.Epoch, a.Had = true, g.epoch, g.again != ""
	return &a, nil
}

// open is the gap that has no end yet.
func (g *gateway) open() *control.Gap {
	for i := range g.gaps {
		if g.gaps[i].Until == nil {
			return &g.gaps[i]
		}
	}
	return nil
}

func (g *gateway) do(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()
}

func (g *gateway) wasSpent() (yes bool) { g.do(func() { yes = g.spent }); return }
func (g *gateway) released() (yes bool) { g.do(func() { yes = g.said.Release }); return }

func (g *gateway) state() control.State {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.answer.State
}

type env struct {
	t    *testing.T
	gate *gateway
	logs *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newEnv(t *testing.T) *env {
	return &env{t: t, logs: &syncBuffer{}, gate: &gateway{answer: control.Answer{
		State: control.State{State: "waiting", App: "Shop", Platform: "android", Place: 1}, LeaseSeconds: 15}}}
}

// pod is one pod of demo-gateway, with its two listeners.
type pod struct {
	*Hub
	url string
}

func (e *env) pod(change ...func(*Options)) *pod {
	e.t.Helper()
	inside := httptest.NewUnstartedServer(nil)
	o := Options{Control: e.gate, Self: inside.Listener.Addr().String(), Token: "token-of-the-pods", Origins: []string{site},
		Second: second, Logger: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for _, f := range change {
		f(&o)
	}
	h, err := New(o)
	if err != nil {
		e.t.Fatal(err)
	}
	inside.Config.Handler = h.Internal()
	inside.Start()
	r := chi.NewRouter()
	h.Public(r)
	outside := httptest.NewServer(r)
	e.t.Cleanup(func() {
		ctx, cancel := context.WithCancel(bg)
		cancel()
		h.Stop(ctx)
		for _, s := range []*httptest.Server{outside, inside} {
			s.CloseClientConnections()
			s.Close()
		}
	})
	return &pod{h, outside.URL}
}

// end is a connection of a visitor or of a device. What comes in is taken by a goroutine.
type end struct {
	t    *testing.T
	conn *websocket.Conn

	mu       sync.Mutex
	texts    []string
	stamps   []string // the messages that say when, as they came
	pictures []uint32 // their numbers
	wrong    string   // a picture that could not be shown
	code     websocket.StatusCode
	closed   chan struct{}
	slow     atomic.Bool
	deaf     atomic.Bool // reads one more message, and then none
	mute     atomic.Bool // sends no clock back
}

func dial(p *pod, path string, h http.Header) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(bg, p.url+"/v1/demos/"+demoID+"/"+path, &websocket.DialOptions{Subprotocols: []string{wire.Protocol}, HTTPHeader: h})
}

func (e *env) dial(p *pod, path string, h http.Header) *end {
	e.t.Helper()
	conn, _, err := dial(p, path, h)
	if err != nil {
		e.t.Fatal(err)
	}
	conn.SetReadLimit(4 << 20)
	e.t.Cleanup(func() { _ = conn.CloseNow() })
	return &end{t: e.t, conn: conn, closed: make(chan struct{})}
}

func (e *env) visitor(p *pod) *end {
	e.t.Helper()
	v := e.dial(p, "view", http.Header{"Origin": {site}})
	v.send(`{"t":"view","key":"` + viewerKey + `"}`)
	go v.read()
	return v
}

func (e *env) device(p *pod) *end { return e.deviceWith(p, deviceKey) }

func (e *env) deviceWith(p *pod, key string) *end {
	e.t.Helper()
	d := e.dial(p, "device", http.Header{"Authorization": {"Bearer " + key}})
	go d.read()
	return d
}

const hello = `{"t":"hello","width":1206,"height":2622,"scale":3,"codec":"avc1.640032","device":"iPhone 17"}`

const clock = `{"t":"clock"}`

var stamp = regexp.MustCompile(`^\{"at":([0-9]+),`)

func (c *end) read() {
	defer close(c.closed)
	var last uint32
	for {
		if c.slow.Load() {
			time.Sleep(20 * time.Millisecond)
		}
		for c.deaf.Load() {
			time.Sleep(time.Millisecond)
		}
		kind, raw, err := c.conn.Read(bg)
		c.mu.Lock()
		if err != nil {
			c.code = websocket.CloseStatus(err)
			c.mu.Unlock()
			return
		}
		if at := stamp.Find(raw); kind == websocket.MessageText && at != nil { // to a device that can come back
			c.stamps = append(c.stamps, string(raw))
			raw = append([]byte("{"), raw[len(at):]...)
		}
		if string(raw) == clock {
			c.mu.Unlock()
			if !c.mute.Load() {
				_ = c.conn.Write(bg, kind, raw)
			}
			continue
		}
		if kind == websocket.MessageText {
			c.texts = append(c.texts, string(raw))
		} else {
			n := binary.BigEndian.Uint32(raw[4:])
			if raw[0] == 1 && raw[1]&1 == 0 && n != last+1 {
				c.wrong = fmt.Sprintf("picture %d came after %d and needs the one before it", n, last)
			}
			last = n
			c.pictures = append(c.pictures, n)
		}
		c.mu.Unlock()
	}
}

func (c *end) send(text string) {
	c.t.Helper()
	if err := c.conn.Write(bg, websocket.MessageText, []byte(text)); err != nil {
		c.t.Fatalf("send %.60s: %v", text, err)
	}
}

// show sends a picture of this size. Picture n has the number n.
func (c *end) show(n uint32, key bool, size int) error {
	return c.conn.Write(bg, websocket.MessageBinary, picture(1, n, key, size))
}

func picture(kind byte, n uint32, key bool, size int) []byte {
	b := make([]byte, 16+size)
	b[0] = kind
	if key {
		b[1] = 1
	}
	binary.BigEndian.PutUint32(b[4:], n)
	return b
}

func (c *end) has(text string) func() bool {
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, t := range c.texts {
			if strings.Contains(t, text) {
				return true
			}
		}
		return false
	}
}

func (c *end) saw(n uint32) func() bool {
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.pictures) > 0 && c.pictures[len(c.pictures)-1] >= n
	}
}

func (c *end) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

func (c *end) closes(what string, code websocket.StatusCode) {
	c.t.Helper()
	select {
	case <-c.closed:
	case <-time.After(10 * time.Second):
		c.t.Fatalf("%s: still open", what)
	}
	if c.code != code {
		c.t.Errorf("%s: closed with %d, want %d", what, c.code, code)
	}
}

func (e *env) eventually(what string, ok func() bool) {
	e.t.Helper()
	for till := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(till) {
			e.t.Fatalf("waited 10 s: %s", what)
		}
	}
}

// running connects both and waits for the first picture.
func (e *env) running(forVisitor, forDevice *pod) (v, d *end) {
	e.t.Helper()
	v = e.visitor(forVisitor)
	e.eventually("the visitor reads the state", v.has(`"t":"demo"`))
	d = e.device(forDevice)
	d.send(hello)
	e.eventually("the relay asks for a key frame", d.has(`{"t":"keyframe"}`))
	if err := d.show(1, true, 100); err != nil {
		e.t.Fatal(err)
	}
	e.eventually("the first picture", v.saw(1))
	return v, d
}

func (e *env) endsWith(reason string) {
	e.t.Helper()
	e.eventually("build-gateway learns the end", func() bool { return e.gate.state().State == control.Ended })
	if got := e.gate.state().Reason; got != reason {
		e.t.Errorf("ended with %q, want %q", got, reason)
	}
}

func is(raw string, field string) any {
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	return m[field]
}
