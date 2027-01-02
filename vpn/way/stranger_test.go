package way

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

// counts writes down what goes where, and sends nothing.
type counts struct {
	mu   sync.Mutex
	over chan struct{}
	to   map[netip.AddrPort]int
}

func (c *counts) Open(uint16) ([]conn.ReceiveFunc, uint16, error) {
	over := make(chan struct{})
	c.over = over
	return []conn.ReceiveFunc{func([][]byte, []int, []conn.Endpoint) (int, error) { <-over; return 0, net.ErrClosed }}, 40001, nil
}

func (c *counts) Close() error {
	if c.over != nil {
		close(c.over)
		c.over = nil
	}
	return nil
}

func (c *counts) Send(all [][]byte, ep conn.Endpoint) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.to[netip.MustParseAddrPort(ep.DstToString())] += len(all)
	return nil
}

func (c *counts) SetMark(uint32) error { return nil }
func (c *counts) ParseEndpoint(s string) (conn.Endpoint, error) {
	a, err := netip.ParseAddrPort(s)
	return &conn.StdNetEndpoint{AddrPort: a}, err
}
func (c *counts) BatchSize() int { return 1 }

// aims: a computer whose owner has changed the program names addresses, and says that many sockets of its are open. It gives
// back where the device then sent how many packets, and the addresses that the device has named.
func aims(t *testing.T, change func(*Config), speaksFrom string, named ...netip.AddrPort) (map[netip.AddrPort]int, []netip.AddrPort) {
	device, home, secret := newKey(t), newKey(t), make([]byte, 32)
	seals, err := newKeys(true, home.Bytes(), device.PublicKey().Bytes(), secret)
	if err != nil {
		t.Fatal(err)
	}
	said := make(chan []netip.AddrPort, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		for _, v := range []map[string]any{
			{"t": "welcome", "homes": []map[string]any{{"id": "h", "line": 1}}},
			{"t": "meet", "conn": 7, "home": "h", "key": home.PublicKey().Bytes(), "psk": secret, "at": speaksFrom},
		} {
			b, _ := json.Marshal(v)
			_ = ws.Write(r.Context(), websocket.MessageText, b)
		}
		go func() {
			for n := range uint32(5) {
				m := seals.seal(words{kind: kindHere, since: 1, number: n + 1, hard: true, many: true, addresses: named}, 0)
				_ = ws.Write(r.Context(), websocket.MessageBinary, append(binary.BigEndian.AppendUint16([]byte{0, 0, 0, 7}, uint16(len(m))), m...))
				time.Sleep(200 * time.Millisecond)
			}
		}()
		for err == nil {
			var b []byte
			if _, b, err = ws.Read(r.Context()); len(b) > 6 {
				if w, ok := seals.open(b[6:]); ok && w.kind == kindHere {
					said <- w.addresses
				}
			}
		}
	}))
	defer srv.Close()
	c := &counts{to: map[netip.AddrPort]int{}}
	cfg := Config{Server: srv.URL, Key: [32]byte(device.Bytes()), Computer: [32]byte(home.PublicKey().Bytes()), Sockets: c,
		Addresses: func() []netip.Addr {
			return []netip.Addr{netip.MustParseAddr("192.168.7.5"), netip.MustParseAddr("fd00::5"), netip.MustParseAddr("2001:db8:7::5"), netip.MustParseAddr("2001:db8:7::6")}
		},
		LeavesFrom: func(to netip.AddrPort) netip.Addr {
			if to.Addr().Is4() {
				return netip.MustParseAddr("192.168.7.5")
			}
			return netip.MustParseAddr("2001:db8:7::6")
		}}
	change(&cfg)
	tunnel, err := Start(cfg, tuntest.NewChannelTUN().TUN())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second)
	tunnel.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case at := <-said:
		return c.to, at
	default:
		return c.to, nil
	}
}

func aPass(body string) func() string {
	return func() string { return "e30." + base64.RawURLEncoding.EncodeToString([]byte(body)) + ".c2ln" }
}

// A computer that belongs to somebody else says where it is, and that can be anybody's address.
func TestSomebodyElsesComputerDoesNotAimADevice(t *testing.T) {
	his, third := at("203.0.113.9:400"), at("198.51.100.66:53") // ports at which no guess asks
	inside := []netip.AddrPort{at("192.168.1.1:80"), at("10.0.0.5:22"), at("100.64.0.9:80"), at("127.0.0.1:5432"), at("169.254.169.254:80"),
		at("0.0.0.0:80"), at("224.0.0.1:5353"), at("255.255.255.255:9"), at("[::1]:80"), at("[fe80::1]:80"), at("[fd00::9]:80"), at("[ff02::1]:80"), at("[2001:db8:7::9]:80")}
	all := append(slices.Clone(inside), third, his)
	for i := range 10 {
		all = append(all, netip.AddrPortFrom(third.Addr(), uint16(100+i)))
	}
	own, guest := `{"own":true}`, func(c *Config) { c.Credential = "iogvg_x" }
	pass := func(body string) func(*Config) { return func(c *Config) { c.Pass = aPass(body) } }
	for name, one := range map[string]struct {
		change     func(*Config)
		speaksFrom string
		stranger   bool
	}{
		"a door":                        {pass(`{"own":false}`), his.Addr().String(), true},
		"a door whose pass says no own": {pass(`{}`), "", true},
		"a door with any other pass":    {func(c *Config) { c.Pass = func() string { return "x" } }, "", true},
		"a guest":                       {guest, his.Addr().String(), true},
		"a guest who hides":             {func(c *Config) { guest(c); c.Hide = true }, his.Addr().String(), true},
		"a door to one's own":           {pass(own), "", false},
		"a device to one's own":         {func(c *Config) { c.Credential = "iogvd_x" }, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			to, said := aims(t, one.change, one.speaksFrom, all...)
			guessed, places := map[netip.Addr]int{}, 0
			for a, n := range to {
				if !slices.Contains(all, a) {
					guessed[a.Addr()] += n
				} else if places++; one.stranger && slices.Contains(inside, a) {
					t.Errorf("%d packets to %v", n, a)
				}
			}
			hides := strings.HasSuffix(name, "hides")
			atHim := one.speaksFrom != "" && !hides
			if want := (map[bool]int{true: guesses})[atHim]; one.stranger && (guessed[his.Addr()] != want || guessed[third.Addr()] != 0) {
				t.Errorf("it has guessed at %v", guessed)
			}
			if want := (map[bool]int{true: mostNamed})[!hides]; one.stranger && places != want {
				t.Errorf("%d addresses are asked", places)
			}
			if !one.stranger && (to[at("192.168.1.1:80")] == 0 || guessed[third.Addr()]+guessed[his.Addr()] != guesses) {
				t.Errorf("one's own is not looked for everywhere: %v", guessed)
			}
			want := "[192.168.7.5:40001 [fd00::5]:40001 [2001:db8:7::5]:40001 [2001:db8:7::6]:40001]"
			if one.stranger {
				want = "[[2001:db8:7::6]:40001]" // what every website sees, and nothing of how it looks inside
			}
			if hides {
				want = "[]"
			}
			if fmt.Sprint(said) != want {
				t.Errorf("it says that it is at %v", said)
			}
		})
	}
}

// Whoever never answers and is introduced again each two seconds gets no new guesses by that.
func TestANewIntroductionBringsNoNewGuesses(t *testing.T) {
	his, b := at("203.0.113.9:400"), newBudget()
	now, guessed := ms, 0
	for range 10 {
		p := strangerPaths(now, his.Addr(), b)
		p.theyAreAt(now, 1, true, true, []netip.AddrPort{his})
		for _, do := range play(p, &now, 2*time.Second, func(place) time.Duration { return 0 }) {
			if do.guess {
				guessed++
			}
		}
		if b.turns.take(now) {
			t.Fatal("many sockets have the same turns")
		}
	}
	if guessed != guesses {
		t.Errorf("%d guesses in 20 s", guessed)
	}
	// His many sockets are still there when it is his turn again.
	now = b.nextTurn() - 5*time.Second
	p := strangerPaths(now, his.Addr(), b)
	p.theyAreAt(now, 1, true, true, []netip.AddrPort{his})
	if all := play(p, &now, 9*time.Second, func(place) time.Duration { return 0 }); len(all) < guesses {
		t.Errorf("%d questions when it is his turn", len(all))
	}
}

// He names other addresses each time. They are anybody's.
func TestWhatAStrangerNamesIsAskedWithinTheBudget(t *testing.T) {
	now, asked := ms, 0
	p := strangerPaths(now, netip.Addr{}, newBudget())
	for number := uint32(1); number <= 600; number++ {
		var all []netip.AddrPort
		for i := byte(1); i <= mostNamed; i++ {
			all = append(all, netip.AddrPortFrom(netip.AddrFrom4([4]byte{198, 51, 100, i}), uint16(1000+number)))
		}
		p.theyAreAt(now, number, false, false, all)
		asked += len(play(p, &now, 100*time.Millisecond, func(place) time.Duration { return 0 }))
	}
	if asked < 850 || asked > 910 {
		t.Errorf("%d questions in a minute", asked)
	}
}
