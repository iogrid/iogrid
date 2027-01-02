package inner

import (
	"bytes"
	"encoding/binary"
	"math/rand"
	"net/netip"
	"testing"

	"golang.zx2c4.com/wireguard/tun"
)

var (
	phone = netip.MustParseAddr("10.66.0.1")
	given = netip.MustParseAddr("10.66.200.77")
	site  = netip.MustParseAddr("203.0.113.7")
)

// one is a tunnel that gives one packet, twice at once, and keeps the last of what it gets.
type one struct {
	tun.Device
	gives, got []byte
}

func (o *one) Read(packets [][]byte, sizes []int, offset int) (int, error) {
	for i, p := range packets {
		sizes[i] = copy(p[offset:], o.gives)
	}
	return len(packets), nil
}

func (o *one) Write(packets [][]byte, offset int) (int, error) {
	o.got = bytes.Clone(packets[len(packets)-1][offset:])
	return len(packets), nil
}

// sum of RFC 1071, made anew and not mended.
func sum(parts ...[]byte) uint16 {
	all := uint32(0)
	for _, b := range parts {
		for i := 0; i < len(b); i += 2 {
			if i+1 < len(b) {
				all += uint32(b[i])<<8 + uint32(b[i+1])
			} else {
				all += uint32(b[i]) << 8
			}
		}
	}
	for all > 0xffff {
		all = all>>16 + all&0xffff
	}
	return ^uint16(all)
}

func packet(from, to netip.Addr, kind byte, inside []byte) []byte {
	b := make([]byte, 20, 20+len(inside))
	b[0], b[8], b[9] = 0x45, 64, kind
	binary.BigEndian.PutUint16(b[2:], uint16(20+len(inside)))
	copy(b[12:], from.AsSlice())
	copy(b[16:], to.AsSlice())
	binary.BigEndian.PutUint16(b[10:], sum(b))
	return append(b, inside...)
}

// over is what the sum of TCP and UDP is made over, besides the segment itself.
func over(from, to netip.Addr, kind byte, size int) []byte {
	return append(append(from.AsSlice(), to.AsSlice()...), 0, kind, byte(size>>8), byte(size))
}

// seal gives a segment of TCP (at 16) or UDP (at 6) its sum.
func seal(b []byte, from, to netip.Addr, kind byte, at int) []byte {
	b[at], b[at+1] = 0, 0
	s := sum(over(from, to, kind, len(b)), b)
	if s == 0 && kind == 17 {
		s = 0xffff
	}
	binary.BigEndian.PutUint16(b[at:], s)
	return b
}

func words(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(rand.Int())
	}
	return b
}

func card(t *testing.T, gives []byte) (*Card, *one) {
	t.Helper()
	o := &one{gives: gives}
	c := &Card{Device: o}
	if rest := c.Take("address=10.66.0.1 10.66.200.77\nprivate_key=aa\nentry=\n"); rest != "private_key=aa\nentry=\n" {
		t.Fatalf("WireGuard gets %q", rest)
	}
	return c, o
}

func read(t *testing.T, c *Card) []byte {
	t.Helper()
	b, sizes := [][]byte{make([]byte, 2000), make([]byte, 2000)}, make([]int, 2)
	if n, err := c.Read(b, sizes, 16); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if !bytes.Equal(b[0][16:16+sizes[0]], b[1][16:16+sizes[1]]) {
		t.Fatalf("of two at once the second is another: %x", b[1][16:16+sizes[1]])
	}
	return b[0][16 : 16+sizes[0]]
}

func write(t *testing.T, c *Card, p []byte) {
	t.Helper()
	if _, err := c.Write([][]byte{append(make([]byte, 16), p...), append(make([]byte, 16), p...)}, 16); err != nil {
		t.Fatal(err)
	}
}

func TestTheComputerSeesTheAddressThatItGave(t *testing.T) {
	for range 500 {
		for _, k := range []struct {
			kind byte
			at   int
		}{{6, 16}, {17, 6}} {
			size := 20 + rand.Intn(1200)
			inside := seal(words(size), phone, site, k.kind, k.at)
			c, o := card(t, packet(phone, site, k.kind, inside))
			want := packet(given, site, k.kind, seal(bytes.Clone(inside), given, site, k.kind, k.at))
			if out := read(t, c); !bytes.Equal(out, want) {
				t.Fatalf("kind %d of %d bytes: %x, and it should be %x", k.kind, size, out[:40], want[:40])
			}
			// The answer comes back to the phone.
			answer := seal(words(size), site, given, k.kind, k.at)
			write(t, c, packet(site, given, k.kind, answer))
			want = packet(site, phone, k.kind, seal(bytes.Clone(answer), site, phone, k.kind, k.at))
			if !bytes.Equal(o.got, want) {
				t.Fatalf("kind %d of %d bytes, back: %x, and it should be %x", k.kind, size, o.got[:40], want[:40])
			}
		}
	}
}

func TestAnErrorFindsItsWayToTheOneItIsAbout(t *testing.T) {
	about := packet(given, site, 17, seal(words(40), given, site, 17, 6))[:28]
	inside := append([]byte{3, 3, 0, 0, 0, 0, 0, 0}, about...)
	binary.BigEndian.PutUint16(inside[2:], sum(inside))
	c, o := card(t, nil)
	write(t, c, packet(site, given, 1, inside))
	in := o.got[20:]
	if sum(o.got[:20]) != 0 || sum(in) != 0 || sum(in[8:28]) != 0 || !bytes.Equal(in[8+12:8+16], phone.AsSlice()) || !bytes.Equal(o.got[16:20], phone.AsSlice()) {
		t.Fatalf("%x", o.got)
	}
}

func TestWhatIsNotOfThePhoneStaysAsItIs(t *testing.T) {
	udp := make([]byte, 40)
	later := packet(phone, site, 17, bytes.Repeat([]byte{7}, 40))
	later[7] = 9
	for name, p := range map[string][]byte{
		"IPv6":              append([]byte{0x60}, make([]byte, 59)...),
		"too short":         {0x45, 0, 0},
		"a header too long": append([]byte{0x4f}, packet(phone, site, 6, nil)[1:]...),
		"somebody else":     packet(site, phone, 17, udp),
		"nothing":           {},
	} {
		c, _ := card(t, p)
		if got := read(t, c); !bytes.Equal(got, p) {
			t.Errorf("%s: %x", name, got)
		}
	}
	// No sum stays no sum, and a later part of a packet has none: there it would be what somebody has written.
	for _, p := range [][]byte{packet(phone, site, 17, udp), later} {
		c, _ := card(t, p)
		if got := read(t, c); !bytes.Equal(got[20:], p[20:]) || !bytes.Equal(got[12:16], given.AsSlice()) {
			t.Errorf("%x", got)
		}
	}
	for _, kind := range []byte{1, 6, 17} {
		for n := range 20 {
			c, _ := card(t, packet(phone, site, kind, bytes.Repeat([]byte{3}, n)))
			read(t, c)
		}
	}
	c := &Card{Device: &one{gives: later}}
	if c.Take("private_key=aa\n") != "private_key=aa\n" || !bytes.Equal(read(t, c), later) {
		t.Error("without an address nothing changes")
	}
}
