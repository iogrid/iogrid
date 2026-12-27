package direct_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/direct"
	"github.com/iogrid/iogrid/coordinator/direct/meet"
	nearby "github.com/iogrid/iogrid/coordinator/direct/near"
)

// near is a customer and a home in one country, with our service in another one.
func near(tool, home router) setting {
	return setting{tool: tool, home: home, toUs: 15 * time.Millisecond, between: 10 * time.Millisecond}
}

// local is the address on the customer's computer.
func (w *world) local(end *direct.End) *httptest.Server {
	s := httptest.NewServer(&direct.Local{End: end, Door: w.door(), Key: "key", HTTP: w.client().Transport})
	w.t.Cleanup(s.Close)
	return s
}

// numbered checks that each byte came once and in its place. It says how many came.
type numbered struct {
	n    uint64
	part []byte
}

func (c *numbered) Write(b []byte) (int, error) {
	c.part = append(c.part, b...)
	for len(c.part) >= 8 {
		if got := binary.BigEndian.Uint64(c.part); got != c.n {
			return 0, fmt.Errorf("block %d has the number %d", c.n, got)
		}
		c.n++
		c.part = c.part[8:]
	}
	return len(b), nil
}

// Every pair of routers of our time: which of them find a direct way, and that all the others are served.
func TestEveryPairOfRouters(t *testing.T) {
	kinds := []router{open, fullCone, address, port, symmetric, noUDP}
	// Only here nothing direct is possible: no end has a port that the other one could know.
	never := func(tool, home router) bool {
		strict := func(r router) bool { return r == symmetric || r == port }
		return tool == noUDP || home == noUDP || tool == symmetric && strict(home) || home == symmetric && strict(tool)
	}
	for _, tool := range kinds {
		for _, home := range append(kinds, symmetricP) {
			t.Run(fmt.Sprintf("tool %s, home %s", tool, home), func(t *testing.T) {
				t.Parallel()
				w := newWorld(t, near(tool, home))
				end := w.connect(nil)
				impossible := never(tool, home) || home == symmetricP && tool == noUDP
				within := 5 * time.Second
				if impossible {
					within = 3 * time.Second
				}
				took, now := w.waitFor(end, direct.ByDirect, within)
				if (now == nil) != impossible {
					t.Fatalf("direct: %v, and expected the other", now != nil)
				}
				if now != nil {
					t.Logf("PAIR|%s|%s|direct (%s)|%d ms", tool, home, now.Type, took.Milliseconds())
				} else {
					t.Logf("PAIR|%s|%s|over our service|", tool, home)
				}
				w.get(w.local(end).URL+"/a?b=c", "GET /a?b=c host=localhost\n")
			})
		}
	}
}

func (w *world) get(url, want string) {
	w.t.Helper()
	answer := must[*http.Response](w.t)(http.Get(url)) //nolint:gosec,noctx // our own address
	defer func() { _ = answer.Body.Close() }()
	if got := string(must[[]byte](w.t)(io.ReadAll(answer.Body))); answer.StatusCode != 200 || got != want {
		w.t.Fatalf("%s: %d %q", url, answer.StatusCode, got)
	}
}

// Two computers in one home find each other inside it. Its router would not let them meet outside.
func TestInTheSameHome(t *testing.T) {
	t.Parallel()
	s := near(port, port)
	s.together = true
	w := newWorld(t, s)
	end := w.connect(nil)
	took, now := w.waitFor(end, direct.ByDirect, 5*time.Second)
	if now == nil || now.Type != "host" {
		t.Fatalf("%+v after %s", now, took)
	}
	url := w.local(end).URL
	for range 20 {
		w.get(url+"/x", "GET /x host=localhost\n")
	}
	if now = end.Nearest()[0].Now(); now.Time > 2*s.between {
		t.Errorf("there and back in one home: %s", now.Time)
	}
	t.Logf("PAIR|the same home|the same home|direct (%s)|%d ms", now.Type, took.Milliseconds())
}

// Nobody waits for a direct way: the first request goes at once, and the way changes under one that runs.
func TestTheDirectWayTakesOverUnderARequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(port, port))
	w.broken.Store(true) // no direct way yet
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByRelay, 5*time.Second); now == nil {
		t.Fatal("no connection over our service")
	}
	body := w.download(w.local(end).URL, 64<<20)
	time.Sleep(300 * time.Millisecond)
	w.broken.Store(false)
	if _, now := w.waitFor(end, direct.ByDirect, 20*time.Second); now == nil {
		t.Fatal("it did not find the direct way")
	}
	if err := <-body; err != nil {
		t.Fatal(err)
	}
}

// download checks every byte.
func (w *world) download(url string, size uint64) <-chan error {
	done := make(chan error, 1)
	go func() {
		answer, err := http.Get(fmt.Sprintf("%s/bytes/%d", url, size)) //nolint:gosec,noctx // our own address
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = answer.Body.Close() }()
		check := &numbered{}
		_, err = io.Copy(check, answer.Body)
		if err == nil && check.n != size/8 {
			err = fmt.Errorf("%d blocks of %d", check.n, size/8)
		}
		done <- err
	}()
	return done
}

// A direct way that dies under a request falls back, and no byte is lost or doubled.
func TestTheDirectWayDiesUnderARequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(port, address))
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	url := w.local(end).URL
	ticks, gap := w.ticks(url)
	body := w.download(url, 64<<20)
	time.Sleep(300 * time.Millisecond)
	w.broken.Store(true)
	took, now := w.waitFor(end, direct.ByRelay, 5*time.Second)
	if now == nil {
		t.Fatal("it did not fall back")
	}
	if err := <-body; err != nil {
		t.Fatal(err)
	}
	w.broken.Store(false)
	back, now := w.waitFor(end, direct.ByDirect, 40*time.Second)
	if now == nil {
		t.Fatal("it did not come back")
	}
	if err := ticks(); err != nil {
		t.Fatal(err)
	}
	t.Logf("BREAK|the direct way dies|noticed after %d ms|longest silence in a stream %d ms|direct again %d ms after it could", took.Milliseconds(), gap().Milliseconds(), back.Milliseconds())
}

// ticks reads a stream that says a number every 100 ms. The first function ends it and says whether each came
// once; the second is the longest time without one.
func (w *world) ticks(url string) (func() error, func() time.Duration) {
	ctx, stop := context.WithCancel(context.Background())
	w.t.Cleanup(stop) // else a test that fails waits for ever
	r := must[*http.Request](w.t)(http.NewRequestWithContext(ctx, http.MethodGet, url+"/ticks", nil))
	answer := must[*http.Response](w.t)(http.DefaultClient.Do(r))
	var longest time.Duration
	var last time.Time
	done := make(chan error, 1)
	go func() {
		defer func() { _ = answer.Body.Close() }()
		last = time.Now()
		for n := 0; ; n++ {
			var got int
			if _, err := fmt.Fscanln(answer.Body, &got); err != nil {
				if ctx.Err() != nil {
					err = nil
				}
				longest = max(longest, time.Since(last))
				done <- err
				return
			}
			if got != n {
				done <- fmt.Errorf("%d instead of %d", got, n)
				return
			}
			longest = max(longest, time.Since(last))
			last = time.Now()
		}
	}()
	return func() error { stop(); return <-done }, func() time.Duration { return longest }
}

// The customer's computer leaves the Wi-Fi: it has another address, another router, and the connections of
// before are silent. What runs goes on.
func TestFromWiFiToMobile(t *testing.T) {
	t.Parallel()
	s := near(port, address)
	s.mobile = symmetric
	w := newWorld(t, s)
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	url := w.local(end).URL
	ticks, gap := w.ticks(url)
	time.Sleep(500 * time.Millisecond)
	moved := time.Now()
	if err := w.net.move(w.mobile); err != nil {
		t.Fatal(err)
	}
	w.conns.each(func(s *slowConn) { s.silent.Store(true) })
	body := w.download(url, 16<<20)
	if _, now := w.waitFor(end, direct.ByRelay, 5*time.Second); now == nil {
		t.Fatal("it holds on to a way that is gone")
	}
	_, now := w.waitFor(end, direct.ByDirect, 20*time.Second)
	if now == nil {
		t.Fatal("no direct way in the new network")
	}
	back := time.Since(moved)
	if err := errors.Join(<-body, ticks()); err != nil {
		t.Fatal(err)
	}
	t.Logf("BREAK|from Wi-Fi to mobile|direct again after %d ms|longest silence in a stream %d ms|", back.Milliseconds(), gap().Milliseconds())
}

// Our service goes away for some seconds, as at each of its new versions. A direct connection feels nothing,
// and one over our service goes on when it is back.
func TestOurServiceGoesAway(t *testing.T) {
	t.Parallel()
	for _, home := range []router{open, noUDP} {
		w := newWorld(t, near(port, home))
		end := w.connect(nil)
		way := direct.ByDirect
		if home == noUDP {
			way = direct.ByRelay
		}
		if _, now := w.waitFor(end, way, 5*time.Second); now == nil {
			t.Fatal("no connection")
		}
		ticks, gap := w.ticks(w.local(end).URL)
		time.Sleep(300 * time.Millisecond)
		w.gone.Store(true)
		w.conns.each(func(s *slowConn) { _ = s.Close() })
		w.homeConns.each(func(s *slowConn) { _ = s.Close() })
		w.newLines()
		time.Sleep(3 * time.Second)
		w.gone.Store(false)
		time.Sleep(4 * time.Second)
		if err := ticks(); err != nil {
			t.Fatal(err)
		}
		if home == open && gap() > 500*time.Millisecond {
			t.Fatalf("a direct connection was silent for %s", gap())
		}
		t.Logf("BREAK|our service away for 3 s, way: %s||longest silence in a stream %d ms|", way, gap().Milliseconds())
	}
}

// Of several copies the nearest is asked, another one when that is gone, and each when there is much to do.
func TestSeveralCopies(t *testing.T) {
	t.Parallel()
	s := near(open, open)
	s.homes = 3
	w := newWorld(t, s)
	end := w.connect(nil)
	for began := time.Now(); len(end.Nearest()) < 3; time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > 5*time.Second {
			t.Fatalf("%d of 3 copies", len(end.Nearest()))
		}
	}
	url := w.local(end).URL
	first := end.Nearest()[0]
	conns := make([]net.Conn, 0, 20)
	for range 20 {
		conns = append(conns, must[net.Conn](t)(end.Dial()))
	}
	if now := first.Now(); now.Open < 16 || now.Open == 20 {
		t.Errorf("the nearest has %d of 20", now.Open)
	}
	for _, c := range conns {
		_ = c.Close()
	}
	// One computer after the other is switched off.
	for left := 3; left > 1; left-- {
		_ = w.homes[left-1].Process.Kill()
		w.off.Store(w.runs[left-1].ID, true)
		for began := time.Now(); ; {
			client := http.Client{Timeout: 2 * time.Second}
			answer, err := client.Get(url + "/x")
			if err == nil {
				_ = answer.Body.Close()
				if answer.StatusCode == http.StatusOK {
					break
				}
			}
			if time.Since(began) > 10*time.Second {
				t.Fatal("no other copy takes over")
			}
		}
	}
}

// A run that is not there any more is said so, and the request goes on to where the program is.
func TestARunThatHasGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(open, open))
	w.runs[0].ID = "dead" + strings.Repeat("0", 28)
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no connection")
	}
	conn := must[net.Conn](t)(end.Dial())
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, direct.ErrNoRun) {
		t.Fatalf("%v", err)
	}
	before := w.doors.Load()
	answer := must[*http.Response](t)(http.Post(w.local(end).URL+"/x", "text/plain", strings.NewReader("small"))) //nolint:gosec,noctx // ours
	_ = answer.Body.Close()
	if w.doors.Load() != before+1 {
		t.Fatal("the request did not go to the door")
	}
}

// WebSockets, long streams that the customer gives up, large bodies in both directions, many at once.
func TestWhatAProgramCanDo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(port, port))
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	url := w.local(end).URL
	w.get(url+"/x%2Fy//z?q=1&q=2", "GET /x%2Fy//z?q=1&q=2 host=localhost\n")

	large := bytes.Repeat([]byte("0123456789abcdef"), 1<<18)                                         // 4 MB
	answer := must[*http.Response](t)(http.Post(url+"/large", "text/plain", bytes.NewReader(large))) //nolint:gosec,noctx // ours
	got := must[[]byte](t)(io.ReadAll(answer.Body))
	if _, body, _ := bytes.Cut(got, []byte("\n")); !bytes.Equal(body, large) {
		t.Fatalf("a large body came back with %d bytes", len(body))
	}

	// Headers are kept whole in memory, here and at our service: as many as over the door.
	for size, want := range map[int]int{60_000: http.StatusOK, 70_000: http.StatusBadGateway} {
		answer := must[*http.Response](t)(http.Get(fmt.Sprintf("%s/header/%d", url, size))) //nolint:gosec,noctx // ours
		if _ = answer.Body.Close(); answer.StatusCode != want {
			t.Errorf("a header of %d bytes: %s", size, answer.Status)
		}
	}

	conn := must[net.Conn](t)(net.Dial("tcp", strings.TrimPrefix(url, "http://"))) //nolint:noctx // ours
	defer func() { _ = conn.Close() }()
	_, _ = fmt.Fprintf(conn, "GET /upgrade HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n", strings.TrimPrefix(url, "http://"))
	head := make([]byte, 12)
	if _, err := io.ReadFull(conn, head); err != nil || string(head) != "HTTP/1.1 101" {
		t.Fatalf("no upgrade: %q %v", head, err)
	}
	_, _ = conn.Write([]byte("hello through an upgrade"))
	for seen := ""; !strings.HasSuffix(seen, "hello through an upgrade"); {
		b := make([]byte, 256)
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, err := conn.Read(b)
		if seen += string(b[:n]); err != nil {
			t.Fatalf("%q %v", seen, err)
		}
	}

	stops := make([]func() error, 0, 30)
	for range 30 {
		stop, _ := w.ticks(url)
		stops = append(stops, stop)
	}
	if now := end.Nearest()[0].Now(); now.Open < 30 {
		t.Errorf("%d connections are open", now.Open)
	}
	if err := <-w.download(url, 8<<20); err != nil {
		t.Error(err)
	}
	for _, stop := range stops {
		if err := stop(); err != nil {
			t.Error(err)
		}
	}
	for began := time.Now(); end.Nearest()[0].Now().Open > 1; time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > 3*time.Second {
			t.Fatalf("%d connections stay open", end.Nearest()[0].Now().Open)
		}
	}
}

// ledger is what is charged.
type ledger struct {
	budget  uint64
	mu      sync.Mutex
	charged []uint64
}

func (l *ledger) Budget(context.Context, meet.Run) (uint64, error) { return l.budget, nil }
func (l *ledger) Charge(_ context.Context, _ meet.Run, _ string, units uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.charged = append(l.charged, units)
	return nil
}

func (l *ledger) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return fmt.Sprint(l.charged)
}

// Questions to a model go directly, both ends count the same, and beyond the budget the door is asked.
func TestQuestionsToAModel(t *testing.T) {
	t.Parallel()
	s, book := near(port, port), &ledger{budget: 20}
	s.counted = book
	w := newWorld(t, s)
	var end *direct.End
	ai := httptest.NewServer(&direct.LocalAI{Door: w.door(), Key: "key", HTTP: w.client().Transport, Connect: func(model string) (*direct.End, error) {
		end = w.connect(func(c *direct.Config) { c.Model = model })
		return end, nil
	}})
	defer ai.Close()
	ask := func(path, question string) string {
		answer := must[*http.Response](t)(http.Post(ai.URL+path, "application/json", strings.NewReader(question))) //nolint:gosec,noctx // ours
		defer func() { _ = answer.Body.Close() }()
		return string(must[[]byte](t)(io.ReadAll(answer.Body)))
	}
	const chat = `{"model":"small","messages":[{"role":"user","content":"hello"}]}`
	ask("/v1/chat/completions", chat) // begins to connect, and is answered through the door
	if w.doors.Load() != 1 || end == nil {
		t.Fatal("the first question waits")
	}
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	if got := ask("/v1/chat/completions", chat); !strings.Contains(got, `"hello"`) {
		t.Errorf("%q", got)
	}
	stream := ask("/v1/chat/completions", `{"model":"small","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	if !strings.HasPrefix(stream, "data: ") || !strings.HasSuffix(stream, "data: [DONE]\n\n") || strings.Contains(stream, "usage") {
		t.Errorf("%q", stream)
	}
	if got := ask("/v1/chat/completions", `{"model":"small","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hello"}]}`); !strings.Contains(got, "usage") {
		t.Errorf("%q", got)
	}
	ask("/v1/audio/speech", `{"model":"small","input":"hello"}`)
	if w.doors.Load() != 1 {
		t.Errorf("%d questions went to the door", w.doors.Load())
	}
	// A question of 60 letters has at most 560 tokens, whatever the model says, so it is one unit and not two.
	const charged = "[7 7 7 10]"
	for began := time.Now(); book.all() != charged; time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > 3*time.Second {
			t.Fatalf("charged: %s", book.all())
		}
	}
	// What the home does not know goes to the door, which says what is wrong with it, and so does what may cost more
	// than the home may have open.
	ask("/v1/chat/completions", `{"model":"small","n_predict":99,"messages":[{"role":"user","content":"hello"}]}`)
	ask("/v1/audio/speech", `{"model":"small","input":"`+strings.Repeat("a", 2001)+`"}`)
	if got := book.all(); w.doors.Load() != 3 || got != charged {
		t.Errorf("%d at the door, charged %s", w.doors.Load(), got)
	}
}

// Who hangs up in the middle of an answer has not seen its count. Both ends count what came until then.
func TestWhoHangsUpPaysForWhatCame(t *testing.T) {
	t.Parallel()
	s, book := near(port, port), &ledger{budget: 1000}
	s.counted = book
	w := newWorld(t, s)
	end := w.connect(func(c *direct.Config) { c.Model = "small" })
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	ai := httptest.NewServer(&direct.LocalAI{Door: w.door(), Key: "key", HTTP: w.client().Transport, Connect: func(string) (*direct.End, error) { return end, nil }})
	defer ai.Close()
	question := `{"model":"small","stream":true,"messages":[{"role":"user","content":"without end"}]}`
	answer := must[*http.Response](t)(http.Post(ai.URL+"/v1/chat/completions", "application/json", strings.NewReader(question))) //nolint:gosec,noctx // ours
	first := make([]byte, 40)
	if _, err := io.ReadFull(answer.Body, first); err != nil || !strings.HasPrefix(string(first), "data: ") {
		t.Fatalf("%q %v", first, err)
	}
	_ = answer.Body.Close()
	for began := time.Now(); book.all() != "[3]"; time.Sleep(10 * time.Millisecond) { // 1 for the question, 2 for the answer
		if time.Since(began) > 3*time.Second {
			t.Fatalf("charged: %s, %d at the door", book.all(), w.doors.Load())
		}
	}
}

// Who has no credit is told so before the home takes a question of several MB, however many there are.
func TestWithoutCreditNothingIsRead(t *testing.T) {
	t.Parallel()
	s := near(port, port)
	s.counted = &ledger{budget: 0}
	w := newWorld(t, s)
	end := w.connect(func(c *direct.Config) { c.Model = "small" })
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	for n := range 100 { // as many as there may be at once
		conn := must[net.Conn](t)(end.Dial())
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprintf(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: home\r\nIogrid-Call: %d\r\nContent-Type: application/json\r\nContent-Length: 8000000\r\n\r\n", n+1)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		answer, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("question %d waits for its body: %v", n, err)
		}
		if answer.Header.Get("Iogrid-Direct") == "" || answer.StatusCode == http.StatusOK {
			t.Fatalf("question %d: %d %v", n, answer.StatusCode, answer.Header)
		}
	}
}

// Who may not come here any more loses the direct connection as well, with what runs on it.
func TestADirectWayIsTakenBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(port, port))
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	conn := must[net.Conn](t)(end.Dial())
	_, _ = conn.Write([]byte("GET /ticks HTTP/1.1\r\nHost: x\r\n\r\n"))
	w.refused.Store(true)
	select {
	case err := <-w.ended:
		if !errors.Is(err, direct.ErrRefused) {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it goes on")
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.Copy(io.Discard, conn); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("what runs goes on: %v", err)
	}
}

// The ordinary way, from our service to the home, is a direct one as well as soon as it can be.
func TestOurServiceIsNearAsWell(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(open, port))
	service := nearby.New(w.meet, func(c *direct.Config) {
		c.Net, c.Listen = w.net, func() (net.PacketConn, error) { return w.net.listen() }
	})
	defer service.Close()
	ask := func(run meet.Run) (*http.Response, error) {
		r := must[*http.Request](t)(http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost/x", nil))
		return service.Do(run, r)
	}
	if _, err := ask(w.runs[0]); !errors.Is(err, direct.ErrNotNow) {
		t.Fatalf("the first request waits: %v", err)
	}
	for began := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		answer, err := ask(w.runs[0])
		if err == nil {
			body := must[[]byte](t)(io.ReadAll(answer.Body))
			if _ = answer.Body.Close(); string(body) != "GET /x host=localhost\n" {
				t.Fatalf("%q", body)
			}
			break
		}
		if !errors.Is(err, direct.ErrNotNow) || time.Since(began) > 5*time.Second {
			t.Fatal(err)
		}
	}
}

// A web page of somebody else cannot use the address on this computer.
func TestPagesOfOthersStayOut(t *testing.T) {
	t.Parallel()
	local := &direct.Local{}
	for name, change := range map[string]func(*http.Request){
		"a name that leads here": func(r *http.Request) { r.Host = "evil.example" },
		"another site":           func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"another site, by a form": func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			r.Header.Set("Sec-Fetch-Mode", "navigate")
			r.Method = "POST"
		},
		"an older browser":         func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"another port as the page": func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:1") },
	} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4000/", nil)
		change(r)
		w := httptest.NewRecorder()
		if local.ServeHTTP(w, r); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

// Whoever finds the port of a home gets no answer, and whoever our service has not named no connection.
func TestStrangersHearNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(open, open))
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByDirect, 5*time.Second); now == nil {
		t.Fatal("no direct way")
	}
	stranger := w.behind(open, "", 77)
	conn := must[net.PacketConn](t)(stranger.ListenPacket("udp4", "198.51.100.77:7000"))
	home := &net.UDPAddr{IP: net.IPv4(198, 51, 100, 100), Port: 5000}
	first := make([]byte, 1200) // a first packet of QUIC, of a version that nobody has: a server would say so
	copy(first, []byte{0xc0, 0x1a, 0x2a, 0x3a, 0x4a, 8, 1, 2, 3, 4, 5, 6, 7, 8, 8, 1, 2, 3, 4, 5, 6, 7, 8})
	question := append([]byte{0, 1, 0, 0, 0x21, 0x12, 0xa4, 0x42}, make([]byte, 12)...)
	for _, b := range [][]byte{first, question, []byte("hello")} {
		_, _ = conn.WriteTo(b, home)
	}
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if n, from, err := conn.ReadFrom(make([]byte, 1500)); err == nil {
		t.Fatalf("%d bytes from %s", n, from)
	}
}

// What our service does with words that are not in the contract, and with one who wants what there is not.
func TestOurServiceRefuses(t *testing.T) {
	t.Parallel()
	service := &meet.Service{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		service.Serve(w, r, func(_ context.Context, model string) (meet.To, error) {
			if model == "none" {
				return meet.To{}, meet.ErrRefused
			}
			return meet.To{}, errors.New("the database is away")
		})
	}))
	defer server.Close()
	answer := must[*http.Response](t)(http.Get(server.URL)) //nolint:noctx // ours
	if _ = answer.Body.Close(); answer.StatusCode != http.StatusBadRequest {
		t.Errorf("without the protocol: %d", answer.StatusCode)
	}
	key := must[*direct.Key](t)(direct.NewKey())
	hello := direct.Message{Kind: direct.Hello, Version: "1", Cert: key.Cert()}
	other := hello
	other.Model = "none"
	for text, why := range map[string]string{
		"nonsense":                       "words",
		`{"t":"way","way":"relay"}`:      "words",
		string(hello.Write()):            "later",
		string(other.Write()):            "refused",
		strings.Repeat(" ", 9<<10) + "{": "words",
	} {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		ws, _, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{Subprotocols: []string{direct.Protocol}})
		if err != nil {
			t.Fatal(err)
		}
		_ = ws.Write(ctx, websocket.MessageText, []byte(text))
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if m, err := direct.Read(raw); err != nil || m.Kind != direct.Bye || m.Why != why {
			t.Errorf("%.30q: %s", text, raw)
		}
		_ = ws.CloseNow()
		stop()
	}
}
