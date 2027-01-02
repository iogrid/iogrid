package vpndirect

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
)

// says once more that something goes through the tunnel, until stop is called.
func (s *scene) keepsBusy(d *device) (c net.Conn, stop func()) {
	c = s.ask(d, "echo")
	end := make(chan struct{})
	var done sync.WaitGroup
	done.Go(func() {
		for {
			select {
			case <-end:
				return
			case <-time.After(20 * time.Millisecond):
				_, _ = c.Write([]byte("x"))
			}
		}
	})
	done.Go(func() { _, _ = io.Copy(io.Discard, c) })
	return c, func() { close(end); _ = c.Close(); done.Wait() }
}

func (s *scene) isDirect() bool {
	all := s.says().Status.Devices
	return len(all) == 1 && all[0].Direct != nil && *all[0].Direct
}

// Somebody on the way holds the messages of the device back and sends them to the home from another address: what the
// home sends there is no more than three times what came. And what the home has had once it does not answer again.
func TestSealedMessagesFromAFalseAddress(t *testing.T) {
	w, s, p := pair(t, 50, 0, 0, 0)
	d := s.device(p.phone)
	s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct && s.isDirect() })
	_, stop := s.keepsBusy(d)
	defer stop()

	var mu sync.Mutex
	var kept [][]byte
	var home netip.AddrPort
	came := 0
	victim := func() (netip.AddrPort, *int) {
		at, went := netip.AddrPortFrom(w.outside(), 53), 0
		w.owns(at.Addr(), func(_, _ netip.AddrPort, data []byte) {
			mu.Lock()
			went += len(data)
			mu.Unlock()
		})
		return at, &went
	}
	first, went := victim()
	outer := p.home.routers[0].outer
	w.onTheWay(func(_, to netip.AddrPort, data []byte) bool {
		if to.Addr() != outer || !bytes.HasPrefix(data, []byte("iog1")) {
			return true
		}
		mu.Lock()
		home, kept, came = to, append(kept, data), came+len(data)
		mu.Unlock()
		p.home.arrives(first, to, data)
		return false
	})
	time.Sleep(5 * time.Second)
	w.onTheWay(nil)
	time.Sleep(300 * time.Millisecond)
	s.until(10*time.Second, "a direct way again", func() bool { return d.Status().Direct && s.isDirect() })

	second, more := victim()
	mu.Lock()
	again := kept
	mu.Unlock()
	for _, data := range again {
		p.home.arrives(second, home, data)
	}
	time.Sleep(time.Second)
	mu.Lock()
	defer mu.Unlock()
	t.Logf("%d messages, %d bytes from a false address; %d bytes went there", len(kept), came, *went)
	if came == 0 || *went == 0 || *went > 3*came {
		t.Error("not as it should be")
	}
	if *more > 0 || !d.Status().Direct || !s.isDirect() {
		t.Errorf("%d bytes for %d old messages; direct: %v, %v", *more, len(again), d.Status().Direct, s.isDirect())
	}
}

// Another program makes a network of its own on one of the two computers, for example for a container: the direct way
// stays. When the computer really is in another network, the way is looked for again.
func TestOneMoreAddress(t *testing.T) {
	_, s, p := pair(t, 50, 0, 1, 0)
	s.cfg.Watch = true
	d := s.device(p.phone)
	s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct && s.isDirect() })
	_, stop := s.keepsBusy(d)
	defer stop()
	homeHas := func(all ...netip.Addr) {
		b, _ := json.Marshal(all)
		_, _ = s.stdin.Write(append(b, '\n'))
	}
	stays := func(what string, long time.Duration) {
		t.Helper()
		for began := time.Now(); time.Since(began) < long; time.Sleep(time.Millisecond) {
			if !d.Status().Direct || !s.isDirect() {
				t.Fatalf("%s: the direct way is left after %v: %v, %v", what, time.Since(began), d.Status().Direct, s.isDirect())
			}
		}
	}
	homeHas(p.home.v4, netip.MustParseAddr("172.17.0.1"))
	p.alsoHas(netip.MustParseAddr("172.18.0.1"))
	stays("one more", 7*time.Second) // the home looks every 5 s, the device every 2 s
	homeHas(p.home.v4)
	p.alsoHas()
	stays("one less", 7*time.Second)

	homeHas(netip.MustParseAddr("192.168.44.44"))
	s.until(8*time.Second, "the home looks again", func() bool { return !s.isDirect() })
	s.until(8*time.Second, "a direct way again", func() bool { return d.Status().Direct && s.isDirect() })
}

// What our server ends has ended at once, also what goes straight from one end to the other.
func TestTheEndOfADevice(t *testing.T) {
	for name, end := range map[string]func(*scene){
		"the account is deleted":           func(s *scene) { s.call("DELETE", "/internal/v1/vpn/accounts/ann", nil) },
		"the computer is somebody else's":  func(s *scene) { s.computer(ownhome.Computer{Owner: "bob", Country: "DE"}) },
		"the computer is in another place": func(s *scene) { s.computer(ownhome.Computer{Owner: "ann", Country: "OM"}) },
	} {
		t.Run(name, func(t *testing.T) {
			_, s, p := pair(t, 50, 0, 0, 0)
			d := s.device(p.phone)
			s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct })
			c := s.ask(d, "echo")
			defer func() { _ = c.Close() }()
			answers := func(within time.Duration) bool {
				_, _ = c.Write([]byte("x"))
				_ = c.SetReadDeadline(time.Now().Add(within))
				_, err := c.Read(make([]byte, 10))
				return err == nil
			}
			if !answers(5 * time.Second) {
				t.Fatal("no answer")
			}
			end(s)
			began := time.Now()
			for answers(300 * time.Millisecond) {
				if time.Since(began) > 3*time.Second {
					t.Fatal("it still goes through the home")
				}
				time.Sleep(10 * time.Millisecond)
			}
			took := time.Since(began)
			// And it does not come back.
			for time.Since(began) < 6*time.Second {
				if answers(200 * time.Millisecond) {
					t.Fatal("it goes through the home again")
				}
			}
			t.Logf("over after %v; %+v", round(took), d.Status())
		})
	}
}

// homeAlone is how long the home of these tests goes on without our server; everybody else's does for 15 minutes.
const homeAlone = 10 * time.Second

// Our server is away for good, and a phone that was taken out meanwhile hears nothing of it: the home ends it by itself.
func TestOurServerIsAwayForGood(t *testing.T) {
	_, s, p := pair(t, 50, 0, 0, 0)
	d := s.device(p.phone)
	s.until(5*time.Second, "a direct way", func() bool { return d.Status().Direct && s.isDirect() })
	c := s.ask(d, "echo")
	defer func() { _ = c.Close() }()
	answers := func() bool {
		_, _ = c.Write([]byte("x"))
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, err := c.Read(make([]byte, 10))
		return err == nil
	}
	s.toDevice.away(true)
	s.toHome.away(true)
	began, last := time.Now(), time.Time{}
	s.call("DELETE", "/internal/v1/vpn/accounts/ann", nil)
	for answers() {
		last = time.Now()
		if last.Sub(began) > homeAlone+time.Minute {
			t.Fatal("it still goes through the home")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The direct way does not need us all the time.
	if last.Sub(began) < homeAlone-time.Second {
		t.Fatal("it was over after", last.Sub(began))
	}
	for range 5 {
		if answers() {
			t.Fatal("it goes through the home again")
		}
	}
	t.Logf("over after %v", round(last.Sub(began)))
}
