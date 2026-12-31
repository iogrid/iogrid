package entry

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/netip"
	"sync"
	"testing"

	"golang.org/x/crypto/blake2s"
)

func message(kind byte, length int) []byte {
	m := make([]byte, length)
	for i := range m {
		m[i] = byte(i*7 + 3)
	}
	copy(m, []byte{kind, 0, 0, 0})
	return m
}

func TestDisguise(t *testing.T) {
	d := disguiseFor(bytes.Repeat([]byte{9}, 32))
	// The three messages before the traffic with their lengths, an empty packet and full ones.
	for _, m := range [][]byte{message(1, 148), message(2, 92), message(3, 64), message(4, 32), message(4, 1137), message(4, 1138), message(4, 1452)} {
		lengths := map[int]bool{}
		for i := 0; i < 500; i++ {
			p := d.close(nil, m)
			lengths[len(p)] = true
			if isPlain(p) || len(p) > filled && len(p) > len(m) {
				t.Fatalf("kind %d of %d bytes: %d bytes, plain %v", m[0], len(m), len(p), isPlain(p))
			}
			if n := d.open(p); !bytes.Equal(p[:n], m) {
				t.Fatalf("kind %d of %d bytes comes out with %d", m[0], len(m), n)
			}
		}
		if m[0] != data && len(lengths) < 90 || len(m) == 32 && len(lengths) < 50 {
			t.Errorf("kind %d of %d bytes has %d lengths", m[0], len(m), len(lengths))
		}
	}
	for length := 0; length < 300; length++ {
		p := make([]byte, length)
		rand.Read(p)
		if n := d.open(p); n > length {
			t.Fatal(n, "of", length)
		}
	}
	if n := d.open(disguiseFor(bytes.Repeat([]byte{8}, 32)).close(nil, message(1, 148))); n != 0 {
		t.Error("the disguise for another computer opens")
	}
}

// The same bytes stand in the test of the exit (daemon/crates/routing/src/disguise.rs).
func TestTheExitMakesTheSame(t *testing.T) {
	exit, fill := make([]byte, 32), make([]byte, 20)
	for i := range exit {
		exit[i] = byte(i)
	}
	for i := range fill {
		fill[i] = byte(100 + i)
	}
	d := disguiseFor(exit)
	for _, c := range []struct {
		message, fill []byte
		want          string
	}{
		{message(1, 148), fill, "b9c03b13a248f516"},
		{message(4, 32), fill[:5], "a5268b6553963de6"},
		{message(4, 1400), nil, "5139431a84b7c5b3"},
	} {
		sum := blake2s.Sum256(d.closeWith(nil, c.message, c.fill))
		if got := hex.EncodeToString(sum[:8]); got != c.want {
			t.Errorf("kind %d of %d bytes: %s, not %s", c.message[0], len(c.message), got, c.want)
		}
	}
}

// censor is a network that lets no WireGuard through, and behind it the exit, which takes the disguise away.
type censor struct {
	at     string
	mu     sync.Mutex
	caught int
	passed int
}

func newCensor(t *testing.T, c *computer) *censor {
	listen := func() *net.UDPConn {
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { u.Close() })
		return u
	}
	front, back := listen(), listen()
	key, _ := hex.DecodeString(c.public)
	d, exit := disguiseFor(key), netip.MustParseAddrPort(c.at)
	s := &censor{at: front.LocalAddr().String()}
	var phone netip.AddrPort
	go func() {
		b := make([]byte, 2000)
		for {
			n, from, err := front.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			s.mu.Lock()
			phone = from
			if isPlain(b[:n]) {
				s.caught++
				n = 0
			} else if n = d.open(b[:n]); n > 0 {
				s.passed++
			}
			s.mu.Unlock()
			if n > 0 {
				back.WriteToUDPAddrPort(b[:n], exit)
			}
		}
	}()
	go func() {
		b := make([]byte, 2000)
		for {
			n, err := back.Read(b)
			if err != nil {
				return
			}
			s.mu.Lock()
			to := phone
			s.mu.Unlock()
			front.WriteToUDPAddrPort(d.close(nil, b[:n]), to)
		}
	}()
	return s
}

func (s *censor) count() (caught, passed int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caught, s.passed
}

func (c *computer) behind(s *censor) string {
	c.at = s.at
	return c.asPeer() + "disguise=" + c.public + "\n"
}

func TestThroughANetworkWithoutVPN(t *testing.T) {
	mine, mineAtEntry := newKey(t), newKey(t)
	first, second := newComputer(t, "entry", mineAtEntry, atEntry), newComputer(t, "exit", mine, atExit)
	first.forward(t)
	second.echo(t)
	straight := newCensor(t, second)
	plain := "private_key=" + mine.private + "\nreplace_peers=true\npublic_key=" + second.public + "\nendpoint=" + straight.at + "\nallowed_ip=0.0.0.0/0\n"
	p := newPhoneWith(t, mine, func(key) string { return plain })
	p.tun.Outbound <- append(message(0x45, 60)[:1], make([]byte, 59)...)

	// In disguise, with the same exit, without another word about it.
	if err := p.IpcSet("disguise=" + second.public + "\n"); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{60, 1280} {
		if err := p.page(t, atExit, size); err != nil {
			t.Fatal(size, err)
		}
	}
	before, passed := straight.count()
	if passed == 0 {
		t.Fatal("nothing came in disguise")
	}
	// The network changes, and the disguise stays.
	if err := p.BindUpdate(); err != nil {
		t.Fatal(err)
	}
	if err := p.page(t, atExit, 1280); err != nil {
		t.Fatal(err)
	}
	if after, _ := straight.count(); after != before {
		t.Errorf("%d packets went out as WireGuard", after-before)
	}

	// Through two countries: the entry hears the phone in disguise, and carries the exit's disguise on.
	exit := second.behind(straight)
	door := newCensor(t, first)
	if err := p.IpcSet("private_key=" + mine.private + "\n" + exit + "entry=" + atEntry + "\nprivate_key=" + mineAtEntry.private + "\n" + first.behind(door)); err != nil {
		t.Fatal(err)
	}
	if err := p.page(t, atExit, 1280); err != nil {
		t.Fatal("through two:", err)
	}
	if caught, passed := door.count(); caught > 0 || passed == 0 {
		t.Errorf("at the entry: %d as WireGuard, %d in disguise", caught, passed)
	}
	if after, _ := straight.count(); after != before {
		t.Errorf("from the entry to the exit went %d packets as WireGuard", after-before)
	}

	for _, wrong := range []string{"disguise=12\n", "disguise=x\n"} {
		if err := p.IpcSet(wrong); err == nil {
			t.Errorf("%q is taken", wrong)
		}
	}
}

func BenchmarkClose(b *testing.B) {
	d, m, p := disguiseFor(make([]byte, 32)), message(4, 1312), make([]byte, 0, 2048)
	b.SetBytes(int64(len(m)))
	for i := 0; i < b.N; i++ {
		p = d.close(p, m)
	}
}
