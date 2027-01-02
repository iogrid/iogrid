package way

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"

	"github.com/iogrid/iogrid/vpn/inside"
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
	binary.BigEndian.PutUint16(p[10:], addUp(0, p))
	if protocol == tcp {
		binary.BigEndian.PutUint16(body[16:], addUp(uint32(tcp+len(body)), append(p[12:20:20], body...)))
	}
	return append(p, body...)
}

// addUp makes the checksum of IP and of TCP.
func addUp(sum uint32, b []byte) uint16 {
	for i := 0; i < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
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
		"a beginning that answers and ends":        {nil, packet(tcp, home+":50000", guest+":445", 2|4|16), false},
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

// A home tries every kind of packet at a port where something listens and at one where nothing does, and must not see
// which is which.
func TestAHomeDoesNotLearnWhichPortsAreOpen(t *testing.T) {
	const room = 16
	computer, err := inside.New(Device, Home, 1280)
	if err != nil {
		t.Fatal(err)
	}
	l, err := computer.Listen(445)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = computer.Close(); _ = l.Close() }()
	guarded := onlyAnswers(computer)
	out := make(chan []byte, 2048)
	go func() {
		into, sizes := [][]byte{make([]byte, room+1500)}, []int{0}
		for {
			if _, err := guarded.Read(into, sizes, room); err != nil {
				close(out)
				return
			}
			out <- slices.Clone(into[0][room : room+sizes[0]])
		}
	}()
	for flags := range 256 {
		for _, port := range []string{"445", "446"} {
			p := packet(tcp, fmt.Sprintf("198.18.111.1:%d", 1000+flags), "198.18.111.2:"+port, byte(flags))
			if _, err := guarded.Write([][]byte{append(make([]byte, room), p...)}, room); err != nil {
				t.Fatal(err)
			}
		}
	}
	// What came back from each port: the flags and the window, for each packet by the port it came from.
	said, answers := map[uint16]map[int]string{445: {}, 446: {}}, 0
	for quiet := false; !quiet; {
		select {
		case p := <-out:
			answers++
			said[binary.BigEndian.Uint16(p[20:])][int(binary.BigEndian.Uint16(p[22:]))-1000] += fmt.Sprintf("%#x window %d ", p[33], binary.BigEndian.Uint16(p[34:]))
		case <-time.After(2 * time.Second):
			quiet = true
		}
	}
	if answers == 0 {
		t.Fatal("the computer says nothing at all, so this shows nothing")
	}
	for flags := range 256 {
		if open, closed := said[445][flags], said[446][flags]; open != closed {
			t.Errorf("flags %#x: an open port says %q, a closed one %q", flags, open, closed)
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

// theirWay brings the packets of a made-up home's WireGuard to the device and back.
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

// madeUp is our server, and a home that is one of WireGuard for Go with this network card. It answers every question, and
// is at the place from which the last one came. What the device sends to it goes through comes. No packet of WireGuard may
// come to our server.
func madeUp(t *testing.T, guest, home *ecdh.PrivateKey, theirs *tuntest.ChannelTUN, comes func(in chan<- []byte, p []byte)) *httptest.Server {
	secret := make([]byte, 32)
	there, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = there.Close() })
	seals, err := newKeys(true, home.Bytes(), guest.PublicKey().Bytes(), secret)
	if err != nil {
		t.Fatal(err)
	}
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
		here := seals.seal(words{kind: kindHere, since: 1, number: 1, addresses: []netip.AddrPort{there.LocalAddr().(*net.UDPAddr).AddrPort()}}, 0)
		_ = ws.Write(r.Context(), websocket.MessageBinary, append(binary.BigEndian.AppendUint16([]byte{0, 0, 0, 7}, uint16(len(here))), here...))
		var devices atomic.Pointer[netip.AddrPort]
		o := &theirWay{in: make(chan []byte, 100), out: func(p []byte) {
			if to := devices.Load(); to != nil {
				_, _ = there.WriteToUDPAddrPort(p, *to)
			}
		}}
		go func() {
			b := make([]byte, 2048)
			for {
				n, from, err := there.ReadFromUDPAddrPort(b)
				if err != nil {
					return
				}
				if isWireGuard(b[:n]) {
					comes(o.in, slices.Clone(b[:n]))
				} else if w, ok := seals.open(b[:n]); ok && w.kind == kindAsk {
					devices.Store(&from)
					_, _ = there.WriteToUDPAddrPort(seals.seal(words{kind: kindYes, question: w.question, seen: from}, 0), from)
				}
			}
		}()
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
				if !isSealed(rest[2 : 2+size]) {
					t.Error("our server gets a packet of the tunnel")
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
// arrives at the device.
func TestAChangedHomeDoesNotReachTheDevice(t *testing.T) {
	guest, home := newKey(t), newKey(t)
	theirs := tuntest.NewChannelTUN()
	srv := madeUp(t, guest, home, theirs, func(in chan<- []byte, p []byte) { in <- p })
	defer srv.Close()
	ours := tuntest.NewChannelTUN()
	tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(guest.Bytes()), HomeID: "h"}, ours.TUN())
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
		t.Errorf("a packet of %d to port %d of %v arrives at the device", p[9], binary.BigEndian.Uint16(p[22:]), p[16:20])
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
	tunnel, err := Start(Config{Server: srv.URL, Credential: "x", Key: [32]byte(guest.Bytes()), HomeID: "h"}, ours.TUN())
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
