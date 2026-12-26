package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/line"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// next is a relay that takes this program back: it knows the first key, and the hash of the second one.
type next struct {
	*httptest.Server
	conns chan *websocket.Conn

	mu    sync.Mutex
	hash  string // of the key to come back with. "": the first key is still good
	away  int    // the status for everybody; -1: the connection breaks without a word
	keys  []string
	asked int
}

func (n *next) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(key))
	n.mu.Lock()
	n.asked++
	if !slices.Contains(n.keys, key) {
		n.keys = append(n.keys, key)
	}
	status := n.away
	switch {
	case status != 0:
	case hex.EncodeToString(sum[:]) == n.hash:
	case key == firstKey && n.hash != "":
		status = http.StatusConflict
	case key != firstKey:
		status = http.StatusUnauthorized
	}
	n.mu.Unlock()
	if status > 0 {
		w.WriteHeader(status)
		return
	}
	if status < 0 {
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
		return
	}
	w.Header().Set(line.SaysKept, "yes")
	if conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}}); err == nil {
		conn.SetReadLimit(wire.MaxPicture)
		n.conns <- conn
		<-r.Context().Done()
	}
}

func (n *next) do(f func()) { n.mu.Lock(); defer n.mu.Unlock(); f() }

const firstKey = "the-first-key"

// newLineWorld is a program without a phone: only its line to the relay is under test. silence: in place of 40 s, and
// alone in place of a day.
func newLineWorld(t *testing.T, silence, alone time.Duration) (*world, *next) {
	n := &next{conns: make(chan *websocket.Conn, 4)}
	n.Server = httptest.NewServer(n)
	t.Cleanup(n.CloseClientConnections)
	w := &world{t: t, relay: &relay{Server: n.Server, conns: n.conns}, ended: make(chan error, 1), log: &safe{}}
	log.SetFlags(0)
	log.SetOutput(w.log)
	// Nobody who does not answer at first is waited for.
	w.demo = newDemo(settings{url: "ws" + strings.TrimPrefix(n.URL, "http"), key: firstKey, first: time.Nanosecond, silence: silence})
	w.demo.line.Alone = cmp.Or(alone, w.demo.line.Alone)
	w.demo.visit = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	go func() { w.ended <- w.demo.run(ctx) }()
	return w, n
}

// begins reads the start of a connection: hello with the number of the line, then the state. It returns the hash.
func (w *world) begins(number int) string {
	w.t.Helper()
	w.connected()
	hello := w.next().message
	hash, _ := hello["again"].(string)
	if hello["t"] != "hello" || hello["line"] != float64(number) || len(hash) != 64 {
		w.t.Fatalf("connection %d begins with %v", number, hello)
	}
	if g := w.next(); !isState(booting)(g) {
		w.t.Fatalf("then comes %v", g.message)
	}
	return hash
}

func (w *world) isSpent() bool {
	select {
	case <-w.demo.line.Spent():
		return true
	default:
		return false
	}
}

func (w *world) spends(what string) {
	w.t.Helper()
	select {
	case <-w.demo.line.Spent():
	case <-time.After(5 * time.Second):
		w.t.Fatalf("%s: the app still waits", what)
	}
}

// The line breaks, and the relay is away for longer than the first connection is tried, or the entry before it does not
// know it yet. The program comes back with its second key, each time with a higher number.
func TestLine_ComesBack(t *testing.T) {
	w, relay := newLineWorld(t, 0, 0)
	hash := w.begins(1)
	time.Sleep(100 * time.Millisecond)
	if w.isSpent() {
		t.Error("the app may come in while the first key is still good")
	}
	relay.do(func() { relay.hash = hash })
	w.send(`{"t":"kept"}`)
	w.spends("the second key counts")
	_ = w.conn.CloseNow()
	if again := w.begins(2); again != hash {
		t.Error("another key")
	}
	for i, away := range []int{http.StatusServiceUnavailable, -1, http.StatusTooManyRequests, http.StatusNotFound, http.StatusForbidden} {
		w.send(`{"t":"kept"}`) // so the pauses begin anew
		time.Sleep(50 * time.Millisecond)
		asked := 0
		relay.do(func() { relay.away, asked = away, relay.asked })
		_ = w.conn.CloseNow()
		for tried := false; !tried; time.Sleep(20 * time.Millisecond) {
			select {
			case err := <-w.ended:
				t.Fatalf("%d: the program has ended: %v", away, err)
			default:
			}
			relay.do(func() { tried = relay.asked >= asked+2 })
		}
		relay.do(func() { relay.away = 0 })
		w.begins(3 + i)
	}
	relay.do(func() {
		if len(relay.keys) != 2 || relay.keys[0] != firstKey || len(relay.keys[1]) != 43 {
			t.Errorf("%d keys", len(relay.keys))
		}
		for _, secret := range append([]string{hash}, relay.keys...) {
			if strings.Contains(w.log.String(), secret) {
				t.Error("the log has a key, or its hash")
			}
			if slices.ContainsFunc(os.Environ(), func(v string) bool { return strings.Contains(v, secret) }) {
				t.Error("each program that is started gets a key")
			}
		}
	})
	if line.New("", "", 0).Next().Again == hash {
		t.Error("the next program has the same key")
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// Only a no of the relay ends the program. What an entry on the way says, or nobody knows, is none.
func TestLine_Codes(t *testing.T) {
	for code, again := range map[websocket.StatusCode]bool{1000: false, 1001: true, 1002: true, 1006: true, 1008: true, 1009: false, 1011: true, 1012: true,
		1013: true, 1014: true, 3000: true, 4400: false, 4401: false, 4408: true, 4409: false} {
		got, err := line.Again(fmt.Errorf("the connection: %w", websocket.CloseError{Code: code}))
		if got != again || (err == nil) != (again || code == websocket.StatusNormalClosure) {
			t.Errorf("%d: %t, %v", code, got, err)
		}
	}
	if again, err := line.Again(io.ErrUnexpectedEOF); !again || err != nil {
		t.Errorf("a line that breaks: %t, %v", again, err)
	}
}

// The line breaks before the program hears that its second key counts.
func TestLine_WordIsLost(t *testing.T) {
	w, relay := newLineWorld(t, 0, 0)
	hash := w.begins(1)
	_ = w.conn.CloseNow()
	if w.begins(2) != hash || w.isSpent() { // the relay did not hear the hello either: the first key is still good
		t.Error("another key, or the app may come in")
	}
	relay.do(func() { relay.hash = hash })
	_ = w.conn.CloseNow()
	w.begins(3)
	w.spends("it was let in with the second key")
	if err := w.end(); err != nil {
		t.Error(err)
	}

	// Somebody else has used the first key.
	w, relay = newLineWorld(t, 0, 0)
	w.begins(1)
	relay.do(func() { relay.hash = strings.Repeat("0", 64) })
	_ = w.conn.CloseNow()
	if err := w.wait(); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("%v", err)
	}
	if w.isSpent() {
		t.Error("the app may come in")
	}
}

// For the first connection the relay may think as long as it wants, but it has to be there.
func TestLine_FirstConnection(t *testing.T) {
	for away, comes := range map[int]bool{http.StatusServiceUnavailable: true, http.StatusBadGateway: true, -1: false} {
		n := &next{conns: make(chan *websocket.Conn, 4), away: away}
		n.Server = httptest.NewServer(n)
		d := newDemo(settings{url: "ws" + strings.TrimPrefix(n.URL, "http"), key: firstKey, first: 300 * time.Millisecond})
		time.AfterFunc(1500*time.Millisecond, func() { n.do(func() { n.away = 0 }) })
		conn, err := d.connect(t.Context())
		if (err == nil) != comes {
			t.Errorf("%d: %v", away, err)
		}
		if conn != nil {
			_ = conn.CloseNow()
		}
		n.CloseClientConnections()
	}
}

// It does not hammer at a relay that takes the connection and lets go of it at once, as one does whose demo
// is still another pod's.
func TestLine_Pauses(t *testing.T) {
	w, relay := newLineWorld(t, 0, 0)
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); {
		select {
		case c := <-relay.conns:
			go func() { _ = c.Close(websocket.StatusServiceRestart, "") }()
		case err := <-w.ended:
			t.Fatal(err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	relay.do(func() {
		if relay.asked < 3 || relay.asked > 8 {
			t.Errorf("%d tries in four seconds", relay.asked)
		}
	})
}

// The program ends by itself: its phone is broken, or somebody stops it. It says so, and the relay need not
// wait for it. A picture is on its way at that moment.
func TestLine_GoodBye(t *testing.T) {
	w, _ := newLineWorld(t, 0, 0)
	w.begins(1)
	ctx, stop := context.WithCancel(t.Context())
	broken := errors.New("the phone is broken")
	var once sync.Once
	d := newDemo(w.demo.settings)
	d.visit = func(context.Context) error { <-ctx.Done(); return broken }
	ended := make(chan error, 1)
	go func() { ended <- d.run(t.Context()) }()
	w.begins(1) // the other program
	d.out.picture(make([]byte, 900<<10), true)
	for {
		_, _, err := w.conn.Read(t.Context())
		once.Do(stop)
		if err != nil {
			if code := websocket.CloseStatus(err); code != websocket.StatusNormalClosure {
				t.Errorf("%v", err)
			}
			break
		}
	}
	if err := <-ended; !errors.Is(err, broken) {
		t.Errorf("%v", err)
	}
}

// A Mac without any line: its order ended long ago, and nobody can say that to its machine. The machine ends itself, but only after a day,
// and only when there was no connection all the time.
func TestLine_NobodyAnyMore(t *testing.T) {
	if d := newDemo(settings{}).line.Alone; d != 24*time.Hour {
		t.Errorf("after %s", d)
	}
	w, relay := newLineWorld(t, 0, 3*time.Second)
	hash := w.begins(1)
	relay.do(func() { relay.hash = hash })
	w.send(`{"t":"kept"}`)
	away := func(status int) { relay.do(func() { relay.away = status }) }
	for number := 2; number < 5; number++ { // each time it is away for a while, and in all for longer than that
		away(http.StatusServiceUnavailable)
		_ = w.conn.CloseNow()
		time.Sleep(1200 * time.Millisecond)
		away(0)
		w.begins(number)
		w.send(`{"t":"kept"}`) // so the pauses begin anew
	}
	away(-1)
	from := time.Now()
	_ = w.conn.CloseNow()
	select {
	case err := <-w.ended:
		if took := time.Since(from); err == nil || !strings.Contains(err.Error(), "no connection to the relay for 3s") || took < 3*time.Second {
			t.Errorf("after %s: %v", took, err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("it tries for ever")
	}
}

// The system does not say that a line is dead when nothing goes out. The pings of the relay say that it is not.
func TestLine_SilentRelay(t *testing.T) {
	w, _ := newLineWorld(t, 6*time.Second, 0) // and a quarter of that for a relay that asks each two seconds
	w.begins(1)
	time.Sleep(2 * time.Second)
	w.send(`{"at":7,"t":"clock"}`)
	if g := w.next(); len(g.message) != 1 || g.message["t"] != "clock" {
		t.Errorf("it answers %v", g.message)
	}
	_ = w.conn.CloseRead(t.Context())
	for range 20 { // it leaves the answer out behind something that it has just sent
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_ = w.conn.Ping(ctx)
		<-ctx.Done()
		cancel()
	}
	select {
	case <-w.relay.conns:
		t.Fatal("a line that is only quiet was given up")
	default:
	}
	from := time.Now()
	w.begins(2)
	if took := time.Since(from); took > 2900*time.Millisecond {
		t.Errorf("it noticed that after %s", took)
	}
	// The next relay is one of before. It says something each 15 seconds only.
	_ = w.conn.CloseRead(t.Context())
	select {
	case <-w.relay.conns:
		t.Error("it is given up as if it had to say more")
	case <-time.After(3 * time.Second):
	}
	_ = w.conn.CloseNow()
}
