package way

import (
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"

	"golang.org/x/crypto/chacha20poly1305"
)

// The messages between the two ends beside WireGuard, sealed for the other end: docs/contracts/vpn-way-v1.md,
// section 4. The home's end is daemon/crates/home-vpn/src/seal.rs, and the same vectors.json tests both.

const (
	magic         = "iog1"
	tagSize       = 8
	sealedHead    = len(magic) + tagSize + chacha20poly1305.NonceSizeX
	around        = sealedHead + chacha20poly1305.Overhead
	addressSize   = 18
	mostAddresses = 32
	// The length of a question with nothing behind it, and of the answer.
	askSize = around + 17
	yesSize = around + 27
)

type question [8]byte

func newQuestion() (q question) {
	_, _ = rand.Read(q[:]) // it never fails
	return q
}

// The kinds of words. A newer one is ignored.
const (
	kindAsk  = 1
	kindYes  = 2
	kindHere = 3
	kindBye  = 4
)

type words struct {
	kind     byte
	question question // ask, yes
	// ask, here: since when this end is in its network. With a newer number all that was known of it is gone, and it is
	// where the question comes from.
	since uint32
	// ask: rises with each question of this introduction. here: a higher one is newer.
	number uint32
	seen   netip.AddrPort // yes: where the question came from; none on the way through our server
	// here
	hard      bool // its router gives a new port for each other end
	many      bool // it has many sockets open for the other end now, which guesses one of them
	addresses []netip.AddrPort
}

func putAddress(b []byte, a netip.AddrPort) []byte {
	var ip [16]byte
	port := uint16(0)
	if a.IsValid() {
		ip, port = a.Addr().As16(), a.Port()
	}
	return binary.BigEndian.AppendUint16(append(b, ip[:]...), port)
}

func getAddress(b []byte) (netip.AddrPort, bool) {
	port := binary.BigEndian.Uint16(b[16:])
	return netip.AddrPortFrom(netip.AddrFrom16([16]byte(b[:16])).Unmap(), port), port != 0
}

func (w words) bytes() []byte {
	b := []byte{w.kind}
	switch w.kind {
	case kindAsk:
		b = binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(append(b, w.question[:]...), w.since), w.number)
	case kindYes:
		b = putAddress(append(b, w.question[:]...), w.seen)
	case kindHere:
		b = binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(b, w.since), w.number)
		flags := byte(0)
		if w.hard {
			flags = 1
		}
		if w.many {
			flags |= 2
		}
		all := w.addresses[:min(len(w.addresses), mostAddresses)]
		b = append(b, flags, byte(len(all)))
		for _, a := range all {
			b = putAddress(b, a)
		}
	}
	return b
}

func readWords(b []byte) (w words, ok bool) {
	if len(b) == 0 {
		return w, false
	}
	w.kind, b = b[0], b[1:]
	switch w.kind {
	case kindAsk:
		// Behind it there may be zeros, to make it long.
		if copy(w.question[:], b) != len(w.question) || len(b) < 16 {
			return w, false
		}
		w.since, w.number = binary.BigEndian.Uint32(b[8:]), binary.BigEndian.Uint32(b[12:])
		return w, true
	case kindYes:
		if copy(w.question[:], b) != len(w.question) || len(b) < 8+addressSize {
			return w, false
		}
		if seen, ok := getAddress(b[8:]); ok {
			w.seen = seen
		}
		return w, true
	case kindHere:
		if len(b) < 10 {
			return w, false
		}
		w.since, w.number, w.hard, w.many = binary.BigEndian.Uint32(b), binary.BigEndian.Uint32(b[4:]), b[8]&1 != 0, b[8]&2 != 0
		count, rest := int(b[9]), b[10:]
		if count > mostAddresses || len(rest) < count*addressSize {
			return w, false
		}
		for one := range slices.Chunk(rest[:count*addressSize], addressSize) {
			if a, ok := getAddress(one); ok {
				w.addresses = append(w.addresses, a)
			}
		}
		return w, true
	case kindBye:
		return w, true
	}
	return w, false
}

// once are the questions of one introduction that have come. Each counts once, however often a stranger who has kept it
// sends it again. All that an end asks within some seconds has room, in whatever order it comes; what is older is an old
// one.
type once struct {
	highest uint32
	seen    [onceRoom / 64]uint64
}

const onceRoom = 4096

func (o *once) isNew(number uint32) bool {
	at := func(n uint32) (*uint64, uint64) { return &o.seen[n%onceRoom/64], 1 << (n % 64) }
	if number > o.highest {
		for i := range min(number-o.highest, onceRoom) {
			word, bit := at(number - i)
			*word &^= bit
		}
		o.highest = number
	} else if o.highest-number >= onceRoom {
		return false
	}
	word, bit := at(number)
	is := *word&bit == 0
	*word |= bit
	return is
}

// keys are those of one introduction, for both directions.
type keys struct {
	ours, theirs       cipher.AEAD
	ourHead, theirHead []byte
}

// newKeys makes them of the WireGuard keys of both ends, which our server does not have, and the secret of this
// introduction.
func newKeys(isHome bool, private, public []byte, secret []byte) (*keys, error) {
	own, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		return nil, err
	}
	other, err := ecdh.X25519().NewPublicKey(public)
	if err != nil {
		return nil, err
	}
	shared, err := own.ECDH(other) // it refuses the few keys that give everybody the same
	if err != nil {
		return nil, err
	}
	if len(secret) != 32 {
		return nil, errors.New("way: the secret of the introduction is none")
	}
	home, device := own.PublicKey().Bytes(), public
	if !isHome {
		home, device = device, home
	}
	all, err := hkdf.Key(sha256.New, shared, secret, "iogrid-vpn-1"+string(home)+string(device), 80)
	if err != nil {
		return nil, err
	}
	half := func(key, tag []byte) (cipher.AEAD, []byte) {
		aead, _ := chacha20poly1305.NewX(key) // it is 32 bytes long
		return aead, append([]byte(magic), tag...)
	}
	fromHome, homeHead := half(all[:32], all[64:72])
	fromDevice, deviceHead := half(all[32:64], all[72:])
	if isHome {
		return &keys{fromHome, fromDevice, homeHead, deviceHead}, nil
	}
	return &keys{fromDevice, fromHome, deviceHead, homeHead}, nil
}

// seal makes a message of the words, at least long bytes in all.
func (k *keys) seal(w words, long int) []byte {
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	_, _ = rand.Read(nonce)
	return k.sealWith(w, long, nonce)
}

func (k *keys) sealWith(w words, long int, nonce []byte) []byte {
	plain := w.bytes()
	if more := long - around - len(plain); more > 0 {
		plain = append(plain, make([]byte, more)...)
	}
	out := append(slices.Clip(slices.Clone(k.ourHead)), nonce...)
	return k.ours.Seal(out, nonce, plain, k.ourHead)
}

// open reads a message of the other end of this introduction; false for all others.
func (k *keys) open(message []byte) (words, bool) {
	if len(message) < around || string(message[:len(k.theirHead)]) != string(k.theirHead) {
		return words{}, false
	}
	plain, err := k.theirs.Open(nil, message[len(k.theirHead):sealedHead], message[sealedHead:], k.theirHead)
	if err != nil {
		return words{}, false
	}
	return readWords(plain)
}

func isSealed(datagram []byte) bool {
	return len(datagram) >= around && string(datagram[:len(magic)]) == magic
}
