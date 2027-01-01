package vpndirect

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	server "github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/vpn/way"
)

// at is a place on the internet that is made up for guests: the guard of a home lets nobody to an example address.
func at(last byte, port uint16) string {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{93, 184, 216, last}), port).String()
}

var shop = at(34, 80)

// opens says for whom the home is open from now on.
func (s *scene) opens(own bool, guests, rate int) {
	_, _ = fmt.Fprintf(s.stdin, "{\"own\":%t,\"guests\":%d,\"rate\":%d}\n", own, guests, rate)
}

// guest is somebody at the VPN whom our server sends to this home, as soon as it knows that the home is open.
func (s *scene) guest(p *phone) *device {
	s.t.Helper()
	return s.oneMore(p, false)
}

// oneMore is a guest who hides his address from the home, or does not.
func (s *scene) oneMore(p *phone, hides bool) *device {
	s.t.Helper()
	var d *device
	s.until(5*time.Second, "a place for a guest", func() bool {
		var err error
		d, err = s.comes(p, hides)
		return err == nil
	})
	return d
}

func (s *scene) comes(p *phone, hides bool) (*device, error) {
	session := rand.Text()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	place, err := s.hub.Pick(s.t.Context(), session, "de")
	if err != nil {
		return nil, err
	}
	credential, hash := server.Credential(session)
	s.guests.Add(server.Guest{Session: session, Computer: place.Computer, PublicKey: key.PublicKey().Bytes(), SecretHash: hash})
	return s.start(way.Config{Server: s.toDevice.at, Credential: credential, Key: [32]byte(key.Bytes()), Hide: hides, Log: s.cfg.Log,
		Knows: func(_ string, home []byte) bool { return base64.StdEncoding.EncodeToString(home) == place.Key }}, p), nil
}

// asksFor asks the home for the address of a name and returns the code of the answer (RFC 1035, 4.1.1).
func (d *device) asksFor(t *testing.T, name string) byte {
	t.Helper()
	q := []byte{7, 7, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for label := range strings.SplitSeq(name, ".") {
		q = append(append(q, byte(len(label))), label...)
	}
	c, err := d.net.DialContext(t.Context(), "udp", netip.AddrPortFrom(way.Home, 53).String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	if _, err := c.Write(append(q, 0, 0, 1, 0, 1)); err != nil {
		t.Fatal(err)
	}
	a := make([]byte, 512)
	if n, err := c.Read(a); err != nil || n < 12 {
		t.Fatal(n, err)
	}
	return a[3] & 15
}

func answers(c net.Conn, within time.Duration) bool {
	_, _ = c.Write([]byte("x"))
	_ = c.SetReadDeadline(time.Now().Add(within))
	_, err := c.Read(make([]byte, 10))
	return err == nil
}

// A stranger goes out through a home behind a usual router, straight to it, while its owner uses it as well. He gets to
// the internet and to nothing else.
func TestAGuest(t *testing.T) {
	_, s, p := pair(t, 50, 0, 1, 0)
	s.opens(true, 1, 10_000_000)
	guest := s.guest(p.phone)
	up, down := line(between/2, 50, 0)
	own := s.device(newPhone(devices[1].make(s.w, up, down)))
	s.getAt(guest, shop, 3_000_000, nil)
	s.get(own, 3_000_000, nil)
	s.until(5*time.Second, "two direct ways", func() bool { return guest.Status().Direct && own.Status().Direct })
	if _, err := s.comes(p.phone, false); err == nil {
		t.Error("there is a place for a second one")
	}

	// A name is asked of the home, and one that leads into it has no address.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, err := guest.net.DialContext(ctx, "tcp", "shop.example:80")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if c, err = guest.net.DialContext(ctx, "tcp", "inside.example:80"); err == nil {
		t.Error("a name leads into the home")
		_ = c.Close()
	}
	// It hears the same of it as of a name that nobody has, and not sooner.
	for _, name := range []string{"inside.example", "nobody.example"} {
		began := time.Now()
		if code := guest.asksFor(t, name); code != 3 {
			t.Errorf("%s: the answer is %d", name, code)
		}
		if took := time.Since(began); took < time.Second || took > 1500*time.Millisecond {
			t.Errorf("%s: the answer took %v", name, took)
		}
	}
	for _, to := range []string{"127.0.0.1:80", "192.168.1.1:80", "10.0.0.1:443", "172.16.0.1:443", "169.254.169.254:80",
		"100.64.0.1:443", "224.0.0.251:443", "203.0.113.80:80", way.Home.String() + ":80", at(34, 25), at(34, 22), at(34, 445), at(66, 443)} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		if c, err := guest.net.DialContext(ctx, "tcp", to); err == nil {
			t.Errorf("a guest reaches %s", to)
			_ = c.Close()
		}
		cancel()
	}
	datagram := func(to string, want bool) {
		c, err := guest.net.DialContext(t.Context(), "udp", to)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		if got := answers(c, time.Second); got != want {
			t.Errorf("a datagram to %s has an answer: %v", to, got)
		}
	}
	datagram(at(34, 443), true)
	for _, to := range []string{"192.168.1.1:443", "224.0.0.251:5353", "203.0.113.80:443", at(34, 1900), at(34, 69), at(34, 53), at(66, 443)} {
		datagram(to, false)
	}

	// The owner says no on our website: it is over at once, and the own device notices nothing.
	c = s.askAt(guest, shop, "echo")
	defer func() { _ = c.Close() }()
	o := s.ask(own, "echo")
	defer func() { _ = o.Close() }()
	if !answers(c, 5*time.Second) || !answers(o, 5*time.Second) {
		t.Fatal("no answer")
	}
	s.call("DELETE", "/internal/v1/vpn/accounts/ann/homes/pc-1/guests", nil)
	began := time.Now()
	for answers(c, 300*time.Millisecond) {
		if time.Since(began) > 2*time.Second {
			t.Fatal("it still goes through the home")
		}
	}
	t.Logf("over after %v", round(time.Since(began)))
	s.until(2*time.Second, "the home has nobody", func() bool { return len(s.says().Status.Guests) == 0 })
	if !answers(o, 2*time.Second) || !own.Status().Direct {
		t.Error("the own device has lost its connection")
	}
	if is := s.says().Status; is.GuestBytes < 3_000_000 || len(is.Devices) != 1 {
		t.Errorf("%+v", is)
	}
	// Our server takes the owner's yes again only when it is a new one.
	if _, err := s.comes(p.phone, false); err == nil {
		t.Error("there is a place after the no")
	}
	s.opens(true, 1, 10_000_000)
	s.getAt(s.guest(p.phone), shop, 100_000, nil)
}

// Somebody who hides his address from the owner of the home goes out through it all the same, and nothing of his own network
// is ever seen outside. When our server is away he waits, and takes no other way.
func TestAGuestWhoHides(t *testing.T) {
	// Both have IPv6, so everybody else has a direct way here at once.
	w, s, p := pair(t, 50, 0, 2, 2)
	s.opens(true, 2, 10_000_000)
	var seen atomic.Int64
	his := func(at netip.AddrPort) bool {
		return at.Addr() == p.first.v6 || at.Addr() == p.first.routers[0].outer
	}
	w.onTheWay(func(from, to netip.AddrPort, _ []byte) bool {
		if his(from) || his(to) {
			seen.Add(1)
		}
		return true
	})
	guest := s.oneMore(p.phone, true)
	s.getAt(guest, shop, 3_000_000, nil)
	guest.Moved()
	const away = 3 * time.Second
	var gone bool
	var back atomic.Bool
	g := s.getAt(guest, shop, 12_000_000, func(done int64) {
		if done > 4_000_000 && !gone {
			gone = true
			s.toDevice.away(true)
			time.AfterFunc(away, func() { back.Store(true); s.toDevice.away(false) })
		}
	})
	t.Logf("our server was away for %v, and nothing came for %v", away, round(g.gap))
	if g.gap < away-time.Second || !back.Load() {
		t.Errorf("there was another way while our server was away: %v", g.gap)
	}
	if g.gap > 20*time.Second {
		t.Errorf("the line hung, and that was noticed after %v", g.gap)
	}
	if guest.Status().Direct {
		t.Error("he says that he is straight there")
	}
	if all := s.says().Status.Guests; len(all) != 1 || all[0].Direct != nil && *all[0].Direct {
		t.Errorf("the home says %+v", all)
	}
	p.mu.Lock()
	sockets := len(p.ports)
	p.mu.Unlock()
	if sockets != 0 || seen.Load() != 0 {
		t.Errorf("%d sockets and %d packets of somebody who hides", sockets, seen.Load())
	}

	// The same phone without it is straight there, so this world would have shown it.
	open := s.guest(p.phone)
	s.getAt(open, shop, 1_000_000, nil)
	s.until(5*time.Second, "a direct way", func() bool { return open.Status().Direct })
	if seen.Load() == 0 {
		t.Error("nobody sees anything here")
	}
}

// What it costs to hide: a guest who fetches something, straight and through our server, for homes with lines of several
// speeds. The line of the home is as quick on both ways.
func TestWhatHidingCosts(t *testing.T) {
	if os.Getenv("SPEED") == "" {
		t.Skip("SPEED is not set")
	}
	const phones = 100 // Mbit/s
	for _, c := range []struct{ line, owner int }{{10, 20}, {20, 20}, {50, 20}, {100, 20}, {50, 1000}, {100, 1000}} {
		var speed [2]float64
		var delay [2]time.Duration
		for i, hides := range []bool{false, true} {
			t.Run(fmt.Sprintf("line %d, owner %d, hides %v", c.line, c.owner, hides), func(t *testing.T) {
				w := newWorld()
				t.Cleanup(func() { close(w.ended) })
				up, down := line(between/2, float64(c.line), 0)
				s := setUp(t, w, homes[1].make(w, up, down), toServer)
				s.toHome.slow(c.line)
				s.toDevice.slow(phones)
				s.opens(false, 1, c.owner*1e6/8)
				up, down = line(between/2, phones, 0)
				guest := s.oneMore(newPhone(devices[1].make(w, up, down)), hides)
				s.echoesAt(guest, shop, 5)
				if !hides {
					s.until(5*time.Second, "a direct way", func() bool { return guest.Status().Direct })
				}
				delay[i] = s.echoesAt(guest, shop, 60)
				done := s.takes(guest)
				time.Sleep(9 * time.Second) // it begins with a part
				before := done.Load()
				time.Sleep(6 * time.Second)
				speed[i] = mbit(done.Load()-before, 6*time.Second)
				if guest.Status().Direct == hides {
					t.Error("it went the other way")
				}
			})
		}
		t.Logf("line %d, owner %d: straight %.1f Mbit/s and %v there and back; hidden %.1f Mbit/s (%.0f%% less) and %v",
			c.line, c.owner, speed[0], round(delay[0]), speed[1], 100*(1-speed[1]/speed[0]), round(delay[1]))
	}
}

// Two guests have the speed that the owner gives them, both about the same of it, and the own device has all of its own.
func TestTheSpeedOfGuests(t *testing.T) {
	_, s, p := pair(t, 100, 0, 1, 0)
	const rate = 2_500_000 // 20 Mbit/s
	s.opens(true, 5, rate)
	phone := func() *phone {
		up, down := line(between/2, 100, 0)
		return newPhone(devices[1].make(s.w, up, down))
	}
	one, other := s.takes(s.guest(p.phone)), s.takes(s.guest(phone()))
	time.Sleep(9 * time.Second) // it begins with a part
	a, b := one.Load(), other.Load()
	time.Sleep(5 * time.Second)
	a, b = one.Load()-a, other.Load()-b
	own := s.device(phone())
	took := s.get(own, 20_000_000, nil).took
	t.Logf("guests %.1f and %.1f Mbit/s, the own device %.1f Mbit/s beside them",
		mbit(a, 5*time.Second), mbit(b, 5*time.Second), mbit(20_000_000, took))
	if sum := float64(a+b) / 5; sum > rate*1.1 || sum < rate*0.7 {
		t.Errorf("%.0f bytes a second of %d", sum, rate)
	}
	if a > 2*b || b > 2*a {
		t.Errorf("one has much more than the other: %d and %d", a, b)
	}
	if got := mbit(20_000_000, took); got < 40 {
		t.Errorf("the own device has only %.1f Mbit/s", got)
	}
}

// takes lets somebody fetch as much as there is until the end of the test, and counts it.
func (s *scene) takes(d *device) *atomic.Int64 {
	c, done := s.askAt(d, shop, "quick 1000000000"), new(atomic.Int64)
	s.t.Cleanup(func() { _ = c.Close() })
	go func() {
		for b := make([]byte, 64<<10); ; {
			n, err := c.Read(b)
			done.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()
	return done
}

// Somebody in the home needs nine parts of ten of its line: a guest has what is left, and nobody in the home waits for it.
func TestGuestsGiveWay(t *testing.T) {
	w := newWorld()
	t.Cleanup(func() { close(w.ended) })
	const all = 20 // Mbit/s
	up, down := line(between/2, all, 0)
	s := setUp(t, w, homes[1].make(w, up, down), toServer)
	s.opens(false, 1, 12_500_000)
	out, back := line(between/2, 100, 0)
	guest := s.guest(newPhone(devices[1].make(w, out, back)))

	// What the home sends by itself, and how long it stands in the router.
	var needs, sent, came, waited atomic.Int64
	go func() {
		tick, left, last := time.NewTicker(2*time.Millisecond), 0.0, time.Now()
		defer tick.Stop()
		for {
			select {
			case <-w.ended:
				return
			case <-tick.C:
			}
			at := time.Now()
			left += float64(needs.Load()) * 1e6 / 8 * at.Sub(last).Seconds()
			for last = at; left > 0; left -= 1428 {
				sent.Add(1)
				up.push(w, 1400, func() {
					came.Add(1)
					waited.Add(int64(time.Since(at) - up.delay))
				})
			}
		}
	}()

	done := s.takes(guest)
	had := func(wait, during time.Duration) float64 {
		time.Sleep(wait)
		sent.Store(0)
		came.Store(0)
		waited.Store(0)
		before := done.Load()
		time.Sleep(during)
		return mbit(done.Load()-before, during)
	}
	alone := had(8*time.Second, 4*time.Second)
	needs.Store(all * 9 / 10)
	beside := had(5*time.Second, 6*time.Second)
	lost, wait := 1-float64(came.Load())/float64(sent.Load()), time.Duration(waited.Load()/max(came.Load(), 1))
	needs.Store(0)
	again := had(12*time.Second, 4*time.Second)
	t.Logf("a guest alone %.1f Mbit/s of %d; beside the home %.1f, which waits %v and loses %.1f%%; alone again %.1f",
		alone, all, beside, round(wait), 100*lost, again)
	if alone < all*0.6 || again < all*0.5 {
		t.Error("a guest has little of a line that nobody needs")
	}
	if beside > all*0.2 || wait > 25*time.Millisecond || lost > 0.02 {
		t.Error("the home notices it")
	}
}

// Somebody at the VPN looks for open doors on the internet: the home lets him to a few.
func TestAScanThroughAHome(t *testing.T) {
	_, s, p := pair(t, 100, 0, 1, 0)
	s.opens(false, 1, 10_000_000)
	guest := s.guest(p.phone)
	_ = s.askAt(guest, shop, "echo").Close()
	reached := make(chan bool)
	const tries = 400
	for i := range tries {
		go func() {
			// Nobody is at home at these addresses.
			to := netip.AddrPortFrom(netip.AddrFrom4([4]byte{93, 184, byte(100 + i/250), byte(1 + i%250)}), 443)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			c, err := guest.net.DialContext(ctx, "tcp", to.String())
			if err == nil {
				_ = c.Close()
			}
			// A refusal comes from there; who is not let out hears nothing.
			reached <- ctx.Err() == nil
		}()
	}
	n := 0
	for range tries {
		if <-reached {
			n++
		}
	}
	t.Logf("%d of %d", n, tries)
	if n < 40 || n > 70 {
		t.Errorf("%d of %d", n, tries)
	}
}
