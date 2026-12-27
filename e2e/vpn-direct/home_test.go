package vpndirect

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/net/dns/dnsmessage"

	server "github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
	"github.com/iogrid/iogrid/vpn/inside"
	"github.com/iogrid/iogrid/vpn/way"
)

const serviceToken = "a-token-for-the-tests"

// The internet behind the home: one server for everything. The first line says what is wanted.
//
//	get <n>: n bytes, then their hash; put <n>: takes n bytes and answers their hash; echo: everything back
func internet(t testing.TB) (at, names string) {
	t.Helper()
	l, u := onePort(t)
	t.Cleanup(func() { _ = l.Close(); _ = u.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serves(c)
		}
	}()
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := u.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = u.WriteTo(b[:n], from)
		}
	}()
	d, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := d.ReadFrom(b)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil || len(m.Questions) != 1 {
				continue
			}
			m.Response = true
			if q := m.Questions[0]; q.Type == dnsmessage.TypeA {
				m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: 60},
					Body: &dnsmessage.AResource{A: [4]byte{203, 0, 113, 80}}}}
			}
			m.Additionals = nil
			if answer, err := m.Pack(); err == nil {
				_, _ = d.WriteTo(answer, from)
			}
		}
	}()
	return l.Addr().String(), d.LocalAddr().String()
}

// onePort is the same port for TCP and for datagrams. Another test may have one of the two.
func onePort(t testing.TB) (l net.Listener, u net.PacketConn) {
	t.Helper()
	var err error
	for range 20 {
		if l, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
			break
		}
		if u, err = net.ListenPacket("udp4", l.Addr().String()); err == nil {
			return l, u
		}
		_ = l.Close()
	}
	t.Fatal(err)
	return nil, nil
}

var pattern = func() []byte {
	b := make([]byte, 1<<20+13)
	_, _ = rand.Read(b)
	return b
}()

func serves(c net.Conn) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReaderSize(c, 64<<10)
	line, err := r.ReadString('\n')
	if err != nil {
		return
	}
	var n int64
	switch {
	case strings.HasPrefix(line, "GET /"): // a website
		page := "the page " + strings.Fields(line)[1]
		_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(page), page)
	case strings.HasPrefix(line, "echo"):
		_, _ = io.Copy(c, r)
	case scan(line, "get %d", &n):
		hash := sha256.New()
		for left := n; left > 0; {
			part := pattern[:min(left, int64(len(pattern)))]
			hash.Write(part)
			if _, err := c.Write(part); err != nil {
				return
			}
			left -= int64(len(part))
		}
		_, _ = c.Write(hash.Sum(nil))
	case scan(line, "quick %d", &n): // without a hash, for the measurement of speed
		for left := n; left > 0; left -= int64(len(pattern)) {
			if _, err := c.Write(pattern[:min(left, int64(len(pattern)))]); err != nil {
				return
			}
		}
	case scan(line, "put %d", &n):
		hash := sha256.New()
		if _, err := io.CopyN(hash, r, n); err == nil {
			_, _ = c.Write(hash.Sum(nil))
		}
	}
}

func scan(line, format string, to *int64) bool {
	n, _ := fmt.Sscanf(line, format, to)
	return n == 1
}

// far is a line of TCP to our server that takes its time. hang makes all that are open now as dead as they are after a
// change of the network.
type far struct {
	at    string
	delay time.Duration
	mu    sync.Mutex
	open  []*atomic.Bool
}

func newFar(t testing.TB, to string, delay time.Duration) *far {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	f := &far{at: "http://" + l.Addr().String(), delay: delay}
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			dead := &atomic.Bool{}
			f.mu.Lock()
			f.open = append(f.open, dead)
			f.mu.Unlock()
			go func() {
				// One time there and back for TCP and one for TLS 1.3, which the test itself does not have.
				time.Sleep(4 * delay)
				b, err := net.Dial("tcp4", to)
				if err != nil {
					_ = a.Close()
					return
				}
				go f.pump(a, b, dead)
				f.pump(b, a, dead)
			}()
		}
	}()
	return f
}

func (f *far) hang() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, dead := range f.open {
		dead.Store(true)
	}
	f.open = nil
}

func (f *far) pump(to, from net.Conn, dead *atomic.Bool) {
	type part struct {
		at time.Time
		b  []byte
	}
	parts := make(chan part, 8) // as little as a good line has on the way
	go func() {
		defer func() { _ = to.Close() }()
		for p := range parts {
			time.Sleep(time.Until(p.at))
			if dead.Load() {
				continue
			}
			if _, err := to.Write(p.b); err != nil {
				_ = from.Close()
			}
		}
	}()
	defer close(parts)
	for {
		b := make([]byte, 32<<10)
		n, err := from.Read(b)
		if n > 0 {
			parts <- part{time.Now().Add(f.delay), b[:n]}
		}
		if err != nil {
			return
		}
	}
}

// scene is a home, a device and our server.
type scene struct {
	t        testing.TB
	w        *world
	server   string // without a delay
	home     *exec.Cmd
	stdin    io.WriteCloser
	mu       sync.Mutex
	told     told
	clocks   chan map[string]step
	toDevice *far
	cfg      way.Config
	owned    atomic.Pointer[ownhome.Computer]
}

// computer says whose the home's computer is from now on, and where.
func (s *scene) computer(is ownhome.Computer) { s.owned.Store(&is) }

type told struct {
	Status struct {
		Server  bool `json:"server"`
		Devices []struct {
			Direct *bool  `json:"direct"`
			RTT    int64  `json:"rtt_us"`
			Bytes  uint64 `json:"bytes"`
		} `json:"devices"`
	} `json:"status"`
	Processor int64 `json:"processor_ms"`
	// Clock is the answer to the word "clock": the time of each step since the last one.
	Clock map[string]step `json:"clock"`
}

type step struct {
	MS    float64 `json:"ms"`
	Calls int64   `json:"calls"`
}

func (s *scene) clock() map[string]step {
	_, _ = s.stdin.Write([]byte("clock\n"))
	return <-s.clocks
}

// setUp starts our server and the home's program. home nil: the real network of this computer. toServer is how long the
// way of each end to our server is.
func setUp(t testing.TB, w *world, home *network, toServer time.Duration) *scene {
	t.Helper()
	program := os.Getenv("HOME_PROGRAM")
	if program == "" {
		t.Skip("HOME_PROGRAM is not set: cargo build --example made_up_home --features clock,pretend")
	}
	stun := []string{}
	if w != nil {
		stun = append(stun, w.stun().String(), w.stun().String())
	} else {
		stun = append(stun, "127.0.0.1:9")
	}
	log := slog.New(slog.DiscardHandler)
	s := &scene{t: t, w: w, clocks: make(chan map[string]step, 1)}
	s.computer(ownhome.Computer{Owner: "ann", Country: "DE"})
	hub := server.New(server.Config{Store: &server.Memory{}, ServiceToken: serviceToken, STUN: stun, Log: log,
		NotOfferedIn: []string{"OM"}, Recheck: 500 * time.Millisecond,
		Home:     func(_ context.Context, credential string) (string, error) { return credential, nil },
		Computer: func(context.Context, string) (ownhome.Computer, error) { return *s.owned.Load(), nil }})
	r := chi.NewRouter()
	hub.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	at, names := internet(t)
	settings := map[string]any{"credential": "pc-1", "state": filepath.Join(t.TempDir(), "vpn.json"), "internet": at, "names": names,
		"server": newFar(t, srv.Listener.Addr().String(), toServer).at}
	if home != nil {
		through, end := home.entrance()
		t.Cleanup(end)
		settings["through"], settings["addresses"] = through, home.addresses()
	}
	text, _ := json.Marshal(settings)
	s.server, s.toDevice = srv.URL, newFar(t, srv.Listener.Addr().String(), toServer)
	s.home = exec.Command(program, string(text))
	s.home.Env = append(os.Environ(), "RUST_LOG="+os.Getenv("HOME_LOG"))
	s.home.Stderr = os.Stderr
	var err error
	if s.stdin, err = s.home.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := s.home.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.home.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.stdin.Close(); _ = s.home.Wait() })
	go func() {
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			var is told
			if json.Unmarshal(lines.Bytes(), &is) != nil {
				continue
			}
			if is.Clock != nil {
				s.clocks <- is.Clock
				continue
			}
			s.mu.Lock()
			s.told = is
			s.mu.Unlock()
		}
	}()
	s.until(10*time.Second, "the home is at our server", func() bool { return s.says().Status.Server })

	made := s.call("POST", "/internal/v1/vpn/accounts/ann/device-codes", nil)
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	joined := s.call("POST", "/v1/vpn/devices", map[string]string{"code": made["code"].(string), "name": "phone",
		"public_key": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())})
	s.cfg = way.Config{Server: s.toDevice.at, Credential: joined["credential"].(string), Key: [32]byte(key.Bytes())}
	if os.Getenv("DEVICE_LOG") != "" {
		s.cfg.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return s
}

func (s *scene) says() told {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.told
}

func (s *scene) until(most time.Duration, what string, is func() bool) time.Duration {
	s.t.Helper()
	began := time.Now()
	for !is() {
		if time.Since(began) > most {
			s.t.Fatalf("not within %v: %s", most, what)
		}
		time.Sleep(time.Millisecond)
	}
	return time.Since(began)
}

func (s *scene) call(method, path string, body any) map[string]any {
	s.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, s.server+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+serviceToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var answer map[string]any
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil || resp.StatusCode >= 300 {
		s.t.Fatalf("%s: %d %v %v", path, resp.StatusCode, answer, err)
	}
	return answer
}

// device is the person's end while it runs.
type device struct {
	*way.Tunnel
	net   *inside.Net
	began time.Time
}

// device starts it; p nil: with the real sockets of this computer.
func (s *scene) device(p *phone) *device {
	s.t.Helper()
	n, err := inside.New(way.Device, way.Home, way.MTU)
	if err != nil {
		s.t.Fatal(err)
	}
	cfg := s.cfg
	if p != nil {
		cfg.Sockets, cfg.Addresses, cfg.LeavesFrom = p, p.addresses, p.leavesFrom
		cfg.More = func() (net.PacketConn, error) { return p.open(0), nil }
	}
	d := &device{net: n, began: time.Now()}
	if d.Tunnel, err = way.Start(cfg, n); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(d.Close)
	return d
}

// ask opens a connection to the internet behind the home and says what is wanted.
func (s *scene) ask(d *device, what string) net.Conn {
	s.t.Helper()
	select {
	case <-d.Ready():
	case <-time.After(20 * time.Second):
		s.t.Fatalf("no greeting: %+v", d.Status())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := d.net.DialContext(ctx, "tcp", "203.0.113.80:80")
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := io.WriteString(c, what+"\n"); err != nil {
		s.t.Fatal(err)
	}
	return c
}

// got is how a transfer went.
type got struct {
	took  time.Duration
	first time.Duration
	// gap is the longest time without a byte.
	gap time.Duration
	at  time.Time // when the gap began
}

// get loads n bytes and compares their hash. each is called after every part.
func (s *scene) get(d *device, n int64, each func(done int64)) got {
	s.t.Helper()
	began := time.Now()
	c := s.ask(d, fmt.Sprintf("get %d", n))
	defer func() { _ = c.Close() }()
	hash := sha256.New()
	b := make([]byte, 64<<10)
	var g got
	last, done := time.Now(), int64(0)
	for done < n {
		_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
		part, err := c.Read(b[:min(int64(len(b)), n-done)])
		now := time.Now()
		if err != nil {
			s.t.Fatalf("after %d of %d bytes: %v; %+v", done, n, err, d.Status())
		}
		if done == 0 {
			g.first = now.Sub(began)
		} else if now.Sub(last) > g.gap {
			g.gap, g.at = now.Sub(last), last
		}
		last = now
		hash.Write(b[:part])
		done += int64(part)
		if each != nil {
			each(done)
		}
	}
	g.took = time.Since(began)
	theirs := make([]byte, 32)
	if _, err := io.ReadFull(c, theirs); err != nil || !bytes.Equal(theirs, hash.Sum(nil)) {
		s.t.Fatalf("other bytes than were sent: %v", err)
	}
	return g
}

// put sends n bytes and compares the hash that the other side has.
func (s *scene) put(d *device, n int64, each func(done int64)) time.Duration {
	s.t.Helper()
	began := time.Now()
	c := s.ask(d, fmt.Sprintf("put %d", n))
	defer func() { _ = c.Close() }()
	hash := sha256.New()
	for done := int64(0); done < n; {
		part := pattern[done%1000 : min(32<<10+done%1000, done%1000+n-done)]
		_ = c.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := c.Write(part); err != nil {
			s.t.Fatalf("after %d of %d bytes: %v", done, n, err)
		}
		hash.Write(part)
		done += int64(len(part))
		if each != nil {
			each(done)
		}
	}
	theirs := make([]byte, 32)
	_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
	if _, err := io.ReadFull(c, theirs); err != nil || !bytes.Equal(theirs, hash.Sum(nil)) {
		s.t.Fatalf("other bytes than were sent: %v %s", err, hex.EncodeToString(theirs))
	}
	return time.Since(began)
}

// echoes measures n times there and back with one connection; the median.
func (s *scene) echoes(d *device, n int) time.Duration {
	s.t.Helper()
	c := s.ask(d, "echo")
	defer func() { _ = c.Close() }()
	b := make([]byte, 100)
	var all []time.Duration
	for range n {
		began := time.Now()
		if _, err := c.Write(b); err != nil {
			s.t.Fatal(err)
		}
		if _, err := io.ReadFull(c, b); err != nil {
			s.t.Fatal(err)
		}
		all = append(all, time.Since(began))
		time.Sleep(5 * time.Millisecond)
	}
	return median(all)
}
