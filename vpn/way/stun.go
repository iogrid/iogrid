package way

import (
	"crypto/rand"
	"encoding/binary"
	"net/netip"
)

// "Which address and port do you see me under?", asked of a STUN server (RFC 8489) from the very socket that the tunnel
// uses.

const stunCookie = 0x2112a442

type stunID [12]byte

func stunQuestion() (id stunID, q []byte) {
	_, _ = rand.Read(id[:])
	q = binary.BigEndian.AppendUint16(nil, 1)
	q = binary.BigEndian.AppendUint16(q, 0)
	q = binary.BigEndian.AppendUint32(q, stunCookie)
	return id, append(q, id[:]...)
}

func isSTUN(b []byte) bool {
	return len(b) >= 20 && b[0]&0xc0 == 0 && binary.BigEndian.Uint32(b[4:]) == stunCookie
}

// readSTUN returns the question that this answers, and the address in it.
func readSTUN(b []byte) (id stunID, seen netip.AddrPort, ok bool) {
	if !isSTUN(b) || binary.BigEndian.Uint16(b) != 0x0101 {
		return id, seen, false
	}
	hidden := b[4:20]
	copy(id[:], b[8:])
	length := int(binary.BigEndian.Uint16(b[2:]))
	if len(b) < 20+length {
		return id, seen, false
	}
	for rest := b[20 : 20+length]; len(rest) >= 4; {
		kind, size := binary.BigEndian.Uint16(rest), int(binary.BigEndian.Uint16(rest[2:]))
		if len(rest) < 4+size {
			break
		}
		value := rest[4 : 4+size]
		switch kind {
		case 0x0020: // XOR-MAPPED-ADDRESS
			at, ok := stunAddress(value, hidden)
			return id, at, ok
		case 0x0001: // MAPPED-ADDRESS, from very old servers
			if at, is := stunAddress(value, make([]byte, 16)); is {
				seen, ok = at, true
			}
		}
		rest = rest[min(len(rest), 4+(size+3)/4*4):]
	}
	return id, seen, ok
}

func stunAddress(value, hidden []byte) (netip.AddrPort, bool) {
	if len(value) < 4 {
		return netip.AddrPort{}, false
	}
	port := binary.BigEndian.Uint16(value[2:]) ^ binary.BigEndian.Uint16(hidden)
	ip := make([]byte, len(value)-4)
	if len(ip) != map[byte]int{1: 4, 2: 16}[value[1]] {
		return netip.AddrPort{}, false
	}
	for i := range ip {
		ip[i] = value[4+i] ^ hidden[i]
	}
	addr, ok := netip.AddrFromSlice(ip)
	return netip.AddrPortFrom(addr, port), ok
}
