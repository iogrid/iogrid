package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/line"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// The key is for one address. Whoever answers there cannot send the device, and the key, elsewhere.
func TestNoRedirect(t *testing.T) {
	asked := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case asked <- r.Header.Get("Authorization"):
		default:
		}
	}))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	d := newDemo(settings{url: "ws" + strings.TrimPrefix(first.URL, "http"), key: key})
	if _, err := d.connect(context.Background()); err == nil {
		t.Error("a connection by a detour")
	}
	select {
	case got := <-asked:
		t.Errorf("the other address was asked, with %q", got)
	default:
	}
}

// A relay that says no is not asked again.
func TestNoIsNo(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusConflict, http.StatusNotFound} {
		asked := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked++; w.WriteHeader(status) }))
		d := newDemo(settings{url: "ws" + strings.TrimPrefix(server.URL, "http"), key: key, first: 1500 * time.Millisecond})
		if _, err := d.connect(t.Context()); err == nil || asked != 1 {
			t.Errorf("%d: asked %d times: %v", status, asked, err)
		}
		server.Close()
	}
}

// A program of Apple's that hangs is stopped when its time is over.
func TestStepHasALimit(t *testing.T) {
	from := time.Now()
	_, err := run(context.Background(), 50*time.Millisecond, "", "sleep", "20")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(from) > 4*time.Second {
		t.Errorf("after %s: %v", time.Since(from), err)
	}
}

// The screen program names the length of each picture. A wrong one must not take all the memory.
func TestScreenNamesALengthThatIsNone(t *testing.T) {
	for _, head := range [][]byte{{0xff, 0xff, 0xff, 0xff, 1, 1}, {0, 0, 0, 1, 1, 1}} {
		err := listen(bytes.NewReader(head), func(heard) {}, func(byte, bool, []byte) { t.Error("a picture") })
		if err == nil || !strings.Contains(err.Error(), "a picture of") {
			t.Errorf("%v: %v", head, err)
		}
	}
}

// A program of 1 GB and one byte is none that we read into our memory.
func TestProgramHasALimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Shop")
	must(t, errors.Join(os.WriteFile(path, nil, 0o600), os.Truncate(path, 1<<30+1)))
	if _, err := theProgram(path); !errors.Is(err, errBroken) {
		t.Errorf("%v", err)
	}
}

// A screen program that never gets ready is ended.
func TestScreenIsNeverReady(t *testing.T) {
	before := screenTime
	screenTime = 300 * time.Millisecond
	defer func() { screenTime = before }()
	t.Setenv("STAND_IN_SCREEN", "silent")
	self, err := os.Executable()
	program := filepath.Join(standInsFor(t), "screen")
	must(t, errors.Join(err, os.Symlink(self, program)))
	from := time.Now()
	_, _, err = startScreen(t.Context(), program, "SEVENTEEN", longestSide, 1000, func(heard) {}, func(byte, bool, []byte) {})
	if err == nil || !strings.Contains(err.Error(), "not ready") || time.Since(from) > 10*time.Second {
		t.Errorf("after %s: %v", time.Since(from), err)
	}
}

// deafRelay takes the connection of a device and reads nothing from it.
func deafRelay(t *testing.T) (*httptest.Server, <-chan *websocket.Conn) {
	conns := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}}); err == nil {
			conns <- c
			<-r.Context().Done()
		}
	}))
	t.Cleanup(server.CloseClientConnections)
	return server, conns
}

// What the relay sends is short. More than that is not read into our memory.
func TestMessageHasALimit(t *testing.T) {
	server, conns := deafRelay(t)
	conn, err := newDemo(settings{url: "ws" + strings.TrimPrefix(server.URL, "http"), key: key}).connect(t.Context())
	must(t, err)
	defer func() { _ = conn.CloseNow() }()
	relay := <-conns
	go func() {
		_ = relay.Write(t.Context(), websocket.MessageText, bytes.Repeat([]byte(" "), wire.MaxMessage+1))
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, raw, err := conn.Read(ctx); err == nil || ctx.Err() != nil {
		t.Errorf("a message of %d bytes: %v", len(raw), err)
	}
}

// A relay that takes nothing does not hold the program, and little of what waits lies in the memory of the system, where
// nobody can drop it any more.
func TestRelayTakesNothing(t *testing.T) {
	before := pictureTime
	pictureTime = 300 * time.Millisecond
	defer func() { pictureTime = before }()
	server, _ := deafRelay(t)
	var size int
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		raw, err := info.Conn.(*net.TCPConn).SyscallConn()
		if err == nil {
			err = raw.Control(func(fd uintptr) { size, err = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF) })
		}
		if err != nil {
			t.Error(err)
		}
	}})
	d := newDemo(settings{url: "ws" + strings.TrimPrefix(server.URL, "http"), key: key})
	conn, err := d.connect(ctx)
	must(t, err)
	defer func() { _ = conn.CloseNow() }()
	if size == 0 || size > 2*128<<10 { // Linux says twice what it was asked for
		t.Errorf("%d bytes can wait in the system", size)
	}
	from := time.Now()
	if err := d.send(t.Context(), conn, websocket.MessageBinary, make([]byte, 16<<20)); err == nil || time.Since(from) > 5*time.Second {
		t.Errorf("after %s: %v", time.Since(from), err)
	}
}

// slowLine carries only so many bytes a second to the relay, as a bad line of a home does.
type slowLine struct{ net.Listener }

type slowConn struct {
	net.Conn
	from time.Time
	came int
}

func (l slowLine) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &slowConn{Conn: c, from: time.Now()}, c.(*net.TCPConn).SetReadBuffer(16 << 10)
}

func (c *slowConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b[:min(len(b), 1<<10)])
	c.came += n
	time.Sleep(time.Until(c.from.Add(time.Duration(c.came) * time.Second / (16 << 10))))
	return n, err
}

// pinged connects a device to a relay that pings it, and says when the device gives up.
func pinged(t *testing.T, line func(net.Listener) net.Listener) (d *demo, conn, relay *websocket.Conn, ended <-chan error) {
	conns, end := make(chan *websocket.Conn, 1), make(chan error, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}}); err == nil {
			c.SetReadLimit(wire.MaxPicture)
			conns <- c
			<-r.Context().Done()
		}
	}))
	server.Listener = line(server.Listener)
	server.Start()
	t.Cleanup(server.CloseClientConnections)
	d = newDemo(settings{url: "ws" + strings.TrimPrefix(server.URL, "http"), key: key})
	conn, err := d.connect(t.Context())
	must(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	relay = <-conns
	go func() {
		for {
			if _, _, err := relay.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	go func() { ways, _ := d.reach(); end <- d.read(t.Context(), conn, ways) }()
	return d, conn, relay, end
}

// Pings of the relay come while pictures fill a slow line. An answer would not get into it within the 5 s of the library, and
// then the connection would be gone.
func TestPingOnAFullLine(t *testing.T) {
	t.Parallel()
	d, conn, relay, ended := pinged(t, func(l net.Listener) net.Listener { return slowLine{l} })
	go func() {
		for t.Context().Err() == nil {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			_ = relay.Ping(ctx)
			cancel()
		}
	}()
	for from := time.Now(); time.Since(from) < 12*time.Second; {
		if err := d.send(t.Context(), conn, websocket.MessageBinary, make([]byte, 50<<10)); err != nil {
			t.Fatalf("after %s: %v", time.Since(from), err)
		}
	}
	select {
	case err := <-ended:
		t.Errorf("the connection is given up: %v", err)
	default:
	}
}

// Where nothing goes out, a ping has its answer. Right behind a picture it has none: that may still fill the line.
func TestPingWhileNothingMoves(t *testing.T) {
	d, conn, relay, _ := pinged(t, func(l net.Listener) net.Listener { return l })
	for _, last := range []time.Time{{}, time.Now().Add(-6 * time.Second)} {
		d.sent.Store(max(0, last.UnixNano()))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if err := relay.Ping(ctx); err != nil {
			t.Errorf("%v: %v", last, err)
		}
		cancel()
	}
	must(t, d.send(t.Context(), conn, websocket.MessageText, []byte("{}")))
	if d.answers(t.Context(), nil) {
		t.Error("an answer right behind a picture")
	}
}

// Somebody takes the connection and says nothing. That must not last as long as the whole demo.
func TestHandshakeHasALimit(t *testing.T) {
	before := line.Handshake
	line.Handshake = 100 * time.Millisecond
	defer func() { line.Handshake = before }()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer func() { _ = l.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d := newDemo(settings{url: "ws://" + l.Addr().String() + "/x", key: key})
	if _, err := d.connect(ctx); err == nil || ctx.Err() != nil {
		t.Errorf("it waits for ever: %v", err)
	}
}

// The maker of the app reads the log: no address of the relay, of the machine or of a name server.
func TestErrorHasNoAddress(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	at := l.Addr().String()
	_ = l.Close()
	for _, url := range []string{"ws://" + at + "/v1/demos/ID/device", "wss://no-such-name.invalid/v1/demos/ID/device"} {
		_, err := newDemo(settings{url: url, key: key}).connect(t.Context())
		if err == nil || strings.ContainsAny(strings.TrimPrefix(err.Error(), "no connection to the relay:"), "/:.0123456789") {
			t.Errorf("%v", err)
		}
	}
}

// What is in the app can read the key where this program began. So the app stays outside until the key is used up.
func TestNoAppBeforeTheKeyIsUsedUp(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer func() { _ = l.Close() }()
	folder := standInsFor(t)
	d := newDemo(settings{url: "ws://" + l.Addr().String() + "/x", key: key, app: "app.zip", sources: "swift",
		work: t.TempDir(), reports: filepath.Join(folder, "build"), first: time.Minute})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_ = d.run(ctx)
	raw, err := os.ReadFile(filepath.Join(folder, "calls"))
	if err != nil || !strings.Contains(string(raw), "iOS is ready") || strings.Contains(string(raw), "simctl install") {
		t.Errorf("%v, calls:\n%s", err, raw)
	}
}

// While one picture is on its way there is no answer, also when the one before it is long ago.
func TestPingBehindOnePicture(t *testing.T) {
	d, conn, _, _ := pinged(t, func(l net.Listener) net.Listener { return slowLine{l} })
	sent := make(chan error, 1)
	go func() { sent <- d.send(t.Context(), conn, websocket.MessageBinary, make([]byte, 8<<20)) }()
	for end := time.Now().Add(2 * time.Second); d.answers(t.Context(), nil); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a ping gets its answer behind a picture")
		}
	}
	select {
	case err := <-sent:
		t.Errorf("this line is not slow: %v", err)
	default:
	}
}
