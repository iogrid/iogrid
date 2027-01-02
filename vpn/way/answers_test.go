package way

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

// packet makes one of IPv4. of TCP: the last byte of rest are its flags.
func packet(protocol byte, from, to string, rest ...byte) []byte {
	a, b := netip.MustParseAddrPort(from), netip.MustParseAddrPort(to)
	body := make([]byte, 8, 64)
	binary.BigEndian.PutUint16(body, a.Port())
	binary.BigEndian.PutUint16(body[2:], b.Port())
	switch protocol {
	case tcp:
		body = append(body, 0, 0, 0, 0, 0x50, rest[0], 0xff, 0xff, 0, 0, 0, 0)
	case udp:
		binary.BigEndian.PutUint16(body[4:], uint16(8+len(rest)))
		body = append(body, rest...)
	case icmp:
		body = append([]byte{rest[0], rest[1], 0, 0, rest[2], rest[3], 0, 0}, rest[4:]...)
	}
	p := make([]byte, 20, 20+len(body))
	p[0], p[8], p[9] = 0x45, 64, protocol
	binary.BigEndian.PutUint16(p[2:], uint16(20+len(body)))
	copy(p[12:], a.Addr().AsSlice())
	copy(p[16:], b.Addr().AsSlice())
	sum := uint32(0)
	for i := 0; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(p[i:]))
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	binary.BigEndian.PutUint16(p[10:], ^uint16(sum))
	return append(p, body...)
}

// piece makes of a whole packet one with these flags and this place in a larger one.
func piece(p []byte, at uint16) []byte {
	p = slices.Clone(p)
	binary.BigEndian.PutUint16(p[6:], at)
	return p
}

func TestOnlyAnswersComeIn(t *testing.T) {
	const (
		guest = "198.18.111.2"
		home  = "198.18.111.1"
		site  = "203.0.113.7"
		more  = 0x2000
	)
	question := packet(udp, guest+":40000", site+":443")
	for what, c := range map[string]struct {
		out, in []byte
		comes   bool
	}{
		"a connection that begins":                 {nil, packet(tcp, home+":50000", guest+":445", 2), false},
		"one that begins with more flags":          {nil, packet(tcp, home+":50000", guest+":445", 2|8|32|64|128), false},
		"a beginning that also ends":               {nil, packet(tcp, home+":50000", guest+":445", 2|4), false},
		"a packet of TCP without any flag":         {nil, packet(tcp, home+":50000", guest+":445", 0), false},
		"the answer to a beginning":                {nil, packet(tcp, site+":443", guest+":50000", 2|16), true},
		"data":                                     {nil, packet(tcp, site+":443", guest+":50000", 8|16), true},
		"a connection that was refused":            {nil, packet(tcp, site+":443", guest+":50000", 4|16), true},
		"one that has ended":                       {nil, packet(tcp, site+":443", guest+":50000", 4), true},
		"the first piece of a beginning":           {nil, piece(packet(tcp, home+":50000", guest+":445", 16), more), false},
		"a second piece that could change it":      {nil, piece(packet(tcp, home+":50000", guest+":445", 16), 1), false},
		"a connection to another address of it":    {nil, packet(tcp, home+":50000", "10.0.0.7:22", 16), false},
		"a datagram that nobody asked for":         {nil, packet(udp, home+":50000", guest+":5353"), false},
		"an answer":                                {question, packet(udp, site+":443", guest+":40000", 1), true},
		"the first piece of one":                   {question, piece(packet(udp, site+":443", guest+":40000", 1), more), true},
		"its second piece":                         {question, piece(packet(udp, site+":443", guest+":40000", 1), 1), true},
		"the first piece of one nobody asked for":  {nil, piece(packet(udp, site+":443", guest+":40000", 1), more), false},
		"one from another port":                    {question, packet(udp, site+":444", guest+":40000"), false},
		"one from another address":                 {question, packet(udp, home+":443", guest+":40000"), false},
		"one to another port":                      {question, packet(udp, site+":443", guest+":40001"), false},
		"one to another address of it":             {question, packet(udp, site+":443", "10.0.0.7:40000"), false},
		"a datagram from its other address":        {packet(udp, "10.0.0.7:40000", site+":443"), packet(udp, site+":443", guest+":40000"), false},
		"a ping":                                   {nil, packet(icmp, home+":0", guest+":0", 8, 0, 0, 7), false},
		"the answer to one":                        {packet(icmp, guest+":0", home+":0", 8, 0, 0, 7), packet(icmp, home+":0", guest+":0", 0, 0, 0, 7), true},
		"an answer to none":                        {packet(icmp, guest+":0", home+":0", 8, 0, 0, 7), packet(icmp, home+":0", guest+":0", 0, 0, 0, 8), false},
		"nobody lets a datagram there":             {question, packet(icmp, site+":0", guest+":0", append([]byte{3, 13, 0, 0}, question...)...), true},
		"the same of one that was never sent":      {nil, packet(icmp, site+":0", guest+":0", append([]byte{3, 13, 0, 0}, question...)...), false},
		"go by another way":                        {question, packet(icmp, site+":0", guest+":0", append([]byte{5, 1, 0, 0}, question...)...), false},
		"another protocol":                         {nil, packet(47, home+":0", guest+":0"), false},
		"IPv6":                                     {nil, append([]byte{0x60}, make([]byte, 59)...), false},
		"half a header":                            {nil, packet(tcp, home+":50000", guest+":445", 16)[:30], false},
		"a header with options":                    {nil, append([]byte{0x46}, packet(tcp, home+":50000", guest+":445", 16)[1:]...), false},
		"nothing":                                  {nil, nil, false},
		"a way that is longer than what was there": {nil, packet(icmp, site+":0", guest+":0", 3, 13, 0, 0), false},
	} {
		a := onlyAnswers(nil)
		if q, ok := isAsking(c.out); ok {
			a.goesOut(q)
		}
		if got := a.mayComeIn(c.in); got != c.comes {
			t.Errorf("%s: %v", what, got)
		}
	}
}

func TestADatagramIsAnsweredForMinutesOnly(t *testing.T) {
	now := time.Now()
	a := onlyAnswers(nil)
	a.turned, a.now = now, func() time.Time { return now }
	asks := func(own uint16) asking { return asking{own: own, far: 443, to: [4]byte{203, 0, 113, 7}} }
	a.goesOut(asks(1))
	now = now.Add(remembers - time.Second)
	a.goesOut(asks(2))
	now = now.Add(remembers - time.Second)
	if !a.wasAsked(asks(1)) || !a.wasAsked(asks(2)) {
		t.Error("it is forgotten too soon")
	}
	a.goesOut(asks(2)) // somebody who goes on is heard
	now = now.Add(remembers)
	if a.wasAsked(asks(1)) || !a.wasAsked(asks(2)) {
		t.Error("the old one is there, or the new one is not")
	}
	now = now.Add(2 * remembers)
	if a.wasAsked(asks(2)) {
		t.Error("nobody has said anything for long")
	}
	for n := range 3 * mostAsked {
		a.goesOut(asking{own: uint16(n), far: uint16(n >> 16), to: [4]byte{203, 0, 113, 8}})
		if len(a.asked)+len(a.before) > 2*mostAsked {
			t.Fatal("it keeps more and more")
		}
	}
}

// theirWay brings the packets of a made-up home's WireGuard to the line and back.
type theirWay struct {
	out  func([]byte)
	in   chan []byte
	over chan struct{}
}

func (o *theirWay) Open(uint16) ([]conn.ReceiveFunc, uint16, error) {
	o.over = make(chan struct{})
	over := o.over
	return []conn.ReceiveFunc{func(b [][]byte, sizes []int, ends []conn.Endpoint) (int, error) {
		select {
		case p := <-o.in:
			sizes[0], ends[0] = copy(b[0], p), homeEnd{}
			return 1, nil
		case <-over:
			return 0, net.ErrClosed
		}
	}}, 1, nil
}

func (o *theirWay) Close() error {
	if o.over != nil {
		close(o.over)
		o.over = nil
	}
	return nil
}

func (o *theirWay) Send(all [][]byte, _ conn.Endpoint) error {
	for _, p := range all {
		o.out(p)
	}
	return nil
}

func (o *theirWay) SetMark(uint32) error                        { return nil }
func (o *theirWay) ParseEndpoint(string) (conn.Endpoint, error) { return homeEnd{}, nil }
func (o *theirWay) BatchSize() int                              { return 1 }

// madeUp is our server, and a home behind it that is one of WireGuard for Go with this network card. What the device sends
// to it goes through comes.
func madeUp(t *testing.T, guest, home *ecdh.PrivateKey, theirs *tuntest.ChannelTUN, comes func(in chan<- []byte, p []byte)) *httptest.Server {
	secret := make([]byte, 32)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			return
		}
		say := func(v any) {
			b, _ := json.Marshal(v)
			_ = ws.Write(r.Context(), websocket.MessageText, b)
		}
		say(map[string]any{"t": "welcome", "homes": []map[string]any{{"id": "h", "line": 1}}})
		say(map[string]any{"t": "meet", "conn": 7, "home": "h", "key": home.PublicKey().Bytes(), "psk": secret})
		o := &theirWay{in: make(chan []byte, 100), out: func(p []byte) {
			_ = ws.Write(r.Context(), websocket.MessageBinary, append(binary.BigEndian.AppendUint16([]byte{0, 0, 0, 7}, uint16(len(p))), p...))
		}}
		d := device.NewDevice(theirs.TUN(), o, device.NewLogger(device.LogLevelError, "home "))
		defer d.Close()
		if err := d.IpcSet("private_key=" + hex.EncodeToString(home.Bytes()) + "\npublic_key=" + hex.EncodeToString(guest.PublicKey().Bytes()) +
			"\npreshared_key=" + hex.EncodeToString(secret) + "\nendpoint=x\nallowed_ip=0.0.0.0/0\n"); err != nil {
			t.Error(err)
		}
		_ = d.Up()
		for {
			kind, message, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			if kind != websocket.MessageBinary || len(message) < 4 {
				continue
			}
			for rest := message[4:]; len(rest) > 2; {
				size := int(binary.BigEndian.Uint16(rest))
				if isWireGuard(rest[2 : 2+size]) {
					comes(o.in, slices.Clone(rest[2:2+size]))
				}
				rest = rest[2+size:]
			}
		}
	}))
}

func newKey(t *testing.T) *ecdh.PrivateKey {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// A home whose owner has changed the program sends what it likes through a tunnel that stands. Nothing that it begins
// arrives at the device, also where that hides from nobody.
func TestAChangedHomeDoesNotReachTheDevice(t *testing.T) {
	for _, hides := range []bool{true, false} {
		guest, home := newKey(t), newKey(t)
		theirs := tuntest.NewChannelTUN()
		srv := madeUp(t, guest, home, theirs, func(in chan<- []byte, p []byte) { in <- p })
		defer srv.Close()
		ours := tuntest.NewChannelTUN()
		tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(guest.Bytes()), HomeID: "h", Hide: hides}, ours.TUN())
		if err != nil {
			t.Fatal(err)
		}
		defer tunnel.Close()
		within := func(what string, c <-chan []byte) []byte {
			t.Helper()
			select {
			case p := <-c:
				return p
			case <-time.After(20 * time.Second):
				t.Fatalf("%s does not arrive: %+v", what, tunnel.Status())
			}
			return nil
		}
		select {
		case <-tunnel.Ready():
		case <-time.After(20 * time.Second):
			t.Fatal("no way to the made-up home", tunnel.Status())
		}
		ours.Outbound <- packet(udp, "198.18.111.2:40000", "203.0.113.7:443", 1)
		within("a question", theirs.Inbound)
		for _, p := range [][]byte{
			packet(tcp, "198.18.111.1:50000", "198.18.111.2:445", 2),
			packet(tcp, "192.168.178.20:50000", "198.18.111.2:22", 2),
			packet(udp, "192.168.178.20:50000", "198.18.111.2:5353", 1),
			packet(tcp, "192.168.178.20:50000", "10.0.0.7:22", 2),
			packet(icmp, "198.18.111.1:0", "198.18.111.2:0", 8, 0, 0, 7),
		} {
			theirs.Outbound <- p
		}
		answer := packet(udp, "203.0.113.7:443", "198.18.111.2:40000", 2)
		theirs.Outbound <- answer // behind all others
		for p := within("the answer", ours.Inbound); !slices.Equal(p, answer); p = within("the answer", ours.Inbound) {
			t.Errorf("hides %v: a packet of %d to port %d of %v arrives at the device", hides, p[9], binary.BigEndian.Uint16(p[22:]), p[16:20])
		}
	}
}

// Something comes for the device while it begins, so the home begins too, and the two cross on the way. The way is open right
// after that, and not only when WireGuard begins anew.
func TestBothBegin(t *testing.T) {
	guest, home := newKey(t), newKey(t)
	ours, theirs := tuntest.NewChannelTUN(), tuntest.NewChannelTUN()
	onTheWay := 30 * time.Millisecond
	isFirst := true
	srv := madeUp(t, guest, home, theirs, func(in chan<- []byte, p []byte) {
		takes := 2 * onTheWay
		if isFirst {
			isFirst, takes = false, onTheWay
			theirs.Outbound <- packet(udp, "203.0.113.7:443", "198.18.111.2:40000", 1)
		}
		time.AfterFunc(takes, func() { in <- p })
	})
	defer srv.Close()
	tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(guest.Bytes()), HomeID: "h", Hide: true}, ours.TUN())
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	soon := time.After(3 * time.Second) // WireGuard would ask again after 5
	select {
	case <-tunnel.Ready():
	case <-soon:
		t.Fatal("no way to the home", tunnel.Status())
	}
	ours.Outbound <- packet(udp, "198.18.111.2:40000", "203.0.113.7:443", 1)
	select {
	case <-theirs.Inbound:
	case <-soon:
		t.Error("nothing arrives at the home")
	}
}
