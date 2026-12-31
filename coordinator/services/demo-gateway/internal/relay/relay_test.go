package relay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

// The listener for the other pods waits for no body longer, and takes none larger, than the one
// for the outside.
func TestInternal_Bodies(t *testing.T) {
	p := newEnv(t).pod()
	path := "/internal/v1/demos/" + demoID + "/view"
	for _, length := range []bool{true, false} {
		for size, want := range map[int]int{64 << 10: http.StatusUnauthorized, 64<<10 + 1: http.StatusRequestEntityTooLarge} {
			var body io.Reader = strings.NewReader(strings.Repeat(" ", size))
			if !length {
				body = io.MultiReader(body) // the client cannot ask this one
			}
			req, err := http.NewRequest("GET", "http://"+p.Self+path, body)
			if err != nil {
				t.Fatal(err)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != want {
				t.Errorf("%d bytes (their number is told: %v): %s, want %d", size, length, res.Status, want)
			}
		}
	}

	conn, err := net.Dial("tcp", p.Self)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	begin := time.Now()
	_ = conn.SetReadDeadline(begin.Add(100 * second))
	if _, err := io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("a body that never comes: %v", err)
	}
	_ = res.Body.Close()
	if took := time.Since(begin); took < firstWithin*second {
		t.Errorf("a body that never comes had only %s", took)
	}
}

// The same demo with both sockets in one pod, and with one in another pod.
func TestDemo(t *testing.T) {
	for _, pods := range []int{1, 2} {
		t.Run(fmt.Sprint(pods, " pods"), func(t *testing.T) {
			e := newEnv(t)
			a := e.pod()
			b := a
			if pods == 2 {
				b = e.pod()
			}
			v, d := e.running(a, b)
			if got := v.all(); len(got) < 2 || is(got[0], "t") != "demo" || is(got[0], "place") != 1.0 || is(got[0], "platform") != "android" || got[1] != hello {
				t.Errorf("the visitor reads %q", got)
			}
			e.eventually("running", v.has(`"state":"running"`))
			if err := d.show(2, false, 200); err != nil {
				t.Fatal(err)
			}
			e.eventually("the second picture", v.saw(2))
			d.send(`{"t":"keyboard","shown":true}`)
			e.eventually("the keyboard", v.has(`{"t":"keyboard","shown":true}`))

			sent := []string{
				`{"id":0,"y":0.25392,"x":0.5,"more":1,"phase":"down","t":"touch"}`, `{"t":"shell"}`,
				`{"t":"touch","phase":"up","x":0.5,"y":0.25392,"id":0}`, `{"t":"text","text":"a secret word"}`, `{"t":"key","key":"enter"}`,
				`{"t":"button","name":"home"}`, `{"t":"button","name":"back"}`, `{"t":"rotate","to":"landscape"}`, `{"t":"quality","kbps":1500}`,
				`{"t":"link","id":1,"link":"example://pay?to='$(id)'&ask=\"b\";c"}`, `{"t":"restart"}`}
			for _, m := range sent {
				v.send(m)
			}
			e.eventually("the last message", d.has("restart"))
			got := slices.DeleteFunc(d.all(), func(s string) bool { return strings.Contains(s, "keyframe") })
			want := append([]string{`{"t":"touch","phase":"down","x":0.5,"y":0.25392,"id":0}`}, sent[2:]...)
			if !slices.Equal(got, want) {
				t.Errorf("the device reads %q, want %q", got, want)
			}
			v.send(`{"t":"end"}`)
			v.closes("the visitor", websocket.StatusNormalClosure)
			d.closes("the device", websocket.StatusNormalClosure)
			e.endsWith(control.EndedByVisitor)
			if last := v.all()[len(v.all())-1]; is(last, "state") != "ended" || is(last, "reason") != "ended_by_visitor" {
				t.Errorf("the last word is %s", last)
			}
			if v.wrong != "" {
				t.Error(v.wrong)
			}
			for _, secret := range []string{"a secret word", viewerKey, deviceKey, "0.25392", "token-of"} {
				if strings.Contains(e.logs.String(), secret) {
					t.Errorf("the log has %q:\n%s", secret, e.logs)
				}
			}
			for _, p := range []*pod{a, b} {
				e.eventually("nothing is left", func() bool { return p.open() == 0 && p.session(demoID, 1) == nil })
			}
		})
	}
}

// The visitor is much slower than the device. That one is not slowed down, what waits is
// bounded, and he sees only pictures that can be shown.
func TestSlowVisitor(t *testing.T) {
	for _, pods := range []int{1, 2} {
		t.Run(fmt.Sprint(pods, " pods"), func(t *testing.T) {
			e := newEnv(t)
			a, b := e.pod(), e.pod()
			if pods == 1 {
				b = a
			}
			v := e.dial(a, "view", http.Header{"Origin": {site}})
			v.send(`{"t":"view","key":"` + viewerKey + `"}`)
			v.slow.Store(true)
			go v.read()
			e.eventually("the session", func() bool { return a.session(demoID, 1) != nil })
			s := a.session(demoID, 1)
			d := e.device(b)
			d.send(hello)
			var most int
			sent := uint32(0)
			begin := time.Now()
			for total := 0; total < 80<<20; {
				sent++
				key, size := sent%30 == 1, 40<<10
				if key {
					size = 200 << 10
				}
				if err := d.show(sent, key, size); err != nil {
					t.Fatal(err)
				}
				total += size
				if sent%20 == 0 {
					v.send(`{"t":"key","key":"tab"}`)
				}
				s.mu.Lock()
				if s.viewer != nil {
					s.viewer.line.mu.Lock()
					most = max(most, s.viewer.line.bytes)
					if n := len(s.viewer.line.items); n > lineMessages+lineShorts {
						t.Errorf("%d messages wait", n)
					}
					s.viewer.line.mu.Unlock()
				}
				s.mu.Unlock()
			}
			// Had it waited for him, nothing had been dropped. The time says less: a busy machine
			// needs long for 80 MiB without anybody waiting.
			v.mu.Lock()
			if got := len(v.pictures); got > int(sent)*3/4 {
				t.Errorf("he has %d of %d pictures already: the device waited for him", got, sent)
			}
			v.mu.Unlock()
			if most > lineBytes {
				t.Errorf("%d bytes waited", most)
			}
			v.slow.Store(false)
			e.eventually("he goes on with a new key frame", func() bool {
				sent++
				if err := d.show(sent, sent%10 == 0, 1000); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Millisecond)
				return v.saw(sent - 20)()
			})
			v.mu.Lock()
			defer v.mu.Unlock()
			if v.wrong != "" {
				t.Error(v.wrong)
			}
			if len(v.pictures) > int(sent)*3/4 {
				t.Errorf("he got %d of %d: this test shows nothing", len(v.pictures), sent)
			}
			if n := strings.Count(strings.Join(d.all(), ""), "keyframe"); n == 0 || time.Duration(n) > time.Since(begin)/second+2 {
				t.Errorf("%d key frames were asked for in %d seconds", n, time.Since(begin)/second)
			}
		})
	}
}

// What waits has an end whatever the device sends, also when no key frame comes any more.
func TestLine_HasAnEnd(t *testing.T) {
	put := func(l *line, key bool, size int) (dropped int, ask bool) {
		return l.picture(&wire.Picture{Out: make([]byte, size), Key: key})
	}
	for name, size := range map[string]int{"in number": 100, "in bytes": 100 << 10} {
		l := newLine(time.Hour)
		put(l, true, size)
		full := false
		for range 1000 {
			dropped, ask := put(l, false, size)
			if len(l.items) > lineMessages || l.bytes > lineBytes {
				t.Fatalf("%s: %d pictures with %d bytes wait", name, len(l.items), l.bytes)
			}
			if full && (dropped != 1 || !ask) {
				t.Fatalf("%s: a picture that nobody can show: %d dropped, asks %v", name, dropped, ask)
			}
			full = full || ask
		}
		if !full || len(l.items) != 0 {
			t.Errorf("%s: %d pictures of before wait", name, len(l.items))
		}
		if _, ask := put(l, true, size); ask || len(l.items) != 1 {
			t.Errorf("%s: it does not go on with a key frame", name)
		}
	}
	l := newLine(10 * time.Millisecond)
	put(l, true, 1)
	time.Sleep(20 * time.Millisecond)
	if dropped, ask := put(l, false, 1); dropped != 2 || !ask {
		t.Errorf("old pictures: %d dropped, asks %v", dropped, ask)
	}
}

// A key frame needs longer on a narrow line than a picture may wait. Dropping those behind it would take another key frame, and then the next.
func TestLine_BehindAKeyFrame(t *testing.T) {
	put := func(l *line, key bool) (dropped int, ask bool) {
		return l.picture(&wire.Picture{Out: make([]byte, 100), Key: key})
	}
	p := newPaced(nil, time.Second, nil)
	l := newLine(10 * time.Millisecond)
	l.waitsFor(p.behind)
	put(l, true)
	if _, _, err := l.next(bg); err != nil {
		t.Fatal(err)
	}
	p.sent = 100
	p.keyed(time.Now())
	put(l, false)
	time.Sleep(30 * time.Millisecond)
	if dropped, ask := put(l, false); dropped != 0 || ask {
		t.Errorf("a key frame is on its way: %d dropped, asks %v", dropped, ask)
	}
	p.mu.Lock()
	p.reads(p.key, time.Now())
	p.mu.Unlock()
	if long := p.behind(); long < 30*time.Millisecond {
		t.Errorf("it has taken %v", long)
	}
	p.rests()
	if dropped, ask := put(l, false); dropped != 3 || !ask {
		t.Errorf("nothing is in the way any more: %d dropped, asks %v", dropped, ask)
	}
	// It has an end all the same.
	p.sent = 200
	p.keyed(time.Now().Add(-time.Hour))
	if long := l.may(); long != 2*longest*l.oldest {
		t.Errorf("a key frame that never comes: %v", long)
	}
}

// Short messages are never dropped, so their number has an end.
func TestLine_ShortMessagesHaveAnEnd(t *testing.T) {
	l := newLine(second)
	for n := range lineShorts {
		if !l.short([]byte("x"), false) {
			t.Fatalf("message %d finds no place", n)
		}
	}
	if l.short([]byte("x"), false) {
		t.Error("one more than there are places")
	}
}

// A visitor who takes nothing at all is gone after a while. The device does not notice.
func TestVisitorWhoTakesNothing(t *testing.T) {
	e := newEnv(t)
	e.gate.answer.State.Away = 15
	p := e.pod()
	conn, _, err := websocket.Dial(bg, p.url+"/v1/demos/"+demoID+"/view", &websocket.DialOptions{HTTPClient: small, Subprotocols: []string{wire.Protocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	if err := conn.Write(bg, websocket.MessageText, []byte(`{"t":"view","key":"`+viewerKey+`"}`)); err != nil {
		t.Fatal(err)
	}
	d := e.device(p)
	d.send(hello)
	for n := uint32(1); e.gate.state().State != control.Ended; n++ {
		begin := time.Now()
		if d.show(n, true, 100<<10) != nil {
			break
		}
		if took := time.Since(begin); took > 10*second {
			t.Fatalf("the device waited %v", took)
		}
	}
	e.endsWith(control.Left)
}

// How long a visitor may be away who waits for a Mac: whoever has closed the page has 30 s, a phone
// that sleeps as long as build-gateway says. That time begins with the last sign of him, not when we
// notice it.
func TestVisitorIsAway(t *testing.T) {
	const away = 120 // seconds
	begin := func(t *testing.T) (*env, *pod) {
		t.Parallel()
		e := newEnv(t)
		e.gate.do(func() { e.gate.answer.State.Away, e.gate.answer.LeaseSeconds = away, 60 })
		return e, e.pod()
	}
	left := func(e *env, since time.Time, from, to int) {
		e.t.Helper()
		e.eventually("the end", func() bool { return e.gate.state().State == control.Ended })
		if took := time.Since(since); took < time.Duration(from)*second || took > time.Duration(to)*second {
			e.t.Errorf("it ended after %d s, want %d to %d", took/second, from, to)
		}
		e.endsWith(control.Left)
	}
	t.Run("the page was closed", func(t *testing.T) {
		e, p := begin(t)
		v := e.visitor(p)
		e.eventually("the state", v.has("waiting"))
		now := time.Now()
		_ = v.conn.Close(websocket.StatusGoingAway, "")
		left(e, now, afterBye, away-50)
	})
	t.Run("the page was closed, in another pod", func(t *testing.T) {
		e, p := begin(t)
		e.device(p).send(hello)
		e.eventually("the device", e.gate.wasSpent)
		v := e.visitor(e.pod())
		e.eventually("the state", v.has("waiting"))
		now := time.Now()
		_ = v.conn.Close(websocket.StatusGoingAway, "")
		left(e, now, afterBye, away-50)
	})
	t.Run("the line has broken", func(t *testing.T) {
		e, p := begin(t)
		v := e.visitor(p)
		e.eventually("the state", v.has("waiting"))
		now := time.Now()
		_ = v.conn.CloseNow()
		left(e, now, away, away+30)
	})
	t.Run("the phone sleeps, and answers nothing", func(t *testing.T) {
		e, p := begin(t)
		conn := e.dial(p, "view", http.Header{"Origin": {site}})
		conn.send(`{"t":"view","key":"` + viewerKey + `"}`) // and nobody reads, so no ping has an answer
		now := time.Now()
		here := func() (yes bool) { e.gate.do(func() { yes = e.gate.viewer }); return }
		e.eventually("he is here", here)
		e.eventually("he is not: no Mac may be ordered for him", func() bool { return !here() })
		if took := time.Since(now); took > (pingEvery+pongWithin+3*renewEvery)*second {
			t.Errorf("that took %d s", took/second)
		}
		left(e, now, away-5, away+40)
	})
	t.Run("a Mac works for him now, and nobody has to stay", func(t *testing.T) {
		e, p := begin(t)
		v := e.visitor(p)
		e.eventually("the state", v.has(`"away_seconds":120`))
		e.gate.do(func() { e.gate.answer.State.State, e.gate.answer.State.Away = "starting", 0 })
		e.eventually("the new state", v.has(`"state":"starting"`))
		_ = v.conn.Close(websocket.StatusGoingAway, "")
		time.Sleep(2 * away * second)
		if st := e.gate.state(); st.State != "starting" {
			t.Errorf("it is %s: %s", st.State, st.Reason)
		}
	})
	t.Run("he is back, and has the whole time again", func(t *testing.T) {
		e, p := begin(t)
		v := e.visitor(p)
		e.eventually("the state", v.has("waiting"))
		_ = v.conn.Close(websocket.StatusGoingAway, "")
		v = e.visitor(p)
		e.eventually("the state again", v.has("waiting"))
		now := time.Now()
		_ = v.conn.CloseNow()
		left(e, now, away, away+30)
	})
}

// small makes connections that hold little on the way, so that a test need not send much.
var small = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	if err == nil {
		err = c.(*net.TCPConn).SetReadBuffer(4 << 10)
	}
	return c, err
}}}

// A device that takes nothing is lost, and what the visitor sends does not pile up here.
func TestSlowDevice(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	v := e.visitor(p)
	e.eventually("the visitor is there", v.has(`"t":"demo"`))
	conn, _, err := websocket.Dial(bg, p.url+"/v1/demos/"+demoID+"/device", &websocket.DialOptions{HTTPClient: small, Subprotocols: []string{wire.Protocol},
		HTTPHeader: http.Header{"Authorization": {"Bearer " + deviceKey}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	for _, m := range []struct {
		kind websocket.MessageType
		data []byte
	}{{websocket.MessageText, []byte(hello)}, {websocket.MessageBinary, picture(1, 1, true, 10)}} {
		if err := conn.Write(bg, m.kind, m.data); err != nil {
			t.Fatal(err)
		}
	}
	e.eventually("a picture", v.saw(1))
	text := []byte(`{"t":"text","text":"` + strings.Repeat("ü", 1000) + `"}`)
	go func() {
		for v.conn.Write(bg, websocket.MessageText, text) == nil {
		}
	}()
	e.endsWith(control.DeviceLost)
	v.closes("the visitor", websocket.StatusNormalClosure)
}

func TestPace_Visitor(t *testing.T) {
	e := newEnv(t)
	v, d := e.running(e.pod(), e.pod())
	begin := time.Now()
	const n = 5 * visitorRate
	for i := range n {
		v.send(fmt.Sprintf(`{"t":"touch","phase":"move","x":%f,"y":0,"id":0}`, float64(i)/n))
	}
	v.send(`{"t":"restart"}`)
	e.eventually("the last one", d.has("restart"))
	if took := time.Since(begin); took < 7*second/2 {
		t.Errorf("%d messages in %v, that is more than %d a second", n, took, visitorRate)
	}
}

// A device cannot fill the relay's line, however fast its own is.
func TestPace_Device(t *testing.T) {
	const second = 200 * time.Millisecond
	e := newEnv(t)
	p := e.pod(func(o *Options) { o.Second = second })
	v, d := e.running(p, p)
	begin := time.Now()
	for n := range uint32(16) { // 4 MiB may come at once, then 2 in each second
		if err := d.show(n+2, true, 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	d.send(`{"t":"keyboard","shown":true}`)
	e.eventually("what came after them", v.has("keyboard"))
	if took := time.Since(begin); took < 5*second {
		t.Errorf("16 MiB in %v", took)
	}
}

// However often a visitor asks, the device hears it once a second.
func TestPace_KeyFrames(t *testing.T) {
	const second = time.Second // a slow machine must not make many of them right
	e := newEnv(t)
	begin := time.Now()
	p := e.pod(func(o *Options) { o.Second = second })
	v, d := e.running(p, p)
	for range 100 {
		v.send(`{"t":"keyframe"}`)
		time.Sleep(2 * time.Millisecond) // else several of them are one for the relay
	}
	v.send(`{"t":"restart"}`)
	e.eventually("what came after them", d.has("restart"))
	time.Sleep(3 * second / 2)
	n := strings.Count(strings.Join(d.all(), ""), "keyframe")
	if most := int(time.Since(begin)/second) + 1; n < 2 || n > most {
		t.Errorf("the device was asked %d times, at most %d are right", n, most)
	}
}

// A device in a home may have a slow line: its answer to a ping waits behind its pictures.
// Whoever sends is there, and who does neither is gone.
func TestAlive_WithoutPongs(t *testing.T) {
	const second = 20 * time.Millisecond
	e := newEnv(t)
	p := e.pod(func(o *Options) { o.Second = second })
	v := e.visitor(p)
	e.eventually("the visitor is there", v.has(`"t":"demo"`))
	d := e.dial(p, "device", http.Header{"Authorization": {"Bearer " + deviceKey}}) // it never reads, so it never answers
	d.send(hello)
	last := uint32(0)
	for begin := time.Now(); time.Since(begin) < 3*(pingEvery+pongWithin)*second; time.Sleep(second) {
		last++
		if err := d.show(last, true, 100); err != nil {
			t.Fatalf("closed after %v: %v", time.Since(begin), err)
		}
	}
	e.eventually("the last picture", v.saw(last))
	e.endsWith(control.DeviceLost)
}

func TestBrokenAndHuge(t *testing.T) {
	long := `{"t":"text","text":"` + strings.Repeat("x", 5000) + `"}`
	for name, c := range map[string]struct {
		device bool
		kind   websocket.MessageType
		data   string
		code   websocket.StatusCode
	}{
		"broken, visitor":              {false, websocket.MessageText, `{"t":`, wire.CloseBroken},
		"binary, visitor":              {false, websocket.MessageBinary, string(picture(1, 1, true, 10)), wire.CloseBroken},
		"huge, visitor":                {false, websocket.MessageText, long, websocket.StatusMessageTooBig},
		"broken, device":               {true, websocket.MessageText, `{"t":"keyboard"}`, wire.CloseBroken},
		"half a picture, device":       {true, websocket.MessageBinary, "\x01", wire.CloseBroken},
		"huge picture, device":         {true, websocket.MessageBinary, string(picture(1, 2, true, 1<<20+1)), websocket.StatusMessageTooBig},
		"huge short message, device":   {true, websocket.MessageText, long, websocket.StatusMessageTooBig},
		"the largest picture, allowed": {true, websocket.MessageBinary, string(picture(1, 2, true, 1<<20)), 0},
	} {
		for _, pods := range []int{1, 2} {
			t.Run(fmt.Sprint(name, " ", pods), func(t *testing.T) {
				e := newEnv(t)
				a, b := e.pod(), e.pod()
				if pods == 1 {
					b = a
				}
				v, d := e.running(a, b)
				if pods == 2 && !c.device { // the one that is passed on is the visitor
					e = newEnv(t)
					a, b = e.pod(), e.pod()
					d = e.device(b)
					d.send(hello)
					v = e.visitor(a)
					e.eventually("the state", v.has("demo"))
				}
				from := map[bool]*end{true: d, false: v}[c.device]
				if err := from.conn.Write(bg, c.kind, []byte(c.data)); err != nil && c.code == 0 {
					t.Fatal(err)
				}
				switch {
				case c.code == 0:
					e.eventually("the largest picture", v.saw(2))
				case c.device:
					d.closes("the device", c.code)
					e.endsWith(control.DeviceLost)
				default:
					v.closes("the visitor", c.code)
					// He may come again.
					again := e.visitor(a)
					e.eventually("hello, once more", again.has("hello"))
				}
			})
		}
	}
}

// 100 sockets that say nothing cost little, end by themselves and shut nobody out.
func TestIdleSockets(t *testing.T) {
	e := newEnv(t)
	p := e.pod(func(o *Options) { o.Strangers = 101 })
	var before, during runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	goroutines := runtime.NumGoroutine()
	var idle []*end
	for range 100 {
		idle = append(idle, e.dial(p, "view", nil))
	}
	runtime.GC()
	runtime.ReadMemStats(&during)
	if kib := (int64(during.HeapAlloc) - int64(before.HeapAlloc)) / 1024 / 100; kib > 100 { // both ends of each
		t.Errorf("%d KiB for each", kib)
	}
	v := e.visitor(p)
	e.eventually("a real visitor gets in", v.has("demo"))
	for _, c := range idle {
		go c.read()
	}
	for _, c := range idle {
		c.closes("a socket without a word", wire.CloseNoFirst)
	}
	e.eventually("their places are free", func() bool { return p.open() == 1 })
	_ = v.conn.CloseNow()
	e.eventually("the goroutines are gone", func() bool { return runtime.NumGoroutine() <= goroutines+10 })
}

// Every visitor arrives with the same address of our own entry (measured). So whatever one
// of them does without a key, all others with a key get in. The strangers want more than
// three times the places that there are, and open 40 sockets a second.
func TestStrangersShutNobodyOut(t *testing.T) {
	e := newEnv(t)
	a := e.pod(func(o *Options) { o.Strangers = 60 })
	entry := http.Header{"X-Forwarded-For": {"10.0.0.7"}, "Origin": {site}}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 { // each opens five a second, says nothing on four, and tries a key on one
		wg.Go(func() {
			for {
				for i := range 5 {
					conn, _, err := dial(a, "view", entry)
					if err != nil {
						t.Error(err)
						return
					}
					if i == 0 {
						_ = conn.Write(bg, websocket.MessageText, []byte(`{"t":"view","key":"guess"}`))
					}
					defer func() { _ = conn.CloseNow() }()
				}
				select {
				case <-stop:
					return
				case <-time.After(second):
				}
			}
		})
	}
	time.Sleep(2 * second) // now they have every place
	for n := range 20 {
		in := false
		for try := 0; try < 3 && !in; try++ { // the page connects again by itself as well
			v := e.dial(a, "view", entry)
			_ = v.conn.Write(bg, websocket.MessageText, []byte(`{"t":"view","key":"`+viewerKey+`"}`))
			go v.read()
			for !in {
				select {
				case <-v.closed:
				case <-time.After(time.Millisecond):
					in = v.has("demo")()
					continue
				}
				if in = v.has("demo")(); !in && v.code != wire.CloseNoFirst && v.code != -1 {
					t.Errorf("visitor %d: closed with %d", n, v.code)
				}
				break
			}
		}
		if !in {
			t.Fatalf("visitor %d has a key and does not get in", n)
		}
	}
	close(stop)
	wg.Wait()
}

// Whoever has shown his key is no stranger any more: however many come, he stays.
func TestStrangersPutNoVisitorOut(t *testing.T) {
	e := newEnv(t)
	p := e.pod(func(o *Options) { o.Strangers = 5 })
	v, d := e.running(p, p)
	for range 20 {
		e.dial(p, "view", nil)
	}
	if err := d.show(2, false, 100); err != nil {
		t.Fatal(err)
	}
	e.eventually("the next picture", v.saw(2))
}

// slowGate counts how many ask at a time.
type slowGate struct {
	*gateway
	now, most atomic.Int64
}

func (g *slowGate) Hold(ctx context.Context, id string, r control.Request) (*control.Answer, error) {
	n := g.now.Add(1)
	defer g.now.Add(-1)
	for m := g.most.Load(); n > m && !g.most.CompareAndSwap(m, n); m = g.most.Load() {
	}
	time.Sleep(second / 4)
	return g.gateway.Hold(ctx, id, r)
}

// whileHeAsks is a build-gateway whose answer is lost when the caller does not wait for it.
type whileHeAsks struct {
	*gateway
	asked, go_ chan struct{}
}

func (g *whileHeAsks) Hold(ctx context.Context, id string, r control.Request) (*control.Answer, error) {
	a, err := g.gateway.Hold(ctx, id, r)
	if r.Epoch == 0 {
		g.asked <- struct{}{}
		<-g.go_
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return a, err
}

// A visitor goes in the moment in which his key is checked, because he loads the page again. The
// lease is given by then. This pod has to know of it, or nobody has the demo until it is over.
func TestVisitorWhoGoesWhileHisKeyIsChecked(t *testing.T) {
	e := newEnv(t)
	g := &whileHeAsks{gateway: e.gate, asked: make(chan struct{}, 9), go_: make(chan struct{})}
	answer := sync.OnceFunc(func() { close(g.go_) })
	defer answer()
	p := e.pod(func(o *Options) { o.Control, o.Strangers = g, 1 })
	first := e.visitor(p)
	<-g.asked
	e.dial(p, "view", nil) // the only place for a stranger
	first.closes("the first one has to go", -1)
	answer()
	again := e.visitor(p)
	e.eventually("he is in at once", again.has(`"t":"demo"`))
}

// The session that has lost its demo ends later than the next one begins. It takes only itself out.
func TestForget_OnlyItself(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	older, newer := &session{id: demoID, epoch: 1}, &session{id: demoID, epoch: 2}
	p.mu.Lock()
	p.sessions[demoID] = newer
	p.mu.Unlock()
	p.forget(older)
	if p.session(demoID, 1) != nil || p.session(demoID, 2) != newer {
		t.Error("the new session is gone, or the old number still counts")
	}
	p.forget(newer) // it has no loop, and the pod is to stop
}

// However many strangers try keys, build-gateway is asked by a few at a time.
func TestKeysAreCheckedAFewAtATime(t *testing.T) {
	e := newEnv(t)
	g := &slowGate{gateway: e.gate}
	p := e.pod(func(o *Options) { o.Control, o.Checks = g, 3 })
	var all []*end
	for range 20 {
		s := e.dial(p, "view", nil)
		s.send(`{"t":"view","key":"x"}`)
		go s.read()
		all = append(all, s)
	}
	for _, s := range all {
		s.closes("a wrong key", wire.CloseUnknown)
	}
	if n := g.most.Load(); n != 3 {
		t.Errorf("%d at a time, want 3", n)
	}
}

// Strangers play the device of made-up demos while build-gateway takes its time. Only so many of
// them wait, and the visitor and the device of a demo that is here wait behind none of them.
func TestStrangersWhoPlayADevice(t *testing.T) {
	e := newEnv(t)
	g := newHangs(e.gate, func(id string, _ control.Request) bool { return id != demoID })
	defer g.answers(nil)
	p := e.pod(func(o *Options) { o.Control, o.Strangers, o.Checks = g, 10, 3 })
	v := e.visitor(p)
	e.eventually("he is in", v.has(`"t":"demo"`))
	e.crowd(p, "ffffffffffffffffffffffffffffffff", 30, 10)
	e.empties(p, "ffffffffffffffffffffffffffffffff", g, 10)
	again := e.visitor(p)
	e.eventually("a visitor who comes again is in", again.has(`"t":"demo"`))
	d := e.device(p)
	d.send(hello)
	e.eventually("the device of the demo is in", again.has("hello"))
}

// Somebody who knows a demo, because it is his own, plays its device again and again.
func TestVisitorWhoPlaysHisDevice(t *testing.T) {
	e := newEnv(t)
	g := newHangs(e.gate, func(_ string, r control.Request) bool { return r.As == control.AsDevice })
	defer g.answers(nil)
	p := e.pod(func(o *Options) { o.Control, o.PerDemo = g, 4 })
	v := e.visitor(p)
	e.eventually("he is in", v.has(`"t":"demo"`))
	e.crowd(p, demoID, 30, 4)
	e.empties(p, demoID, g, 4)
}

// empties lets those go who wait, and then as many have a place as before.
func (e *env) empties(p *pod, id string, g *hangs, places int) {
	e.t.Helper()
	g.answers(nil)
	e.eventually("their places are free", func() bool {
		if s := p.here(id); s != nil {
			return s.knocking.Load() == 0
		}
		return len(p.devices) == 0
	})
	g.answers(make(chan struct{}))
	e.crowd(p, id, 30, places)
}

// crowd lets so many play the device of a demo at once. All but those for whom there is a place
// have to hear at once that there is none.
func (e *env) crowd(p *pod, id string, callers, places int) {
	e.t.Helper()
	answers := make(chan int, callers)
	for range callers {
		go func() {
			r, _ := http.NewRequest(http.MethodGet, p.url+"/v1/demos/"+id+"/device", nil)
			r.Header.Set("Sec-WebSocket-Protocol", wire.Protocol)
			res, err := http.DefaultClient.Do(r)
			if err != nil {
				answers <- 0
				return
			}
			_ = res.Body.Close()
			answers <- res.StatusCode
		}()
	}
	for range callers - places {
		select {
		case code := <-answers:
			if code != http.StatusServiceUnavailable {
				e.t.Errorf("one too many: %d", code)
			}
		case <-time.After(3 * second):
			e.t.Fatal("more of them wait than there are places")
		}
	}
}

// hangs is a build-gateway that gives no answer to some questions.
type hangs struct {
	*gateway
	at    func(id string, r control.Request) bool
	mu    sync.Mutex
	until chan struct{} // nil: it answers
}

func newHangs(g *gateway, at func(id string, r control.Request) bool) *hangs {
	return &hangs{gateway: g, at: at, until: make(chan struct{})}
}

func (h *hangs) Hold(ctx context.Context, id string, r control.Request) (*control.Answer, error) {
	if h.at(id, r) {
		h.mu.Lock()
		until := h.until
		h.mu.Unlock()
		if until != nil {
			<-until
		}
	}
	return h.gateway.Hold(ctx, id, r)
}

// answers lets all go who wait. With until it hangs again from then on.
func (h *hangs) answers(until chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.until != nil {
		close(h.until)
	}
	h.until = until
}

// Strangers who answer nothing, not even that they were sent away for a wrong key, hold no
// more sockets than there are places.
func TestStrangersWhoAnswerNothing(t *testing.T) {
	e := newEnv(t)
	p := e.pod(func(o *Options) { o.Strangers = 10 })
	var all []net.Conn
	for i := range 30 {
		c := silent(t, p)
		if i%2 == 0 {
			say(c)
		}
		all = append(all, c)
	}
	if n := stillOpen(all...); n > 10 {
		t.Errorf("%d strangers are still there, with 10 places", n)
	}
}

// stillOpen counts the connections that are open for two seconds more. Close of the library
// waits five for an answer.
func stillOpen(all ...net.Conn) int {
	var n atomic.Int64
	var wg sync.WaitGroup
	for _, c := range all {
		wg.Go(func() {
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err := io.Copy(io.Discard, c); errors.Is(err, os.ErrDeadlineExceeded) {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	return int(n.Load())
}

// silent is a stranger's connection that answers nothing, also no close.
func silent(t *testing.T, p *pod) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(p.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_, _ = io.WriteString(c, "GET /v1/demos/"+demoID+"/view HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Protocol: "+wire.Protocol+"\r\n\r\n")
	if line, err := bufio.NewReader(c).ReadString('\n'); err != nil || !strings.Contains(line, "101") {
		t.Fatal(line, err)
	}
	return c
}

// say sends a wrong key.
func say(c net.Conn) {
	const text = `{"t":"view","key":"x"}`
	_, _ = c.Write(append([]byte{0x81, 0x80 | byte(len(text)), 0, 0, 0, 0}, text...))
}

// 30 demos of 30 visitors, all with the address of the entry.
func TestManyVisitorsWithOneAddress(t *testing.T) {
	e := newEnv(t)
	e.gate.anyDemo = true
	p := e.pod()
	for i := range 30 {
		conn, _, err := websocket.Dial(bg, fmt.Sprintf("%s/v1/demos/%032x/view", p.url, i), &websocket.DialOptions{Subprotocols: []string{wire.Protocol}, HTTPHeader: http.Header{"X-Forwarded-For": {"10.0.0.7"}}})
		if err != nil {
			t.Fatalf("visitor %d: %v", i, err)
		}
		v := &end{t: t, conn: conn, closed: make(chan struct{})}
		t.Cleanup(func() { _ = conn.CloseNow() })
		v.send(`{"t":"view","key":"` + viewerKey + `"}`)
		go v.read()
		e.eventually(fmt.Sprint("visitor ", i, " gets in"), v.has("demo"))
	}
	if p.open() != 30 {
		t.Errorf("%d sockets", p.open())
	}
}

// What one demo can use up is bounded, and so is the whole.
func TestPlaces(t *testing.T) {
	h, err := New(Options{Control: &gateway{}, Self: "a:1", Token: "t", Sockets: 3, PerDemo: 2})
	if err != nil {
		t.Fatal(err)
	}
	take := func(id string, want bool) func() {
		t.Helper()
		free, ok := h.place(id)
		if ok != want {
			t.Errorf("a place for %s: %v", id, ok)
		}
		return free
	}
	free := take("a", true)
	take("a", true)
	take("a", false)
	take("b", true)
	take("c", false)
	free()
	take("c", true)
	if len(h.perDemo) != 3 {
		t.Errorf("%v", h.perDemo)
	}
}

func TestRefusals(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	key := func(k string) http.Header { return http.Header{"Authorization": {"Bearer " + k}} }
	status := func(h http.Header) int {
		conn, res, err := dial(p, "device", h)
		if err == nil {
			_ = conn.CloseNow()
		}
		return res.StatusCode
	}
	fromPage := key(deviceKey)
	fromPage.Set("Origin", site)
	for name, c := range map[string]struct {
		h    http.Header
		want int
	}{"no key": {nil, 401}, "a wrong key": {key("x"), 401}, "the visitor's key": {key(viewerKey), 401}, "from a website": {fromPage, 403}} {
		if got := status(c.h); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	if _, res, err := dial(p, "view", http.Header{"Origin": {"https://evil.example"}}); err == nil || res.StatusCode != 403 {
		t.Errorf("another website: %v", err)
	}
	res, err := http.Get(p.url + "/v1/demos/" + demoID + "/view")
	if err != nil || res.StatusCode != 400 {
		t.Errorf("no WebSocket: %v %v", res, err)
	}
	e.gate.do(func() { e.gate.away = true })
	if got := status(key(deviceKey)); got != 503 {
		t.Errorf("nobody can be asked: %d", got)
	}
	e.gate.do(func() { e.gate.away = false })
	stranger := e.dial(p, "view", nil)
	stranger.send(`{"t":"view","key":"x"}`)
	go stranger.read()
	stranger.closes("a wrong key", wire.CloseUnknown)
	_, d := e.running(p, p)
	if got := status(key(deviceKey)); got != 409 {
		t.Errorf("a second device: %d", got)
	}
	_ = d.conn.CloseNow()
	e.endsWith(control.DeviceLost)
	e.gate.do(func() { e.gate.spent = false })
	if got := status(key(deviceKey)); got != 410 {
		t.Errorf("after the end: %d", got)
	}
	late := e.visitor(p)
	late.closes("a visitor after the end", websocket.StatusNormalClosure)
	if !late.has(`"reason":"device_lost"`)() {
		t.Errorf("he reads %q", late.all())
	}
	// The listener for the pods wants their token.
	res, err = http.Get("http://" + p.Self + "/internal/v1/demos/" + demoID + "/viewer")
	if err != nil || res.StatusCode != 401 {
		t.Errorf("%v %v", res, err)
	}
}

// The answer to the first connection got lost, and the device connects again with the
// same key. The first one that says hello is the device.
func TestDevice_FirstHelloCounts(t *testing.T) {
	e := newEnv(t)
	a, b := e.pod(), e.pod()
	v := e.visitor(a)
	e.eventually("the visitor is there", v.has(`"t":"demo"`))
	first, other := e.device(a), e.device(b)
	if err := first.show(1, true, 10); err != nil { // before the hello: dropped
		t.Fatal(err)
	}
	time.Sleep(2 * second)
	if v.saw(1)() {
		t.Error("a picture of a device that has not said hello")
	}
	other.send(hello)
	e.eventually("asked for a key frame", other.has("keyframe"))
	first.send(hello)
	first.closes("the other one", wire.CloseReplaced)
	silent := newEnv(t)
	d := silent.device(silent.pod())
	d.closes("a device without a hello", wire.CloseNoFirst)
	if silent.gate.wasSpent() {
		t.Error("its key is spent")
	}
}

func TestVisitorComesAgain(t *testing.T) {
	e := newEnv(t)
	a, b := e.pod(), e.pod()
	v, d := e.running(a, a)
	d.send(`{"t":"state","state":"running"}`)
	d.send(`{"t":"keyboard","shown":true}`)
	e.eventually("keyboard", v.has("keyboard"))
	v.send(`{"t":"touch","phase":"down","x":0.1,"y":0.2,"id":0}`)
	v.send(`{"t":"touch","phase":"down","x":0.3,"y":0.4,"id":1}`)
	v.send(`{"t":"touch","phase":"move","x":0.5,"y":0.6,"id":1}`)
	e.eventually("two fingers", d.has("0.6"))
	asked := strings.Count(strings.Join(d.all(), ""), "keyframe")

	again := e.visitor(b)
	v.closes("the page in the old tab", wire.CloseReplaced)
	e.eventually("everything again", again.has("keyboard"))
	got := again.all()
	if is(got[0], "t") != "demo" || got[1] != hello || got[2] != `{"t":"state","state":"running"}` || got[3] != `{"t":"keyboard","shown":true}` {
		t.Errorf("%q", got)
	}
	for _, up := range []string{`{"t":"touch","phase":"up","x":0.1,"y":0.2,"id":0}`, `{"t":"touch","phase":"up","x":0.5,"y":0.6,"id":1}`} {
		e.eventually("the finger is lifted", d.has(up))
	}
	e.eventually("a key frame is asked for", func() bool { return strings.Count(strings.Join(d.all(), ""), "keyframe") > asked })
	_ = d.show(2, false, 10) // he cannot show that one
	_ = d.show(3, true, 10)
	_ = d.show(4, false, 10)
	e.eventually("a picture", again.saw(4))
	if again.pictures[0] != 3 {
		t.Errorf("%v", again.pictures)
	}
}

// After a turn the size changes: the pictures of the old one are of no use.
func TestNewHello(t *testing.T) {
	l := newLine(time.Hour)
	p := func(n uint32, key bool) *wire.Picture {
		out, err := wire.ReadPicture(picture(1, n, key, 10))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	l.picture(p(1, true))
	l.picture(p(2, false))
	l.short([]byte("hello"), true)
	if _, ask := l.picture(p(3, false)); !ask {
		t.Error("no key frame is asked for")
	}
	l.picture(p(4, true))
	var got []string
	for range 2 {
		it, _, _ := l.next(bg)
		if it.picture {
			got = append(got, fmt.Sprint(it.data[7]))
		} else {
			got = append(got, string(it.data))
		}
	}
	if !slices.Equal(got, []string{"hello", "4"}) || l.bytes != 0 {
		t.Errorf("%v, %d bytes", got, l.bytes)
	}
}

// Of JPEG only the newest one waits, and one that is not what hello said is dropped.
func TestJPEG(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	v := e.visitor(p)
	e.eventually("the visitor is there", v.has(`"t":"demo"`))
	d := e.device(p)
	d.send(strings.Replace(hello, "avc1.640032", "jpeg", 1))
	_ = d.show(1, true, 10)
	d.send(`{"t":"keyboard","shown":true}`) // comes behind the picture, had that been passed on
	e.eventually("the keyboard", v.has("keyboard"))
	if v.saw(1)() {
		t.Error("H.264, and hello said JPEG")
	}
	_ = d.conn.Write(bg, websocket.MessageBinary, picture(2, 2, false, 10))
	e.eventually("the JPEG", v.saw(2))
	l := newLine(time.Hour)
	for range 100 {
		l.picture(&wire.Picture{Out: make([]byte, 500<<10), Key: true, JPEG: true})
	}
	if len(l.items) != 1 {
		t.Errorf("%d wait", len(l.items))
	}
}

func TestEnds(t *testing.T) {
	t.Run("idle, with a warning that is taken back", func(t *testing.T) {
		e := newEnv(t)
		e.gate.answer.IdleSeconds = 60
		p := e.pod()
		v, d := e.running(p, p)
		e.eventually("the warning", v.has(`"warning","reason":"idle"`))
		v.send(`{"t":"stay"}`)
		e.eventually("no warning", v.has(`"warning","reason":"none"`))
		if d.has("stay")() {
			t.Error("the device got it")
		}
		if e.gate.state().State == control.Ended {
			t.Fatal("ended")
		}
		v.closes("the visitor", websocket.StatusNormalClosure)
		e.endsWith(control.Idle)
	})
	t.Run("a page that changes the quality by itself is idle", func(t *testing.T) {
		e := newEnv(t)
		e.gate.answer.IdleSeconds = 31
		p := e.pod()
		v, _ := e.running(p, p)
		go func() {
			for v.conn.Write(bg, websocket.MessageText, []byte(`{"t":"quality","kbps":1500}`)) == nil {
				time.Sleep(second)
			}
		}()
		e.endsWith(control.Idle)
	})
	t.Run("a page that asks for its line gets an answer, and is idle all the same", func(t *testing.T) {
		e := newEnv(t)
		e.gate.answer.IdleSeconds = 31
		p := e.pod()
		v, d := e.running(p, p)
		go func() {
			for v.conn.Write(bg, websocket.MessageText, []byte(`{"t":"line"}`)) == nil {
				time.Sleep(second)
			}
		}()
		e.eventually("the answer", v.has(`{"t":"line","paces":true}`))
		if d.has(`"line"`)() {
			t.Error("the device got it")
		}
		e.endsWith(control.Idle)
	})
	t.Run("idle, with nobody on the page", func(t *testing.T) {
		e := newEnv(t)
		e.gate.answer.IdleSeconds = 60
		v, d := e.running(e.pod(), e.pod())
		_ = v.conn.Close(websocket.StatusGoingAway, "")
		d.closes("the device", websocket.StatusNormalClosure)
		e.endsWith(control.Idle)
	})
	t.Run("the device says good-bye", func(t *testing.T) {
		e := newEnv(t)
		v, d := e.running(e.pod(), e.pod())
		_ = d.conn.Close(websocket.StatusNormalClosure, "")
		v.closes("the visitor", websocket.StatusNormalClosure)
		e.endsWith(control.DeviceLost)
	})
	t.Run("by build-gateway", func(t *testing.T) {
		e := newEnv(t)
		v, d := e.running(e.pod(), e.pod())
		e.gate.do(func() { e.gate.answer.State.State, e.gate.answer.State.Reason = control.Ended, "link_ended" })
		v.closes("the visitor", websocket.StatusNormalClosure)
		d.closes("the device", websocket.StatusNormalClosure)
		if !v.has(`"reason":"link_ended"`)() {
			t.Errorf("%q", v.all())
		}
	})
	t.Run("while build-gateway is away", func(t *testing.T) {
		e := newEnv(t)
		p := e.pod()
		v, _ := e.running(p, p)
		e.gate.do(func() { e.gate.away = true })
		v.send(`{"t":"end"}`)
		v.closes("the visitor", websocket.StatusNormalClosure)
		if !v.has(`"reason":"ended_by_visitor"`)() {
			t.Errorf("%q", v.all())
		}
	})
}

// Whether a connected Mac can run his phone at all he reads at once, and then what kind of computer could.
func TestStateSaysThatNoneCan(t *testing.T) {
	e := newEnv(t)
	v := e.visitor(e.pod())
	e.eventually("place 1", v.has(`"place":1`))
	if v.has("none_can")() {
		t.Error("one can")
	}
	now := time.Now()
	e.gate.do(func() {
		e.gate.answer.State.NoneCan, e.gate.answer.State.CouldRun = true, "a Mac with macOS 26 or newer"
	})
	e.eventually("none can", v.has(`"none_can":true,"could_run":"a Mac with macOS 26 or newer"`))
	if took := time.Since(now); took > 5*second {
		t.Errorf("he reads it after %s", took)
	}
}

// The place in the line comes with the renewal of the lease, and only when it is new.
func TestStateGoesToTheVisitor(t *testing.T) {
	e := newEnv(t)
	v := e.visitor(e.pod())
	e.eventually("place 1", v.has(`"place":1`))
	if v.has("builds_before")() {
		t.Error("nobody knows how many builds are before him")
	}
	e.gate.do(func() { e.gate.answer.State.Builds = new(int) }) // none is not the same
	e.eventually("no build", v.has(`"builds_before":0`))
	e.gate.do(func() { e.gate.answer.State.Waited = 7 })
	var n, now int
	e.gate.do(func() { n = e.gate.calls })
	e.eventually("some renewals", func() bool { e.gate.do(func() { now = e.gate.calls }); return now > n+2 })
	if len(v.all()) != 2 {
		t.Errorf("%q", v.all())
	}
	e.gate.do(func() { e.gate.answer.State.State, e.gate.answer.State.Place = "starting", 0 })
	e.eventually("starting", v.has(`"state":"starting"`))
}

// The pod lost its lease: another one has the demo, and both ends have to go there.
func TestLeaseLost(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	v := e.visitor(p)
	e.eventually("the state", v.has("demo"))
	asked := 0
	e.gate.do(func() { e.gate.epoch++; e.gate.holder = "another:1"; asked = e.gate.calls })
	v.closes("the visitor", websocket.StatusServiceRestart)
	e.gate.do(func() { asked = e.gate.calls - asked })
	if asked != 1 { // it does not wait for the end of a lease that another pod has
		t.Errorf("it learned that the demo is another pod's after %d questions", asked)
	}

	// The other pod says it, and build-gateway does not answer here.
	e = newEnv(t)
	b := e.pod()
	v, d := e.running(b, b)
	e.gate.do(func() { e.gate.away = true })
	begin := time.Now()
	for _, c := range []struct {
		token, epoch string
		want         int
	}{{"", "9", 401}, {"token-of-the-pods", "nine", 400}, {"token-of-the-pods", "1", 204}} {
		r, _ := http.NewRequest("POST", "http://"+b.Self+"/internal/v1/demos/"+demoID+"/moved?epoch="+c.epoch, nil)
		r.Header.Set("Authorization", "Bearer "+c.token)
		if res, err := http.DefaultClient.Do(r); err != nil || res.StatusCode != c.want {
			t.Errorf("%+v: %v, %v", c, res, err)
		}
	}
	time.Sleep(20*second - time.Since(begin)) // the lease is 15
	if err := d.show(2, false, 10); err != nil {
		t.Fatal(err)
	}
	e.eventually("a call that is not for this session ends nothing, and no answer neither", v.saw(2))
	e.pod().tellMoved(b.Self, demoID, 2)
	v.closes("the visitor", websocket.StatusServiceRestart)
	d.closes("the device", websocket.StatusServiceRestart)
}

// silentGate is build-gateway behind a line that takes a question and never answers.
type silentGate struct {
	*gateway
	mu     sync.Mutex
	silent bool
	long   time.Duration // the longest time that it had for an answer
}

func (g *silentGate) Hold(ctx context.Context, id string, r control.Request) (*control.Answer, error) {
	g.mu.Lock()
	silent := g.silent
	if till, ok := ctx.Deadline(); silent && ok {
		g.long = max(g.long, time.Until(till))
	}
	g.mu.Unlock()
	if silent {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return g.gateway.Hold(ctx, id, r)
}

// A question that hangs has its end, also long after the lease: else nobody would hear that
// build-gateway is there again. And who ends his demo meanwhile hears that it is over when it is.
func TestLease_QuestionsThatHang(t *testing.T) {
	e := newEnv(t)
	g := &silentGate{gateway: e.gate}
	v := e.visitor(e.pod(func(o *Options) { o.Control = g }))
	e.eventually("the state", v.has("demo"))
	hangs := func(yes bool) { g.mu.Lock(); defer g.mu.Unlock(); g.silent = yes }
	hangs(true)
	time.Sleep(25 * second)
	hangs(false)
	asked := 0
	e.gate.do(func() { asked = e.gate.calls })
	e.eventually("it asks again", func() (yes bool) { e.gate.do(func() { yes = e.gate.calls > asked }); return })
	hangs(true)
	v.send(`{"t":"end"}`)
	time.Sleep(25 * second)
	if v.has("ended")() {
		t.Error("nobody knows that he has ended it")
	}
	hangs(false)
	v.closes("he ends it", websocket.StatusNormalClosure)
	if !v.has(`"reason":"ended_by_visitor"`)() {
		t.Error(v.all())
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.long == 0 || g.long > renewEvery*second {
		t.Errorf("it waits up to %.1f s for an answer", float64(g.long)/float64(second))
	}
}

func TestStop(t *testing.T) {
	e := newEnv(t)
	a, b := e.pod(), e.pod()
	v := e.visitor(a)
	e.eventually("the state", v.has("demo"))
	a.Stop(bg)
	v.closes("nothing was running", websocket.StatusServiceRestart)
	if !e.gate.released() {
		t.Error("the lease was not given back")
	}
	late := e.visitor(a)
	late.closes("a pod that stops takes no demo", websocket.StatusServiceRestart)
	v = e.visitor(b)
	e.eventually("in the other pod at once", v.has("demo"))

	// A demo that runs goes on in the pod that stops, also for a visitor who comes again.
	d := e.device(b)
	d.send(hello)
	e.eventually("keyframe", d.has("keyframe"))
	stopped := make(chan struct{})
	go func() { b.Stop(bg); close(stopped) }()
	time.Sleep(3 * second)
	_ = v.conn.CloseNow()
	c := e.pod()
	v = e.visitor(c)
	e.eventually("he is there again", v.has("hello"))
	_ = d.show(1, true, 10)
	e.eventually("a picture through the new pod", v.saw(1))
	select {
	case <-stopped:
		t.Fatal("the pod stopped in the middle of a demo")
	default:
	}
	v.send(`{"t":"end"}`)
	v.closes("the end", websocket.StatusNormalClosure)
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the pod does not stop")
	}
	e.endsWith(control.EndedByVisitor)
}

// Many demos, visitors who come and go, everything at once: for the race detector.
func TestManyAtOnce(t *testing.T) {
	e := newEnv(t)
	a, b := e.pod(), e.pod()
	_, d := e.running(a, b)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for n := uint32(2); ; n++ {
			select {
			case <-stop:
				return
			default:
			}
			if n%50 == 0 {
				_ = d.conn.Write(bg, websocket.MessageText, []byte(hello))
			}
			if d.show(n, n%50 < 2, 2000) != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	for i := range 4 {
		wg.Go(func() {
			for range 15 {
				p := []*pod{a, b}[i%2]
				conn, _, err := dial(p, "view", nil)
				if err != nil {
					t.Error(err)
					return
				}
				v := &end{t: t, conn: conn, closed: make(chan struct{})}
				_ = conn.Write(bg, websocket.MessageText, []byte(`{"t":"view","key":"`+viewerKey+`"}`))
				go v.read()
				for range 10 {
					_ = conn.Write(bg, websocket.MessageText, []byte(`{"t":"touch","phase":"down","x":0,"y":0,"id":0}`))
					time.Sleep(time.Millisecond)
				}
				_ = conn.CloseNow()
				<-v.closed
				if v.wrong != "" {
					t.Error(v.wrong)
				}
			}
		})
	}
	time.Sleep(10 * second)
	close(stop)
	wg.Wait()
	v := e.visitor(a)
	e.eventually("it still runs", v.has(`"state":"running"`))
}

func TestPaced(t *testing.T) {
	const second = 20 * time.Millisecond
	p := newPaced(nil, second, nil)
	waits := func(what string, want bool) {
		t.Helper()
		if wait, _ := p.full(time.Now()); wait != want {
			t.Errorf("%s: %t", what, wait)
		}
	}
	waits("nothing is on the way", false)
	// He answered long ago, and since then nothing moved. That is no visitor who takes nothing.
	old := mark{time.Now().Add(-time.Hour), 100}
	p.marks, p.sent = []mark{old}, 100
	p.answered(old, old.at.Add(time.Millisecond))
	waits("an answer of an hour ago", false)
	p.marks, p.sent = []mark{{time.Now().Add(-5 * time.Millisecond), 200}}, 200
	waits("one picture is on the way, and may be large", false)
	// The line explains a millisecond. What waits for longer than that and a little more stands in a queue.
	p.marks, p.sent = append(p.marks, mark{time.Now().Add(-4 * time.Millisecond), 300}), 300
	waits("the second one waits for the first", true)
	p.marks[1].at = time.Now().Add(time.Millisecond)
	waits("and not yet for long", false)
	p.sent = p.taken + onTheWay
	waits("much is on the way", true)
	begin := time.Now()
	if err := p.ready(bg); err == nil || time.Since(begin) < (viewerTakes-5)*second {
		t.Errorf("no answer comes: %v after %v", err, time.Since(begin))
	}
	p.marks[0].at, p.sent = time.Now(), 300
	go p.answered(p.marks[1], time.Now())
	if err := p.ready(bg); err != nil {
		t.Errorf("he has answered: %v", err)
	}
}

// line is what a visitor's line does with pictures, and what the relay learns from it: carries is kbit/s. It returns the rate, and how long
// a picture has waited at the most.
func (f *flow) line(p *paced, from time.Time, long time.Duration, carries float64) (kbps int, queue time.Duration) {
	const way = 20 * time.Millisecond
	type due struct {
		m  mark
		at time.Time
	}
	var on []due
	free := from
	for now := from; now.Before(from.Add(long)); now = now.Add(time.Second / 30) {
		for len(on) > 0 && !on[0].at.After(now) {
			p.answered(on[0].m, on[0].at)
			on = on[1:]
		}
		if wait, _ := p.full(now); wait {
			p.late(now)
			continue
		}
		size := f.kbps * 1000 / 8 / 30
		start := now
		if free.After(now) {
			start = free
		}
		queue = max(queue, start.Sub(now))
		free = start.Add(time.Duration(float64(size) * 8 / carries * float64(time.Millisecond)))
		p.sent += int64(size)
		m := mark{now, p.sent}
		p.marks = append(p.marks, m)
		on = append(on, due{m, free.Add(2 * way)})
	}
	for _, d := range on {
		p.answered(d.m, d.at)
	}
	return f.kbps, queue
}

func TestFlow(t *testing.T) {
	var told []int
	f := newFlow(0, func(kbps int) { told = append(told, kbps) })
	p := newPaced(nil, time.Second, f.heard)
	at := time.Now()
	goes := func(long time.Duration, carries float64) (int, time.Duration) {
		at = at.Add(long)
		return f.line(p, at.Add(-long), long, carries)
	}
	if kbps, _ := goes(5*time.Second, 20_000); kbps != usualKbps || len(told) > 0 {
		t.Errorf("%d kbit/s on a wide line, and the device hears %v", kbps, told)
	}
	if kbps, _ := goes(time.Second, 700); kbps > 700 {
		t.Errorf("%d kbit/s, a second after the line has become one of 700", kbps)
	}
	goes(time.Second, 700)
	for range 10 {
		if kbps, queue := goes(time.Second, 700); kbps < 350 || queue > 200*time.Millisecond {
			t.Errorf("then %d kbit/s, and a picture waits for %v", kbps, queue)
		}
	}
	if kbps, _ := goes(4*time.Second, 20_000); kbps != usualKbps || told[len(told)-1] != usualKbps {
		t.Errorf("%d kbit/s, 4 s after the line is wide again; the device hears %v", kbps, told)
	}
	// The page has a slow browser. Then the line is good for less than that, and wide again.
	if got := f.asks(1500); got != 1500 || f.now() != 0 {
		t.Errorf("%d for the device, and %d against the line", got, f.now())
	}
	goes(2*time.Second, 700)
	if f.now() == 0 || f.now() > 800 {
		t.Errorf("%d kbit/s", f.now())
	}
	if goes(5*time.Second, 20_000); f.now() != 0 || told[len(told)-1] != 1500 {
		t.Errorf("%d kbit/s, the device hears %v", f.now(), told)
	}
	// The next visitor of the same phone begins with what the device was told.
	if f = newFlow(500, nil); f.now() != 500 || f.asked() != usualKbps {
		t.Errorf("%d of %d", f.now(), f.asked())
	}
}
