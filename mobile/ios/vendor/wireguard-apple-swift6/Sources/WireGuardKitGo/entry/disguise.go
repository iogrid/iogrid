package entry

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"

	"golang.org/x/crypto/blake2s"
	"golang.zx2c4.com/wireguard/conn"
)

// Some networks throw WireGuard away: they know it by its first bytes and by the lengths of its first messages. In a
// disguise a message has no pattern for whoever does not know the public key of the computer it goes to, and no length
// of its own. It protects nothing; WireGuard does that inside, as always. How it is made stands with the other half, in
// daemon/crates/routing/src/disguise.rs of iogrid, and why in docs/adr/0028. Both have the tests with the same bytes.
type disguise struct{ key [32]byte }

const (
	head     = 16            // of a packet with traffic: kind, connection, counter
	sample   = 16            // at the end of the packet: what the mask is made from
	shortest = head + sample // a message with nothing in it
	data     = 4             // the kind of a packet with traffic; 1 to 3 are the messages before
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
		n := xor(p, m[:])
		p = p[n:]
	}
}

func xor(p, mask []byte) int {
	n := len(p)
	if n > len(mask) {
		n = len(mask)
	}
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
	var fill [mostFill]byte
	n := 0
	if message[0] != data {
		n = sample + int(chance(fill[:]))%(mostFill-sample+1)
	} else if len(message)+63 <= filled {
		n = int(chance(fill[:])) % 64
	}
	return d.closeWith(p, message, fill[:n])
}

// chance fills all of it, and has one byte more.
func chance(fill []byte) byte {
	var b [mostFill + 1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0 // then it has a length of its own, and the mask all the same
	}
	copy(fill, b[1:])
	return b[0]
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

// wardrobe is the way out of a device. As long as there is a disguise, everything goes out in it. What comes is
// understood with and without it: WireGuard looks who it is from.
type wardrobe struct {
	conn.Bind
	mu    sync.RWMutex
	wears *disguise
}

var packets = sync.Pool{New: func() interface{} { b := make([]byte, 0, 2048); return &b }}

func (w *wardrobe) wear(d *disguise) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.wears = d
}

func (w *wardrobe) worn() *disguise {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.wears
}

func (w *wardrobe) Send(messages [][]byte, to conn.Endpoint) error {
	d := w.worn()
	if d == nil {
		return w.Bind.Send(messages, to)
	}
	dressed := make([][]byte, len(messages))
	for i, m := range messages {
		if dressed[i] = m; len(m) < shortest {
			continue
		}
		p := packets.Get().(*[]byte)
		defer packets.Put(p)
		*p = d.close(*p, m)
		dressed[i] = *p
	}
	return w.Bind.Send(dressed, to)
}

func (w *wardrobe) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	all, port, err := w.Bind.Open(port)
	for i, receive := range all {
		receive := receive
		all[i] = func(packets [][]byte, sizes []int, from []conn.Endpoint) (int, error) {
			n, err := receive(packets, sizes, from)
			if d := w.worn(); d != nil && err == nil {
				for i, size := range sizes[:n] {
					if p := packets[i][:size]; !isPlain(p) {
						sizes[i] = d.open(p) // WireGuard throws an empty packet away
					}
				}
			}
			return n, err
		}
	}
	return all, port, err
}

// disguised takes the word about the disguise out of the settings of one computer: its public key, or nothing.
func disguised(settings string) (rest string, d *disguise, said bool, err error) {
	at := strings.Index("\n"+settings, "\ndisguise=")
	if at < 0 {
		return settings, nil, false, nil
	}
	value, after, _ := strings.Cut(settings[at+len("disguise="):], "\n")
	if value != "" {
		computer, err := hex.DecodeString(value)
		if err != nil || len(computer) != 32 {
			return "", nil, false, errors.New("the disguise needs the public key of the computer")
		}
		d = disguiseFor(computer)
	}
	return settings[:at] + after, d, true, nil
}
