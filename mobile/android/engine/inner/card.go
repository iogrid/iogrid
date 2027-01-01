package inner

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"sync/atomic"

	"golang.zx2c4.com/wireguard/tun"
)

// Card is the tunnel of Android as WireGuard sees it. While Android puts one tunnel in the place of another, packets go past
// both for a part of a second, and a tunnel with another address is another tunnel. So the phone keeps one address in it, and
// here that becomes the one which the computer at the other end has given.
type Card struct {
	tun.Device
	names atomic.Pointer[[2]uint32]
}

// Take keeps the line "address=<of the phone> <given by the computer>" and returns the others, which are WireGuard's.
func (c *Card) Take(settings string) string {
	before, rest, found := strings.Cut(settings, "address=")
	if !found || before != "" {
		return settings
	}
	line, rest, _ := strings.Cut(rest, "\n")
	mine, theirs, _ := strings.Cut(line, " ")
	var names [2]uint32
	for i, text := range []string{mine, theirs} {
		if address, err := netip.ParseAddr(text); err == nil && address.Is4() {
			b := address.As4()
			names[i] = binary.BigEndian.Uint32(b[:])
		}
	}
	c.names.Store(&names)
	return rest
}

const sender, receiver = 12, 16

func (c *Card) Read(packets [][]byte, sizes []int, offset int) (int, error) {
	n, err := c.Device.Read(packets, sizes, offset)
	if names := c.names.Load(); names != nil {
		for i, size := range sizes[:n] {
			swap(packets[i][offset:offset+size], sender, names[0], names[1])
		}
	}
	return n, err
}

func (c *Card) Write(packets [][]byte, offset int) (int, error) {
	if names := c.names.Load(); names != nil {
		for _, p := range packets {
			swap(p[offset:], receiver, names[1], names[0])
		}
	}
	return c.Device.Write(packets, offset)
}

// swap puts one address in the place of another, and mends the sums that it is in.
func swap(packet []byte, at int, from, to uint32) {
	if !rename(packet, at, from, to) || binary.BigEndian.Uint16(packet[6:])&0x1fff != 0 {
		// Of a packet in parts only the first one has a sum.
		return
	}
	inside := packet[int(packet[0]&15)*4:]
	switch packet[9] {
	case 1:
		// An error names the packet that it is about, and in that one the phone is on the other side. The sum over both stays as
		// it is, because what the address adds the sum of the inner one takes away.
		if len(inside) > 8 && (inside[0] == 3 || inside[0] == 11 || inside[0] == 12) {
			rename(inside[8:], sender+receiver-at, from, to)
		}
	case 6:
		if len(inside) >= 18 {
			mend(inside[16:], from, to)
		}
	case 17:
		// 0: it has none.
		if len(inside) >= 8 && binary.BigEndian.Uint16(inside[6:]) != 0 {
			mend(inside[6:], from, to)
			if binary.BigEndian.Uint16(inside[6:]) == 0 {
				binary.BigEndian.PutUint16(inside[6:], 0xffff)
			}
		}
	}
}

func rename(packet []byte, at int, from, to uint32) bool {
	if len(packet) < 20 || packet[0]>>4 != 4 || packet[0]&15 < 5 || len(packet) < int(packet[0]&15)*4 || binary.BigEndian.Uint32(packet[at:]) != from {
		return false
	}
	binary.BigEndian.PutUint32(packet[at:], to)
	mend(packet[10:], from, to)
	return true
}

// mend changes a sum by what has changed under it (RFC 1624).
func mend(sum []byte, from, to uint32) {
	all := uint32(^binary.BigEndian.Uint16(sum)) + ^from>>16 + ^from&0xffff + to>>16 + to&0xffff
	all = all>>16 + all&0xffff
	all = all>>16 + all&0xffff
	binary.BigEndian.PutUint16(sum, ^uint16(all))
}
