package entry

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

type key struct{ private, public string }

func newKey(t testing.TB) key {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		t.Fatal(err)
	}
	k[0], k[31] = k[0]&248, k[31]&127|64
	p, err := curve25519.X25519(k[:], curve25519.Basepoint)
	if err != nil {
		t.Fatal(err)
	}
	return key{hex.EncodeToString(k[:]), hex.EncodeToString(p)}
}

func quiet(name string) *device.Logger { return device.NewLogger(device.LogLevelError, name+" ") }

func port(t testing.TB, d interface{ IpcGet() (string, error) }) string {
	for _, line := range strings.Split(get(t, d), "\n") {
		if strings.HasPrefix(line, "listen_port=") {
			return line[len("listen_port="):]
		}
	}
	t.Fatal("no port")
	return ""
}

func get(t testing.TB, d interface{ IpcGet() (string, error) }) string {
	s, err := d.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// computer is one of the network, with one phone that it lets in.
type computer struct {
	key
	dev *device.Device
	tun *tuntest.ChannelTUN
	at  string
}

func newComputer(t testing.TB, name string, phone key, address string) *computer {
	return newComputerIn(t, conn.NewStdNetBind(), name, phone, address)
}

func newComputerIn(t testing.TB, network conn.Bind, name string, phone key, address string) *computer {
	c := &computer{key: newKey(t), tun: tuntest.NewChannelTUN()}
	c.dev = device.NewDevice(c.tun.TUN(), network, quiet(name))
	if err := c.dev.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nallowed_ip=%s/32\n", c.private, phone.public, address)); err != nil {
		t.Fatal(err)
	}
	if err := c.dev.Up(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.dev.Close)
	c.at = "127.0.0.1:" + port(t, c.dev)
	return c
}

func (c *computer) asPeer() string {
	return fmt.Sprintf("replace_peers=true\npublic_key=%s\nendpoint=%s\npersistent_keepalive_interval=0\nreplace_allowed_ips=true\nallowed_ip=0.0.0.0/0\n", c.public, c.at)
}

// echo is the internet behind an exit: it answers every packet with the same one, the ends changed.
func (c *computer) echo(t testing.TB) {
	go func() {
		for p := range c.tun.Inbound {
			q := append([]byte(nil), p...)
			copy(q[12:16], p[16:20])
			copy(q[16:20], p[12:16])
			c.tun.Outbound <- q
		}
	}()
}

// forward is what an entry does with the traffic of a customer: out of its own socket, and back. It says where to.
func (c *computer) forward(t testing.TB) (seen func() []string, socket string) {
	out, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	var mu sync.Mutex
	var to []string
	var phone []byte // address and port
	go func() {
		for p := range c.tun.Inbound {
			if len(p) < headers || sum(p[:20], 0) != 0xffff || sum(p[20:], uint32(sum(p[12:20], udp+uint32(len(p)-20)))) != 0xffff || int(binary.BigEndian.Uint16(p[2:])) != len(p) {
				t.Errorf("not a whole packet of UDP over IPv4: %x", p)
				continue
			}
			end := netip.AddrPortFrom(netip.AddrFrom4([4]byte{p[16], p[17], p[18], p[19]}), binary.BigEndian.Uint16(p[22:]))
			mu.Lock()
			to = append(to, end.String())
			phone = append(append([]byte(nil), p[12:16]...), p[20:22]...)
			mu.Unlock()
			out.WriteToUDPAddrPort(p[28:], end)
		}
	}()
	go func() {
		b := make([]byte, 2000)
		for {
			n, from, err := out.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			mu.Lock()
			end := phone
			mu.Unlock()
			// Written out by hand, not with the code that is tested.
			p := make([]byte, 28+n)
			p[0], p[8], p[9] = 0x45, 60, 17
			binary.BigEndian.PutUint16(p[2:], uint16(28+n))
			src := from.Addr().Unmap().As4()
			copy(p[12:], src[:])
			copy(p[16:], end[:4])
			binary.BigEndian.PutUint16(p[20:], from.Port())
			copy(p[22:], end[4:])
			binary.BigEndian.PutUint16(p[24:], uint16(8+n))
			copy(p[28:], b[:n])
			c.tun.Outbound <- p
		}
	}()
	return func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), to...) }, out.LocalAddr().String()
}

type phone struct {
	key
	*Device
	tun *tuntest.ChannelTUN
	got chan []byte
}

func newPhone(t testing.TB, settings func(key) string) *phone {
	return newPhoneWith(t, newKey(t), settings)
}

func newPhoneWith(t testing.TB, k key, settings func(key) string) *phone {
	p := &phone{key: k, tun: tuntest.NewChannelTUN(), got: make(chan []byte, 64)}
	go func() { // an iPhone takes what comes, whether somebody waits for it or not
		for b := range p.tun.Inbound {
			select {
			case p.got <- b:
			default:
			}
		}
	}()
	p.Device = NewDevice(p.tun.TUN(), quiet("phone"))
	t.Cleanup(p.Device.Close)
	if err := p.IpcSet(settings(k)); err != nil {
		t.Fatal(err)
	}
	if err := p.Up(); err != nil {
		t.Fatal(err)
	}
	return p
}

// page asks the internet for something of this size and waits for it.
func (p *phone) page(t testing.TB, address string, size int) error {
	t.Helper()
	ask := make([]byte, size)
	rand.Read(ask[20:])
	ask[0], ask[8], ask[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(ask[2:], uint16(size))
	a := netip.MustParseAddr(address).As4()
	copy(ask[12:], a[:])
	copy(ask[16:], []byte{1, 1, 1, 1})
	end := time.After(12 * time.Second)
	for {
		p.tun.Outbound <- ask
		again := time.After(700 * time.Millisecond)
	hear:
		select {
		case got := <-p.got:
			if bytes.Equal(got[20:], ask[20:]) {
				return nil
			}
			goto hear
		case <-again:
		case <-end:
			return fmt.Errorf("no answer")
		}
	}
}

const atEntry, atExit = "10.66.1.2", "10.66.9.7"

func TestInAtOneComputerAndOutAtAnother(t *testing.T) {
	mine, mineAtEntry := newKey(t), newKey(t)
	first, second := newComputer(t, "entry", mineAtEntry, atEntry), newComputer(t, "exit", mine, atExit)
	seen, socket := first.forward(t)
	second.echo(t)
	through := func(e *computer) string {
		return "entry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + e.asPeer()
	}
	p := newPhoneWith(t, mine, func(k key) string { return "private_key=" + k.private + "\n" + second.asPeer() + through(first) })

	// The largest packet of the tunnel gets through in one piece.
	for _, size := range []int{60, 1280} {
		if err := p.page(t, atExit, size); err != nil {
			t.Fatal(size, err)
		}
	}
	if at := endpoint(t, second.dev); at != socket {
		t.Errorf("the exit speaks to %s and not to the entry at %s", at, socket)
	}
	for _, to := range seen() {
		if to != second.at {
			t.Errorf("the entry was asked for %s", to)
		}
	}
	// No socket of the phone is open for the exit.
	to, _ := p.net.ParseEndpoint(second.at)
	if err := p.net.direct.Send([][]byte{[]byte("x")}, &conn.StdNetEndpoint{AddrPort: netip.MustParseAddrPort(second.at)}); err == nil {
		t.Error("the phone can speak to the exit itself")
	}
	if err := (&network{direct: p.net.direct}).Send([][]byte{[]byte("x")}, to); err != conn.ErrWrongEndpointType {
		t.Errorf("an end behind the entry is taken without one: %v", err)
	}

	// iOS has another network: both sockets anew, and the entry at its address of there.
	if err := p.BindUpdate(); err != nil {
		t.Fatal(err)
	}
	if err := p.IpcSet("entry_endpoint=\npublic_key=" + first.public + "\nendpoint=" + first.at + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := p.page(t, atExit, 1280); err != nil {
		t.Fatal("after a change of the network:", err)
	}
	if at := endpoint(t, second.dev); at != socket {
		t.Errorf("the exit speaks to %s", at)
	}

	// Another exit through another entry.
	third, fourth := newComputer(t, "entry 2", mineAtEntry, "10.66.3.4"), newComputer(t, "exit 2", mine, "10.66.8.8")
	_, socket = third.forward(t)
	fourth.echo(t)
	if err := p.IpcSet("private_key=" + mine.private + "\n" + fourth.asPeer() + "entry=10.66.3.4\nprivate_key=" + mineAtEntry.private + "\n" + third.asPeer()); err != nil {
		t.Fatal(err)
	}
	if err := p.page(t, "10.66.8.8", 1280); err != nil {
		t.Fatal("another exit:", err)
	}
	if at := endpoint(t, fourth.dev); at != socket {
		t.Errorf("the second exit speaks to %s and not to %s", at, socket)
	}

	// Straight on, and in at an entry again.
	if err := p.IpcSet("private_key=" + mine.private + "\n" + fourth.asPeer() + "entry=\n"); err != nil {
		t.Fatal(err)
	}
	if err := p.page(t, "10.66.8.8", 1280); err != nil {
		t.Fatal("straight on:", err)
	}
	if at := endpoint(t, fourth.dev); at != "127.0.0.1:"+port(t, p) {
		t.Errorf("straight on, but the exit speaks to %s", at)
	}
	if p.entry != nil || p.door != nil {
		t.Error("the entry is still there")
	}
	if err := p.IpcSet("private_key=" + mine.private + "\n" + second.asPeer() + through(first)); err != nil {
		t.Fatal(err)
	}
	if err := p.page(t, atExit, 1280); err != nil {
		t.Fatal("through an entry again:", err)
	}
}

func endpoint(t testing.TB, d *device.Device) string {
	for _, line := range strings.Split(get(t, d), "\n") {
		if strings.HasPrefix(line, "endpoint=") {
			return line[len("endpoint="):]
		}
	}
	return ""
}

// An exit that never answers learns nothing about the phone, also not from its first word.
func TestTheExitNeverHearsFromThePhoneItself(t *testing.T) {
	exit, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	mineAtEntry := newKey(t)
	first := newComputer(t, "entry", mineAtEntry, atEntry)
	_, socket := first.forward(t)
	settings := func(k key) string {
		return "private_key=" + k.private + "\nreplace_peers=true\npublic_key=" + newKey(t).public + "\nendpoint=" + exit.LocalAddr().String() +
			"\npersistent_keepalive_interval=1\nallowed_ip=0.0.0.0/0\nentry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + first.asPeer()
	}
	p := newPhone(t, settings)
	go func() {
		for i := 0; i < 20; i++ {
			p.BindUpdate()
			p.IpcSet(settings(p.key))
			time.Sleep(50 * time.Millisecond)
		}
	}()
	b, heard := make([]byte, 2000), 0
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		exit.SetReadDeadline(end)
		if _, from, err := exit.ReadFromUDPAddrPort(b); err == nil {
			if heard++; from.String() != socket {
				t.Fatalf("the exit hears from %s", from)
			}
		}
	}
	if heard == 0 {
		t.Error("the exit has heard nothing at all")
	}
}

func TestWhatIsNoAnswerIsLeftOut(t *testing.T) {
	d := newDoor(netip.MustParseAddr(atEntry))
	at := func(s string) conn.Endpoint { return &conn.StdNetEndpoint{AddrPort: netip.MustParseAddrPort(s)} }
	for _, word := range []string{"hello", "and", "more"} {
		if err := d.send([]byte(word), at("9.9.9.9:51820")); err != nil {
			t.Fatal(err)
		}
	}
	// Two that wait come at once, and the third for the next who asks.
	b, sizes := [][]byte{make([]byte, 2000), make([]byte, 2000)}, make([]int, 2)
	if n, err := d.Read(b, sizes, 16); err != nil || n != 2 || sizes[0] != headers+5 || string(b[1][16+headers:16+sizes[1]]) != "and" {
		t.Fatal(n, sizes, err)
	}
	good := append([]byte(nil), b[0][16:16+sizes[0]]...)
	if n, err := d.Read(b, sizes, 16); err != nil || n != 1 || string(b[0][16+headers:16+sizes[0]]) != "more" {
		t.Fatal(n, sizes, err)
	}
	turn := func(p []byte) { // the answer to it
		for i := 0; i < 4; i++ {
			p[12+i], p[16+i] = p[16+i], p[12+i]
		}
		p[20], p[21], p[22], p[23] = p[22], p[23], p[20], p[21]
	}
	turn(good)
	if x, from, ok := d.opened(good); !ok || string(x) != "hello" || from.String() != "9.9.9.9:51820" {
		t.Fatal(string(x), from, ok)
	}
	for i := 0; i < len(good); i++ {
		if _, _, ok := d.opened(good[:i]); ok {
			t.Errorf("%d bytes of it are enough", i)
		}
	}
	for _, i := range []int{0, 9, 7, 16, 19, 22, 23} { // the version, the protocol, a piece, the address, the port
		bad := append([]byte(nil), good...)
		bad[i] ^= 0x11
		if _, _, ok := d.opened(bad); ok {
			t.Errorf("wrong in byte %d and taken", i)
		}
	}
	for i := 0; i < 200000; i++ { // whatever comes, it does not break
		bad := append([]byte(nil), good...)
		var r [4]byte
		rand.Read(r[:])
		bad[int(r[0])%len(bad)], bad[int(r[1])%len(bad)] = r[2], r[3]
		d.opened(bad)
	}
	for _, end := range []string{"[2001:db8::1]:51820"} {
		if d.send([]byte("x"), at(end)) == nil {
			t.Error("sent to", end)
		}
	}
	if d.send(make([]byte, 1393), at("9.9.9.9:1")) == nil {
		t.Error("sent more than fits")
	}
	d.Close()
	d.Close()
	if d.send([]byte("x"), at("9.9.9.9:1")) == nil {
		for i := 0; i <= waiting; i++ {
			d.send([]byte("x"), at("9.9.9.9:1"))
		}
	}
}

func TestTheSettingsAreTakenApart(t *testing.T) {
	for _, c := range [][5]string{
		{"private_key=a\n", "private_key=a\n", "", "", ""},
		{"private_key=a\nentry=\n", "private_key=a\n", "entry", "", ""},
		{"private_key=a\nentry=10.0.0.1\nprivate_key=b\nx=y\n", "private_key=a\n", "entry", "10.0.0.1", "private_key=b\nx=y\n"},
		{"entry_endpoint=\npublic_key=b\n", "", "entry_endpoint", "", "public_key=b\n"},
		{"", "", "", "", ""},
	} {
		own, word, value, entry := cut(c[0])
		if own != c[1] || word != c[2] || value != c[3] || entry != c[4] {
			t.Errorf("%q: %q %q %q %q", c[0], own, word, value, entry)
		}
	}
	p := newPhone(t, func(k key) string { return "private_key=" + k.private + "\n" })
	for _, bad := range []string{"entry=x\n", "entry=::1\n", "entry=10.0.0.1\nnonsense=1\n"} {
		if p.IpcSet(bad) == nil {
			t.Errorf("%q was taken", bad)
		}
		if p.entry != nil {
			t.Errorf("%q left an entry", bad)
		}
	}
}

// How fast one core is, there and back over this machine.
func BenchmarkThroughAnEntry(b *testing.B) {
	mine, mineAtEntry := newKey(b), newKey(b)
	first, second := newComputer(b, "entry", mineAtEntry, atEntry), newComputer(b, "exit", mine, atExit)
	first.forward(b)
	second.echo(b)
	p := newPhoneWith(b, mine, func(k key) string {
		return "private_key=" + k.private + "\n" + second.asPeer() + "entry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + first.asPeer()
	})
	if err := p.page(b, atExit, 1280); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(1280)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := p.page(b, atExit, 1280); err != nil {
			b.Fatal(err)
		}
	}
}
