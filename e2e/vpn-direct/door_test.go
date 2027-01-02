package vpndirect

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	server "github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/direct"
	"github.com/iogrid/iogrid/vpn/way"
)

// desk is the one place at a computer that is there for a customer's program.
var desk = net.JoinHostPort(way.Home.String(), "80")

// homeKey is the public half of the key that the home's program has in these tests.
var homeKey = func() [32]byte {
	private, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		panic(err)
	}
	return [32]byte(private.PublicKey().Bytes())
}()

// signer signs passes, as program-gateway does, and shows its key to our server.
func (s *scene) signer(t testing.TB) (keysAt string) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s.signs = private
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(direct.Keys{direct.KeyID(public): public})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func number() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// pass lets the door with this key to the home, or to what change makes of it.
func (s *scene) pass(door [32]byte, change func(*direct.Pass)) string {
	now := time.Now().Truncate(time.Second)
	jti := number()
	p := direct.Pass{JTI: jti, From: door, Signs: door, To: homeKey, ToID: direct.ComputerMark(jti, "pc-1"), Kind: direct.AI, Run: number(), For: number(), Most: 1000,
		Issued: now, Expires: now.Add(direct.Longest)}
	if change != nil {
		change(&p)
	}
	text, err := direct.Sign(p, direct.KeyID(s.signs.Public().(ed25519.PublicKey)), s.signs)
	if err != nil {
		panic(err)
	}
	return text
}

// door is the program of a customer. Each time it comes to our server it has another pass.
func (s *scene) door(p *phone, change func(*direct.Pass)) *device {
	s.t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.start(way.Config{Server: s.toDevice.at, Key: [32]byte(key.Bytes()), Computer: homeKey, Log: s.cfg.Log, Pass: func() string {
		pass := s.pass([32]byte(key.PublicKey().Bytes()), change)
		s.comesFrom(pass, p.outer)
		return pass
	}}, p)
}

func (d *device) isReady() bool {
	select {
	case <-d.Ready():
		return true
	default:
		return false
	}
}

// A customer's program comes to the desk of the computer, straight, and to nothing else: not to another port, not into the
// home and not to the internet. The owner's phone goes through the same computer meanwhile.
func TestADoor(t *testing.T) {
	_, s, p := pair(t, 50, 0, 1, 0)
	up, down := line(between/2, 50, 0)
	own := s.device(newPhone(devices[1].make(s.w, up, down)))
	door := s.door(p.phone, nil)
	s.getAt(door, desk, 3_000_000, nil)
	s.get(own, 3_000_000, nil)
	s.until(5*time.Second, "two direct ways", func() bool { return door.Status().Direct && own.Status().Direct })
	if is := s.says().Status; len(is.Devices) != 1 || len(is.Guests) != 0 || len(is.Customers) != 1 {
		t.Errorf("%+v", is)
	}
	inside := way.Home.String()
	for _, to := range []string{inside + ":443", inside + ":53", inside + ":8080", way.Device.String() + ":80", "203.0.113.80:80", shop, "127.0.0.1:80",
		"192.168.1.1:80", "10.0.0.1:443", "172.16.0.1:443", "169.254.169.254:80", "100.64.0.1:443", "[2001:db8::1]:80"} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		if c, err := door.net.DialContext(ctx, "tcp", to); err == nil {
			t.Errorf("a customer's program reaches %s", to)
			_ = c.Close()
		}
		cancel()
	}
	for _, to := range []string{desk, inside + ":53", "203.0.113.80:53", "192.168.1.1:53", at(34, 443)} {
		c, err := door.net.DialContext(t.Context(), "udp", to)
		if err != nil {
			t.Fatal(err)
		}
		if answers(c, 500*time.Millisecond) {
			t.Errorf("a datagram to %s has an answer", to)
		}
		_ = c.Close()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if c, err := door.net.DialContext(ctx, "tcp", "shop.example:80"); err == nil {
		t.Error("a name has an address")
		_ = c.Close()
	}
	s.getAt(door, desk, 100_000, nil)

	// The owner wants no customers any more.
	c := s.askAt(door, desk, "echo")
	defer func() { _ = c.Close() }()
	o := s.ask(own, "echo")
	defer func() { _ = o.Close() }()
	if !answers(c, 5*time.Second) || !answers(o, 5*time.Second) {
		t.Fatal("no answer")
	}
	_, _ = s.stdin.Write([]byte(`{"own":true,"guests":0,"rate":0}` + "\n"))
	s.until(2*time.Second, "the customer is out", func() bool { return len(s.says().Status.Customers) == 0 })
	if answers(c, time.Second) || !answers(o, 2*time.Second) {
		t.Error("it is not over, or the owner's phone has lost its connection")
	}
}

// Nobody gets in with what is no good pass for this computer: our server does not bring them, and where it would, the
// computer does not take them.
func TestWhoIsLetInByNobody(t *testing.T) {
	all := func(_ context.Context, pass string) (server.Door, error) {
		var is struct{ From string }
		raw, err := base64.RawURLEncoding.DecodeString(strings.Split(pass, ".")[1])
		if err = errors.Join(err, json.Unmarshal(raw, &is)); err != nil {
			return server.Door{}, err
		}
		from, err := base64.RawURLEncoding.DecodeString(is.From)
		return server.Door{From: [32]byte(from), To: homeKey, JTI: "x", ToID: direct.ComputerMark("x", "pc-1"), Expires: time.Now().Add(time.Hour)}, err
	}
	old := func(p *direct.Pass) {
		p.Issued, p.Expires = p.Issued.Add(-11*time.Minute), p.Issued.Add(-2*time.Minute)
	}
	elsewhere := func(p *direct.Pass) { p.To = p.From }
	another := func(p *direct.Pass) { p.ToID = direct.ComputerMark(p.JTI, "pc-2") }
	stranger := func(p *direct.Pass) { p.From = [32]byte(bytes.Repeat([]byte{9}, 32)) }
	for _, c := range []struct {
		name, problem string
		change        func(*direct.Pass)
		// lets: our server lets everybody come.
		lets bool
	}{
		{"an old pass", "pass", old, false},
		{"an old pass, at the computer", "pass", old, true},
		{"for another computer", "home_away", elsewhere, false},
		{"for another computer, at the computer", "pass", elsewhere, true},
		{"for another computer that names the same key", "home_away", another, false},
		{"another key than that of the pass", "no_direct_way", stranger, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld()
			defer close(w.ended)
			up, down := line(between/2, 50, 0)
			s := setUp(t, w, homes[0].make(w, up, down), toServer, func(cfg *server.Config) {
				if c.lets {
					cfg.Doors = all
				}
			})
			up, down = line(between/2, 50, 0)
			door := s.door(newPhone(devices[0].make(w, up, down)), c.change)
			took := s.until(15*time.Second, c.problem, func() bool { return door.Status().Problem == c.problem })
			t.Logf("%s after %v", door.Status().Problem, round(took))
			time.Sleep(2 * time.Second)
			if is := door.Status(); door.isReady() || is.Connected || is.Direct {
				t.Errorf("it is in: %+v", is)
			}
			if n := len(s.says().Status.Customers); n != 0 && c.problem != "no_direct_way" {
				t.Errorf("the computer has %d customers", n)
			}
		})
	}
}

// Somebody whose program is changed never answers and comes as somebody else every two seconds. The computer sends its many
// packets once in 20 s and not each time.
func TestNewDoorsBringNoNewGuesses(t *testing.T) {
	w, s, p := pair(t, 50, 0, 1, 3)
	his, home := p.first.routers[0].outer, p.home.routers[0].outer
	var mu sync.Mutex
	ports := map[uint16]int{}
	w.onTheWay(func(from, to netip.AddrPort, _ []byte) bool {
		if from.Addr() == home && to.Addr() == his {
			mu.Lock()
			ports[to.Port()]++
			mu.Unlock()
		}
		return to.Addr() != his || from.Addr() != home
	})
	for began := time.Now(); time.Since(began) < 17*time.Second; {
		door := s.door(p.phone, nil)
		time.Sleep(2500 * time.Millisecond)
		door.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	t.Logf("%d ports are asked in 17 s", len(ports))
	// A door that goes takes along what is left of its turn.
	if n := len(ports); n < 500 || n > 1400 {
		t.Errorf("%d ports are asked, and one turn has 1200", n)
	}
}

// Nobody goes on after the end of a pass, and with the next one it goes on from there.
func TestAPassHasAnEnd(t *testing.T) {
	_, s, p := pair(t, 50, 0, 0, 0)
	const good = 8 * time.Second
	first := time.Now().Truncate(time.Second).Add(good)
	var renewed atomic.Bool
	door := s.door(p.phone, func(p *direct.Pass) {
		if p.Expires = p.Issued.Add(good); !renewed.Load() {
			p.Issued, p.Expires = first.Add(-good), first
		}
	})
	c := s.askAt(door, desk, "echo")
	defer func() { _ = c.Close() }()
	if !answers(c, 3*time.Second) {
		t.Fatal("no answer")
	}
	last := time.Now()
	for answers(c, 500*time.Millisecond) {
		last = time.Now()
	}
	if after := last.Sub(first); after > 2*time.Second || after < -time.Second {
		t.Errorf("the last answer came %v after the end of the pass", after)
	}
	renewed.Store(true)
	began := time.Now()
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		next, err := door.net.DialContext(ctx, "tcp", desk)
		cancel()
		if err == nil {
			_ = next.Close()
			break
		}
		if time.Since(began) > 20*time.Second {
			t.Fatalf("it does not come back: %+v", door.Status())
		}
	}
	t.Logf("in again with the next pass %v after the end of the first", round(time.Since(first)))
}

// Our server is away for nine minutes: who is there stays there, for a pass is good for ten.
func TestNineMinutesWithoutOurServer(t *testing.T) {
	if os.Getenv("LONG") == "" {
		t.Skip("LONG is not set")
	}
	w := newWorld()
	t.Cleanup(func() { close(w.ended) })
	up, down := line(between/2, 50, 0)
	s := setUpAlone(t, w, homes[1].make(w, up, down), toServer, 15*time.Minute)
	phone := func() *phone {
		up, down := line(between/2, 50, 0)
		return newPhone(devices[0].make(w, up, down))
	}
	door, own := s.door(phone(), nil), s.device(phone())
	a, b := s.askAt(door, desk, "echo"), s.ask(own, "echo")
	s.toDevice.away(true)
	s.toHome.away(true)
	for began := time.Now(); time.Since(began) < 9*time.Minute; time.Sleep(5 * time.Second) {
		if !answers(a, 3*time.Second) || !answers(b, 3*time.Second) {
			t.Fatalf("over after %v: %+v %+v", round(time.Since(began)), door.Status(), own.Status())
		}
	}
	s.getAt(door, desk, 3_000_000, nil)
	s.get(own, 3_000_000, nil)
}
