package way

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

func TestWhichOfTheComputers(t *testing.T) {
	for what, c := range map[string]struct {
		any               bool
		named, taken, cur string
		there             []string
		want              string
	}{
		"the only one": {there: []string{"b"}, want: "b"},
		"none of two":  {there: []string{"b", "a"}},
		"the one of the settings, also when away": {named: "c", there: []string{"b"}, want: "c"},
		"any: the first":                   {any: true, there: []string{"b", "a"}, want: "a"},
		"any: the one of the settings":     {any: true, named: "b", there: []string{"b", "a"}, want: "b"},
		"any: another one when it is away": {any: true, named: "c", there: []string{"b"}, want: "b"},
		"any: the one it came to before":   {any: true, named: "a", taken: "b", there: []string{"b", "a"}, want: "b"},
		"any: nobody is there":             {any: true, named: "a", taken: "b"},
		"any: a tunnel that stands stays":  {any: true, taken: "b", cur: "c", there: []string{"b", "a"}, want: "c"},
	} {
		tunnel := &Tunnel{cfg: Config{HomeID: c.named, Any: c.any}, taken: c.taken, homes: map[string]uint32{}}
		for i, id := range c.there {
			tunnel.homes[id] = uint32(i + 1)
		}
		if c.cur != "" {
			tunnel.cur = &intro{home: c.cur}
		}
		if got := tunnel.homeID(); got != c.want {
			t.Errorf("%s: %q, not %q", what, got, c.want)
		}
	}
}

// Somebody with two computers at home names none. The phone asks for one by itself, for the same one with the first words
// of the next line, and for the other one when that is not there.
func TestOneOfSeveralIsAskedFor(t *testing.T) {
	homes := make(chan []map[string]any, 10)
	wishes, ends := make(chan string, 10), make(chan struct{}, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		go func() {
			b, _ := json.Marshal(map[string]any{"t": "welcome", "homes": <-homes})
			_ = ws.Write(r.Context(), websocket.MessageText, b)
			<-ends
			_ = ws.CloseNow()
		}()
		for {
			_, message, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var w said
			if json.Unmarshal(message, &w); w.T == "connect" {
				wishes <- w.Home
			}
		}
	}))
	defer srv.Close()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(key.Bytes()), Any: true}, tuntest.NewChannelTUN().TUN())
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	asksFor := func(want ...string) {
		t.Helper()
		for _, one := range want {
			select {
			case got := <-wishes:
				if got != one {
					t.Fatalf("it asked for %q, not for %q", got, one)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("it did not ask for %q", one)
			}
		}
	}
	both := []map[string]any{{"id": "b", "line": 1}, {"id": "a", "line": 2}}
	homes <- both
	asksFor("", "a")
	ends <- struct{}{}
	homes <- both
	asksFor("a")
	ends <- struct{}{}
	homes <- both[:1]
	asksFor("a", "b")
	select {
	case more := <-wishes:
		t.Errorf("it asked once more, for %q", more)
	case <-time.After(300 * time.Millisecond):
	}
}

// A phone that cannot ask for a name before the tunnel stands finds out later whom to ask for its address.
func TestNamesAreLookedUpAgain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		b, _ := json.Marshal(map[string]any{"t": "welcome", "stun": []string{"stun.example:3478"}})
		_ = ws.Write(r.Context(), websocket.MessageText, b)
		for err == nil {
			_, _, err = ws.Read(r.Context())
		}
	}))
	defer srv.Close()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan string, 10)
	tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(key.Bytes()),
		LookUp: func(_ context.Context, host string) ([]netip.Addr, error) {
			asked <- host
			if len(asked) < 2 {
				return nil, errors.New("nobody to ask")
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}, tuntest.NewChannelTUN().TUN())
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	for began := time.Now(); time.Since(began) < 20*time.Second; time.Sleep(50 * time.Millisecond) {
		tunnel.mu.Lock()
		n := len(tunnel.stun.servers)
		tunnel.mu.Unlock()
		if n == 1 {
			if host := <-asked; host != "stun.example" {
				t.Errorf("it asked for %s", host)
			}
			return
		}
	}
	t.Error("the names were never found")
}
