package way

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

// counted are sockets that count what is asked of them.
type counted struct {
	conn.Bind
	opened *atomic.Int64
}

func (c counted) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	c.opened.Add(1)
	return c.Bind.Open(port)
}

// A line that hangs without a word is left soon when something wants to go through it, and one where nobody says anything
// stays.
func TestALineThatHangsIsLeftSoon(t *testing.T) {
	var lines, hangs atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lines.Add(1) // before it answers: the test counts as soon as the line is up
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		for hangs.Load() == 0 || lines.Load() > 1 {
			limited, stop := context.WithTimeout(r.Context(), time.Minute)
			_, _, err := ws.Read(limited) // it answers a ping, too
			stop()
			if err != nil {
				return
			}
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	up := make(chan struct{}, 10)
	l := newLine(srv.URL, func() string { return "x" }, "h", true, ourClient(nil), events{up: func() { up <- struct{}{} }, down: func(error) {}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = l.keep(ctx) }()
	<-up
	sends := func(during time.Duration) {
		for began := time.Now(); time.Since(began) < during && lines.Load() == 1; time.Sleep(20 * time.Millisecond) {
			l.put(7, [][]byte{make([]byte, 1000)})
		}
	}
	if sends(doubts + answers + 2*time.Second); lines.Load() != 1 {
		t.Fatal("a line whose other end is there was left")
	}
	hangs.Store(1)
	began := time.Now()
	sends(200 * time.Millisecond) // nothing goes after that, as when somebody only fetches something
	for lines.Load() == 1 && time.Since(began) < time.Minute {
		time.Sleep(50 * time.Millisecond)
	}
	if d := time.Since(began); lines.Load() != 2 || d > doubts+answers+3*time.Second {
		t.Errorf("a line that hangs was left after %v, line %d", d, lines.Load())
	}
}

// A phone finds our server while it cannot ask for a name, and a wrong address does not stop it.
func TestOurServerIsFoundByItsAddress(t *testing.T) {
	var asked atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asked.Store(r.Host) }))
	defer srv.Close()
	here := netip.MustParseAddr("127.0.0.1")
	for what, c := range map[string]struct {
		host string
		at   []netip.Addr
	}{
		"by its address":              {"nobody-knows-it.invalid", []netip.Addr{here}},
		"by the second of two":        {"nobody-knows-it.invalid", []netip.Addr{netip.MustParseAddr("127.0.0.99"), here}},
		"by its name when none is it": {"localhost", []netip.Addr{netip.MustParseAddr("127.0.0.99")}},
	} {
		host := strings.Replace(srv.Listener.Addr().String(), "127.0.0.1", c.host, 1)
		answer, err := ourClient(c.at).Get("http://" + host)
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		_ = answer.Body.Close()
		if asked.Load() != host {
			t.Errorf("%s: it was asked for %v", what, asked.Load())
		}
	}
}

// Somebody who hides opens nothing, asks nobody and tells no address, whatever our server and the home say to him.
func TestWhoHidesTellsNobodyWhereHeIs(t *testing.T) {
	for _, hides := range []bool{true, false} {
		there, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = there.Close() }()
		var came, opened, told atomic.Int64
		go func() {
			b := make([]byte, 2048)
			for {
				if _, _, err := there.ReadFrom(b); err != nil {
					return
				}
				came.Add(1)
			}
		}()
		key := func() *ecdh.PrivateKey {
			k, err := ecdh.X25519().GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			return k
		}
		device, home, secret := key(), key(), make([]byte, 32)
		keys, err := newKeys(true, home.Bytes(), device.PublicKey().Bytes(), secret)
		if err != nil {
			t.Fatal(err)
		}
		first := make(chan said, 10)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
			if err != nil {
				return
			}
			say := func(v any) {
				b, _ := json.Marshal(v)
				_ = ws.Write(r.Context(), websocket.MessageText, b)
			}
			at := there.LocalAddr().String()
			say(map[string]any{"t": "welcome", "stun": []string{at}, "homes": []map[string]any{{"id": "h", "line": 1}}})
			say(map[string]any{"t": "meet", "conn": 7, "home": "h", "key": home.PublicKey().Bytes(), "psk": secret})
			here := keys.seal(words{kind: kindHere, since: 1, number: 1, addresses: []netip.AddrPort{netip.MustParseAddrPort(at)}}, 0)
			_ = ws.Write(r.Context(), websocket.MessageBinary, append(binary.BigEndian.AppendUint16([]byte{0, 0, 0, 7}, uint16(len(here))), here...))
			for {
				kind, message, err := ws.Read(r.Context())
				if err != nil {
					return
				}
				if kind == websocket.MessageText {
					var w said
					_ = json.Unmarshal(message, &w)
					first <- w
					continue
				}
				for rest := message[4:]; len(rest) > 2; {
					size := int(binary.BigEndian.Uint16(rest))
					if w, ok := keys.open(rest[2 : 2+size]); ok && (w.kind == kindHere || w.kind == kindAsk) {
						told.Add(1)
					}
					rest = rest[2+size:]
				}
			}
		}))
		defer srv.Close()
		tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(device.Bytes()), HomeID: "h", Hide: hides,
			Sockets: counted{conn.NewDefaultBind(), &opened}}, tuntest.NewChannelTUN().TUN())
		if err != nil {
			t.Fatal(err)
		}
		defer tunnel.Close()
		if w := <-first; w.T != "device" || w.Hide != hides {
			t.Errorf("the first words: %+v", w)
		}
		time.Sleep(500 * time.Millisecond)
		tunnel.Moved()
		time.Sleep(1500 * time.Millisecond)
		for what, n := range map[string]int64{"sockets": opened.Load(), "packets beside our server": came.Load(), "addresses told": told.Load()} {
			if (n == 0) != hides {
				t.Errorf("hides %v: %d %s", hides, n, what)
			}
		}
	}
}
