package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/visitor"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// hall is the relay of these tests once a visitor is there. It hands on what the two say, and keeps what else comes.
type hall struct {
	*world
	him *visitor.Visitor

	mu  sync.Mutex
	all []got
}

func (h *hall) read(ctx context.Context, conn *websocket.Conn) {
	for {
		kind, raw, err := conn.Read(ctx)
		if err != nil {
			return
		}
		g := got{picture: raw}
		if kind == websocket.MessageText {
			g = got{}
			_ = json.Unmarshal(raw, &g.message)
			if t := g.message["t"]; t == "offer" || t == "candidate" || t == "way" {
				if err := h.him.Take(raw); err != nil {
					h.t.Error(err)
				}
			}
		}
		h.mu.Lock()
		h.all = append(h.all, g)
		h.mu.Unlock()
	}
}

// since returns what has come after the first n.
func (h *hall) since(n int) []got {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.all[n:])
}

// sees waits until something like that has come after the first n, and returns how much there is up to it.
func (h *hall) sees(what string, n int, ok func(got) bool) int {
	h.t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if i := slices.IndexFunc(h.since(n), ok); i >= 0 {
			return n + i + 1
		}
	}
	h.t.Fatalf("never came: %s", what)
	return 0
}

// visited is a demo whose visitor sees the picture of the relay, and now wants the direct way.
func visited(t *testing.T, codec string) *hall { return visitedAt(newWorld(t), codec) }

func visitedAt(w *world, codec string, says ...string) *hall {
	h, t := &hall{world: w}, w.t
	h.connected()
	if hello := h.next(); hello.message["direct"] != true {
		t.Errorf("hello does not say that the machine can be reached: %v", hello.message)
	}
	if codec == "jpeg" {
		h.send(`{"t":"codec","want":"jpeg"}`)
	}
	h.send(says...)
	runs, seen := false, false // the two come from two sides
	h.until("a picture of the app that runs", func(g got) bool {
		runs, seen = runs || isState(running)(g), seen || isKeyFrame(g)
		return runs && seen
	})
	conn, first := h.conn, make(chan []byte, 1)
	him, err := visitor.Meet(1, nil, func(b []byte) {
		select {
		case first <- b: // his first word waits until somebody reads the answers
		default:
			_ = conn.Write(context.Background(), websocket.MessageText, b)
		}
	})
	must(t, err)
	h.him = him
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.read(ctx, conn) }()
	t.Cleanup(func() { him.Close(); cancel(); <-done })
	h.send(string(<-first))
	first <- nil
	select {
	case <-him.Open:
	case <-time.After(15 * time.Second):
		t.Fatal("there is no direct way")
	}
	return h
}

func (h *hall) picture() visitor.Picture {
	h.t.Helper()
	select {
	case p := <-h.him.Pictures:
		return p
	case <-time.After(10 * time.Second):
		h.t.Fatal("no picture comes directly")
		return visitor.Picture{}
	}
}

func isPicture(g got) bool { return g.picture != nil }

func TestDirectWay(t *testing.T) {
	h := visited(t, "h264")
	if p := h.picture(); !p.Key {
		t.Error("the first picture is no key frame")
	}
	h.sees("a picture of the relay, as long as he sees nothing", len(h.since(0)), isPicture)
	h.him.Sees()
	h.has("screen: kbps 2500", "screen: keyframe", "screen: kbps 2500")

	// The pictures of the relay stop.
	var n int
	for end := time.Now().Add(5 * time.Second); ; {
		n = len(h.since(0))
		time.Sleep(200 * time.Millisecond)
		if !slices.ContainsFunc(h.since(n), isPicture) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the relay still gets pictures")
		}
	}
	for len(h.him.Pictures) > 0 {
		<-h.him.Pictures
	}
	h.send(`{"t":"keyframe"}`) // that is for him, too
	for !h.picture().Key {
	}
	time.Sleep(100 * time.Millisecond)
	if slices.ContainsFunc(h.since(n), isPicture) {
		t.Error("the relay gets a key frame that goes directly")
	}

	// What he does comes over both ways and is done once. Codec and quality are asked through the relay.
	for _, m := range []string{
		`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`,
		`{"t":"touch","phase":"up","x":0.5,"y":0.25,"id":0,"n":2}`,
	} {
		must(t, h.him.Hand(m))
		h.send(m)
	}
	h.send(`{"t":"quality","kbps":1500}`, `{"t":"text","text":"Hi","n":3}`)
	h.has("screen: touch down 0 0.50000 0.25000", "screen: touch up 0 0.50000 0.25000", "letters: Hi")
	h.has("screen: keyframe", "screen: kbps 1500")
	if n := strings.Count(strings.Join(h.calls(), "\n"), "screen: touch down"); n != 1 {
		t.Errorf("%d fingers for one", n)
	}

	// The phone turns: the form goes through the relay, the pictures directly.
	h.send(`{"t":"rotate","to":"landscape","n":4}`)
	n = h.sees("the wide form", n, isHello(1744, "avc1.42e028"))

	// He wants the relay again: it begins with a key frame.
	h.him.GivesUp()
	n = h.sees("pictures of the relay", n, isPicture)
	if last := h.since(n - 1)[0]; !isKeyFrame(last) {
		t.Error("the relay's pictures begin without a key frame")
	}
	h.sees("what has gone directly", 0, func(g got) bool { return g.message["t"] == "sent" && g.message["pictures"].(float64) > 3 })
	h.send(`{"t":"key","key":"enter","n":5}`)
	h.has("letters: Hi", "key 40")
	if err := h.end(); err != nil {
		t.Error(err)
	}
	for _, secret := range []string{"127.0.0.1", "0.25", "Hi", "candidate"} {
		if strings.Contains(h.log.String(), secret) {
			t.Errorf("the log has %q", secret)
		}
	}
}

// On a line that is known to be narrow the first pictures go over one way only, or each would take twice as long. When he does not see them, the
// relay goes on with a key frame.
func TestDirectWay_OnANarrowLine(t *testing.T) {
	h := visitedAt(newWorld(t), "h264", `{"t":"quality","kbps":700}`)
	n := len(h.since(0))
	if p := h.picture(); !p.Key {
		t.Error("the first picture is no key frame")
	}
	time.Sleep(soLong / 2)
	if all := h.since(n); len(all) > 1 && slices.ContainsFunc(all[1:], isPicture) { // one may have been on its way
		t.Error("the relay gets pictures too")
	}
	h.has("screen: kbps 700", "screen: keyframe", "screen: kbps 700")
	n = h.sees("pictures of the relay", len(h.since(0)), isPicture)
	if !isKeyFrame(h.since(n - 1)[0]) {
		t.Error("they begin without a key frame")
	}
	if err := h.end(); err != nil {
		t.Error(err)
	}
}

// A page that shows JPEG gets H.264 as soon as the direct way is there, and JPEG again when it is not any more.
func TestDirectWay_AndJPEG(t *testing.T) {
	h := visited(t, "jpeg")
	n := h.sees("H.264", 0, isHello(800, "avc1.42e028"))
	h.picture()
	h.him.Sees()
	h.has("screen: codec jpeg", "screen: codec h264")
	h.send(`{"t":"codec","want":"jpeg"}`) // does not count now
	h.him.GivesUp()
	n = h.sees("JPEG", n, isHello(800, "jpeg"))
	n = h.sees("a picture", n, isPicture)
	if p := h.since(n - 1)[0]; p.picture[0] != wire.JPEG {
		t.Error("the picture is none in JPEG")
	}
	if err := h.end(); err != nil {
		t.Error(err)
	}
}

// The connection to the relay is lost, and the visitor sees the phone directly: he goes on, with his finger on
// the glass.
func TestDirectWay_WithoutTheRelay(t *testing.T) {
	h := visited(t, "h264")
	h.picture()
	h.him.Sees()
	h.has("screen: keyframe", "screen: kbps 2500")
	must(t, h.him.Hand(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`))
	h.has("screen: touch down 0 0.50000 0.25000")
	h.relay.say(503)
	_ = h.conn.CloseNow()
	time.Sleep(time.Second)
	for len(h.him.Pictures) > 0 {
		<-h.him.Pictures
	}
	h.picture()
	must(t, h.him.Hand(`{"t":"touch","phase":"move","x":0.5,"y":0.375,"id":0,"n":2}`))
	h.has("screen: touch move 0 0.50000 0.37500")

	h.relay.say(0)
	h.connected()
	if g := h.next(); !isHello(800, "avc1.42e028")(g) {
		t.Errorf("no hello: %v", g.message)
	}
	if g := h.next(); !isState(running)(g) {
		t.Errorf("no state: %v", g.message)
	}
	// He may have lifted his finger, and the word was lost: so it goes up now, and what is left of its way does nothing.
	h.has("screen: touch move 0 0.50000 0.37500", "screen: touch up 0 0.50000 0.37500")
	h.send(`{"t":"touch","phase":"move","x":0.5,"y":0.4,"id":0,"n":3}`, `{"t":"touch","phase":"up","x":0.5,"y":0.375,"id":0,"n":4}`)
	h.send(`{"t":"touch","phase":"down","x":0.75,"y":0.5,"id":0,"n":5}`)
	h.has("screen: touch down 0 0.75000")
	all := strings.Join(h.calls(), "\n")
	if strings.Contains(all, "0.40000") {
		t.Error("his finger goes on in the middle of its way")
	}
	if n := strings.Count(all, "screen: touch up"); n != 1 {
		t.Errorf("his finger went up %d times", n)
	}
	h.send(`{"t":"touch","phase":"up","x":0.75,"y":0.5,"id":0,"n":6}`)
	h.send(`{"t":"way","try":1,"way":"relay"}`)
	for _, g := range h.until("a picture of the relay", isPicture) {
		if g.picture != nil && !isKeyFrame(g) {
			t.Error("the relay's pictures begin without a key frame, or before he wants them")
		}
	}

	// He does not see a picture directly any more: his finger goes up when the relay is lost.
	h.send(`{"t":"touch","phase":"down","x":0.25,"y":0.5,"id":0,"n":7}`)
	h.has("screen: touch down 0 0.25000 0.50000")
	_ = h.conn.CloseNow()
	h.has("screen: touch down 0 0.25000 0.50000", "screen: touch up 0 0.25000 0.50000")
	h.connected()
	h.until("a picture", isKeyFrame)
	if err := h.end(); err != nil {
		t.Error(err)
	}
}

// The owner does not want that a visitor sees the address of his home.
func TestDirectWay_Off(t *testing.T) {
	t.Setenv("DEMO_DIRECT", "off")
	w := newWorld(t)
	w.connected()
	if hello := w.next(); hello.message["direct"] != nil {
		t.Errorf("hello says %v", hello.message)
	}
	w.send(`{"t":"direct","try":1,"stun":[]}`)
	w.until("no", func(g got) bool { return g.message["t"] == "way" && g.message["way"] == "relay" })
	if err := w.end(); err != nil {
		t.Error(err)
	}
}
