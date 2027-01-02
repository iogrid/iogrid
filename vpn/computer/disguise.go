package computer

import (
	"crypto/rand"

	"golang.org/x/crypto/blake2s"
)

// Some networks throw WireGuard away: they know it by its first bytes and by the lengths of its first messages. In a
// disguise a message has no pattern for whoever does not know the public key of the computer it goes to, and no length
// of its own. It protects nothing; WireGuard does that inside, as always. docs/adr/0028 says why.
//
// The same stands twice more: in daemon/crates/routing/src/disguise.rs for the other end, and in the iPhone's engine
// (mobile/ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo/entry), a module of its own with an older WireGuard.
// All three have the tests with the same bytes.
type disguise struct{ key [32]byte }

const (
	head     = 16            // of a packet with traffic: kind, connection, counter
	sample   = 16            // at the end of the packet: what the mask is made from
	shortest = head + sample // a message with nothing in it
	data     = 4             // the kind of a packet with traffic; 1 to 3 are the messages before
	asks     = 1             // the first of them: whoever sends it wants a new connection
	filled   = 1200          // no packet grows over this by filling
	mostFill = 136
)

func disguiseFor(computer []byte) *disguise {
	return &disguise{blake2s.Sum256(append([]byte("ioGrid disguise 1"), computer...))}
}

func isPlain(p []byte) bool {
	return len(p) >= 4 && p[0] >= 1 && p[0] <= data && p[1] == 0 && p[2] == 0 && p[3] == 0
}

func (d *disguise) mask(tail []byte, count byte) [32]byte {
	var b [32 + sample + 1]byte
	copy(b[:], d.key[:])
	copy(b[32:], tail)
	b[32+sample] = count
	return blake2s.Sum256(b[:])
}

// cover masks all of it. Twice is as if nothing had been.
func (d *disguise) cover(p, tail []byte) {
	for count := byte(0); len(p) > 0; count++ {
		m := d.mask(tail, count)
		p = p[xor(p, m[:]):]
	}
}

func xor(p, mask []byte) int {
	n := min(len(p), len(mask))
	for i := range p[:n] {
		p[i] ^= mask[i]
	}
	return n
}

// open takes the disguise away, and says how long the message is. 0: it is none of ours.
func (d *disguise) open(p []byte) int {
	end := len(p)
	if end < shortest {
		return 0
	}
	masked, tail := p[:end-sample], p[end-sample:]
	m := d.mask(tail, 0)
	kind, fill := masked[0]^m[0], int(masked[1]^m[1])
	if kind < 1 || kind > data || masked[2] != m[2] || masked[3] != m[3] || end < shortest+fill {
		return 0
	}
	if kind == data {
		xor(masked[:head], m[:])
	} else if fill < sample {
		return 0
	} else {
		d.cover(masked, tail)
	}
	p[1] = 0
	return end - fill
}

// close writes a message in its disguise into p, which has room for what is filled in.
func (d *disguise) close(p, message []byte) []byte {
	var b [mostFill + 1]byte
	_, _ = rand.Read(b[:]) // it never fails (crypto/rand)
	n := 0
	if message[0] != data {
		n = sample + int(b[0])%(mostFill-sample+1)
	} else if len(message)+63 <= filled {
		n = int(b[0]) % 64
	}
	return d.closeWith(p, message, b[1:1+n])
}

func (d *disguise) closeWith(p, message, fill []byte) []byte {
	p = append(append(p[:0], message...), fill...)
	p[1] = byte(len(fill))
	masked, tail := p[:len(p)-sample], p[len(p)-sample:]
	if message[0] == data {
		m := d.mask(tail, 0)
		xor(masked[:head], m[:])
	} else {
		d.cover(masked, tail)
	}
	return p
}
