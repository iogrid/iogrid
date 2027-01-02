package way

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

// Between two networks without a way the device says so, and our server does not get one packet of the tunnel, also not
// when somebody wants to send something.
func TestWithoutAWayItSaysSoAndSendsNothing(t *testing.T) {
	guest, home := newKey(t), newKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		for _, v := range []map[string]any{
			{"t": "welcome", "homes": []map[string]any{{"id": "h", "line": 1}}},
			{"t": "meet", "conn": 7, "home": "h", "key": home.PublicKey().Bytes(), "psk": make([]byte, 32)},
		} {
			b, _ := json.Marshal(v)
			_ = ws.Write(r.Context(), websocket.MessageText, b)
		}
		for {
			kind, message, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			if kind != websocket.MessageBinary {
				continue
			}
			for rest := message[4:]; len(rest) > 2; {
				size := int(binary.BigEndian.Uint16(rest))
				if !isSealed(rest[2 : 2+size]) {
					t.Error("our server gets a packet of the tunnel")
				}
				rest = rest[2+size:]
			}
		}
	}))
	defer srv.Close()
	ours := tuntest.NewChannelTUN()
	began := time.Now()
	tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(guest.Bytes()), HomeID: "h"}, ours.TUN())
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	ours.Outbound <- packet(udp, "198.18.111.2:40000", "203.0.113.7:443", 1)
	for tunnel.Status().Problem != noWay {
		if time.Since(began) > 2*patience {
			t.Fatalf("after %v it says %+v", time.Since(began), tunnel.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if took := time.Since(began); took < patience {
		t.Errorf("it gives up after %v", took)
	}
	tunnel.Moved()
	if s := tunnel.Status(); s.Problem != "" {
		t.Errorf("in another network it has not looked yet, and says %+v", s)
	}
}

// A pass is asked for at each line and never given up; only the computer that it is for is taken.
func TestAPassIsNewForEachLine(t *testing.T) {
	guest, home, other := newKey(t), newKey(t), newKey(t)
	shown := make(chan string, 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		is := r.Header.Get("Authorization")
		shown <- is
		if is != "Bearer 3" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		b, _ := json.Marshal(map[string]any{"t": "meet", "conn": 7, "home": "h", "key": other.PublicKey().Bytes(), "psk": make([]byte, 32)})
		_ = ws.Write(r.Context(), websocket.MessageText, b)
		for err == nil {
			_, _, err = ws.Read(r.Context())
		}
	}))
	defer srv.Close()
	number := 0
	problems := make(chan string, 100)
	tunnel, err := Start(Config{Server: srv.URL, Key: [32]byte(guest.Bytes()), Computer: [32]byte(home.PublicKey().Bytes()),
		Pass:    func() string { number++; return string(rune('0' + number)) },
		Changed: func(s Status) { problems <- s.Problem }}, tuntest.NewChannelTUN().TUN())
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	var said []string
	for !slices.Contains(said, "other_key") {
		select {
		case p := <-problems:
			said = append(said, p)
		case <-time.After(20 * time.Second):
			t.Fatalf("it says %q", said)
		}
	}
	if !slices.Contains(said, "pass") || len(shown) != 3 {
		t.Errorf("it says %q after %d lines", said, len(shown))
	}
}
