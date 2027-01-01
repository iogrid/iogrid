package computer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// enter brings the computer into another network: one where somebody has to sign in first, or one that is open.
func (w *world) enter(t *testing.T, isHotel, isSilent bool) {
	t.Helper()
	w.ours.mu.Lock()
	w.hotel = isHotel
	for _, h := range w.homes {
		if err := h.silent(isSilent); err != nil {
			t.Fatal(err)
		}
	}
	w.ours.mu.Unlock()
	w.pretend.mu.Lock()
	w.index++
	w.pretend.mu.Unlock()
	w.moved <- struct{}{}
}

// silent: no packet of the tunnel gets through the network.
func (h *home) silent(is bool) error {
	if is {
		return h.wg.Down()
	}
	return h.wg.Up()
}

// In a hotel the person can open its page, hears that there is no VPN until then, and it goes on by itself.
func TestAHotel(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.enter(t, true, true)
	s := w.until(t, Connecting, "de-frankfurt", 3*time.Second)
	for begun := time.Now(); s.Reason != SignIn && time.Since(begun) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		if got := w.reads(t.Context()); s.Since != "" && got == "the open internet" {
			if s, _ = w.client.Status(t.Context()); s.Since != "" {
				t.Fatal("it lets go, and says that it protects")
			}
		}
		s, _ = w.client.Status(t.Context())
	}
	if s.State != Connecting || s.Reason != SignIn || s.Since != "" {
		t.Fatalf("%+v", s)
	}
	time.Sleep(100 * time.Millisecond)
	w.expect(t, "the open internet", "release", "take utun0 en1 1", "take utun0 en2 1", "release")
	w.ours.mu.Lock()
	w.hotel = false // they have signed in
	w.ours.mu.Unlock()
	w.enter(t, false, false)
	if s = w.until(t, On, "de-frankfurt", 20*time.Second); s.Reason != "" || s.Since == "" {
		t.Errorf("%+v", s)
	}
	if got := w.reads(t.Context()); got != "frankfurt" {
		t.Errorf("a program reads %q", got)
	}
}

// A page does not end a VPN that works: a network that means ill has to stop the tunnel too.
func TestAPageAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.enter(t, true, false)
	time.Sleep(3 * time.Second)
	w.until(t, On, "de-frankfurt", 3*time.Second)
	// Another place is not to be had now. It stays where it is.
	w.on(t, "ch-zurich")
	if s := w.until(t, On, "de-frankfurt", 10*time.Second); s.Reason != ServiceDown {
		t.Errorf("%+v", s)
	}
	w.expect(t, "frankfurt", "release", "take utun0 en1 1", "take utun0 en2 1")
}

// A tunnel is lowered before another one takes over. Where that one could not, it answers nobody any more, and a page in
// the next network is no reason to let go before our server has been asked.
func TestAPageAndATunnelThatHasEnded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.pretend.mu.Lock()
	w.refuses = true
	w.pretend.mu.Unlock()
	w.on(t, "ch-zurich")
	var s Status
	for begun := time.Now(); s.Reason != NoWayBeside && time.Since(begun) < 20*time.Second; time.Sleep(20 * time.Millisecond) {
		s, _ = w.client.Status(t.Context())
	}
	if s.Reason != NoWayBeside || s.State == Off || s.State == Failed {
		t.Fatalf("%+v", s)
	}
	w.ours.mu.Lock()
	w.asApple = true
	w.ours.mu.Unlock()
	w.pretend.mu.Lock()
	w.refuses = false
	w.pretend.mu.Unlock()
	w.enter(t, false, false)
	w.until(t, On, "de-frankfurt", 20*time.Second)
	if did := w.done(); len(did) != 4 || did[0] != "release" || did[2] != "take utun0 en2 1" {
		t.Errorf("done to the system: %q", did)
	}
	if got := w.reads(t.Context()); got != "frankfurt" {
		t.Errorf("a program reads %q", got)
	}
}

// It is switched on in the hotel.
func TestOnInAHotel(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ours.mu.Lock()
	w.deaf = true
	w.ours.mu.Unlock()
	w.enter(t, true, true)
	w.on(t, "")
	waits := func(why Problem) {
		t.Helper()
		var s Status
		for begun := time.Now(); time.Since(begun) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
			if s, _ = w.client.Status(t.Context()); s.State == Connecting && s.Reason == why {
				return
			}
		}
		t.Fatalf("%+v", s)
	}
	waits(SignIn)
	// The person goes home, and on the way there is no network.
	w.pretend.mu.Lock()
	w.noCard = true
	w.pretend.mu.Unlock()
	waits(Offline)
	w.pretend.mu.Lock()
	w.noCard = false
	w.pretend.mu.Unlock()
	waits(SignIn)
	if _, err := w.client.Off(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.until(t, Off, "", 5*time.Second)
	w.on(t, "")
	waits(SignIn)
	w.expect(t, "the open internet", "release")
	w.ours.mu.Lock()
	w.deaf = false
	w.ours.mu.Unlock()
	w.enter(t, false, false)
	w.until(t, On, "de-frankfurt", 20*time.Second)
}

func TestIsShut(t *testing.T) {
	t.Parallel()
	var status int
	var body string
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://sign-in.example/")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer web.Close()
	sys := &pretend{index: 1}
	g := newGate(sys, dialer(sys))
	g.page = web.URL
	for _, one := range []struct {
		status int
		body   string
		isShut bool
	}{
		{200, "<HTML><HEAD><TITLE>Success</TITLE></HEAD><BODY>Success</BODY></HTML>", false},
		{200, "<title>Welcome to the hotel</title> Success", true},
		{200, "", true}, {302, "", true}, {403, "", true}, {511, "", true}, {502, "", false}, {503, "", false},
	} {
		if status, body = one.status, one.body; g.isShut(t.Context()) != one.isShut {
			t.Errorf("%+v", one)
		}
	}
	web.Close()
	if g.isShut(t.Context()) {
		t.Error("nobody answers, and that is no page")
	}
	// Its name is asked at the router of this network.
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := l.ReadFrom(b)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil || len(m.Questions) != 1 {
				continue
			}
			m.Response = true
			if q := m.Questions[0]; q.Type == dnsmessage.TypeA && strings.HasPrefix(q.Name.String(), "captive.apple.com.") {
				m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class}, Body: &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}}}}
			}
			m.Additionals = nil
			if answer, err := m.Pack(); err == nil {
				_, _ = l.WriteTo(answer, from)
			}
		}
	}()
	web = httptest.NewServer(http.RedirectHandler("https://sign-in.example/", http.StatusFound))
	defer web.Close()
	_, port, _ := net.SplitHostPort(web.Listener.Addr().String())
	sys.router = netip.MustParseAddr("192.168.7.1")
	g = newGate(sys, func(ctx context.Context, network, address string) (net.Conn, error) {
		switch address {
		case "192.168.7.1:53":
			address = l.LocalAddr().String()
		case "127.0.0.1:" + port:
		default:
			return nil, errors.New("somebody else is asked: " + address)
		}
		return new(net.Dialer).DialContext(ctx, network, address)
	})
	g.page = "http://captive.apple.com:" + port
	if !g.isShut(t.Context()) {
		t.Error("the page of this network is not found")
	}
}
