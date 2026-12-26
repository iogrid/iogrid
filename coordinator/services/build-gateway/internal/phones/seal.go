package phones

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// How the data of a phone lies in the store: envelope encryption (ADR 0008, 5). Each phone has a key of its own, which
// lies in the database, wrapped with the key of this service. Without the row of the phone nobody can read what the
// store still has of it: erasing a phone is deleting its key.
//
// A file is one byte with the number of this form, 32 random bytes, and pieces of 64 KiB, each sealed with AES-256-GCM.
// The key of a file comes out of the key of the phone, these random bytes and the place of the file in the store
// (HKDF), so no key seals two files, and a file that somebody puts in the place of another cannot be opened. The
// nonce of a piece is its number, and whether it is the last one: so none can be left out, moved or cut off
// (the STREAM construction, as in age).
const (
	sealForm  = 1
	saltBytes = 32
	pieceSize = 64 << 10
	tagSize   = 16
	headBytes = 1 + saltBytes
)

// errDamaged: what lies in the store is not what was put there, or not for this key.
var errDamaged = errors.New("phones: the data in the store is damaged")

// sealedSize is how many bytes the store gets for n.
func sealedSize(n int64) int64 {
	return headBytes + n + tagSize*max(1, (n+pieceSize-1)/pieceSize)
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// wrapping is the key of the service, which the keys of the phones are wrapped with.
type wrapping struct {
	aead cipher.AEAD
	// mark is the place of a file that says that a store is the one of this key. Another environment has another one.
	mark string
}

// newWrapping takes the setting without the white space around it: a file ends with a line feed, its copy in a password store
// does not, and the copy has to open what was saved.
func newWrapping(secret string) (*wrapping, error) {
	if secret = strings.TrimSpace(secret); len(secret) < 32 {
		return nil, errors.New("phones: the key for the data needs at least 32 characters")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "iogrid phones: wraps the key of a phone's data", sha256.Size)
	if err != nil {
		return nil, err
	}
	mark, err := hkdf.Key(sha256.New, []byte(secret), nil, "iogrid phones: the name of their store", 16)
	if err != nil {
		return nil, err
	}
	aead, err := gcm(key)
	return &wrapping{aead, "phones/store-" + hex.EncodeToString(mark)}, err
}

// newKey makes the key of a phone. Only wrapped does it leave the memory.
func (w *wrapping) newKey(phone string) (key, wrapped []byte) {
	key, nonce := make([]byte, 32), make([]byte, w.aead.NonceSize())
	_, _ = rand.Read(key) // it never fails
	_, _ = rand.Read(nonce)
	return key, w.aead.Seal(nonce, nonce, key, []byte(phone))
}

// open gives the key of a phone back. It fails if the setting is another one than when the key was made.
func (w *wrapping) open(phone string, wrapped []byte) ([]byte, error) {
	n := w.aead.NonceSize()
	if len(wrapped) < n {
		return nil, errors.New("phones: the key of a phone is too short")
	}
	key, err := w.aead.Open(nil, wrapped[:n], wrapped[n:], []byte(phone))
	if err != nil {
		return nil, errors.New("phones: the key of a phone cannot be opened; is the setting for it another one than before?")
	}
	return key, nil
}

// fileKey is for the file at this place.
func fileKey(key, salt []byte, place string) (cipher.AEAD, error) {
	k, err := hkdf.Key(sha256.New, key, salt, "iogrid phones: a file at "+place, sha256.Size)
	if err != nil {
		return nil, err
	}
	return gcm(k)
}

// pieces reads one byte more than a piece has, so that it knows the last one.
type pieces struct {
	r    io.Reader
	size int
	buf  []byte // of size+1
	have int
	n    uint64
	end  error // of r
	last bool
}

func newPieces(r io.Reader, size int) *pieces {
	return &pieces{r: r, size: size, buf: make([]byte, size+1)}
}

// next returns the next piece, which is good until the next call, with its nonce. Any end of r but io.EOF is an error.
func (p *pieces) next() (piece, nonce []byte, err error) {
	if p.last {
		return nil, nil, io.EOF
	}
	if p.n > 0 {
		p.buf[0], p.have = p.buf[p.size], 1
	}
	for p.have < len(p.buf) && p.end == nil {
		var n int
		n, p.end = p.r.Read(p.buf[p.have:])
		p.have += n
	}
	if p.end != nil && !errors.Is(p.end, io.EOF) {
		return nil, nil, p.end
	}
	p.last = p.have <= p.size
	nonce = make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[3:], p.n)
	if p.last {
		nonce[11] = 1
	}
	p.n++
	return p.buf[:min(p.have, p.size)], nonce, nil
}

// stream is an io.Reader over what each piece becomes.
type stream struct {
	pieces *pieces
	turn   func(piece, nonce []byte) ([]byte, error)
	out    []byte
	err    error
}

func (s *stream) Read(p []byte) (int, error) {
	for len(s.out) == 0 && s.err == nil {
		piece, nonce, err := s.pieces.next()
		if err == nil {
			s.out, err = s.turn(piece, nonce)
		}
		s.err = err
	}
	if len(s.out) == 0 {
		return 0, s.err
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}

// sealed is what the store gets of plain. It ends with io.EOF only if plain does.
func sealed(key []byte, place string, plain io.Reader) (io.Reader, error) {
	head := make([]byte, headBytes)
	head[0] = sealForm
	_, _ = rand.Read(head[1:])
	aead, err := fileKey(key, head[1:], place)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, pieceSize+tagSize)
	return io.MultiReader(bytes.NewReader(head), &stream{pieces: newPieces(plain, pieceSize), turn: func(piece, nonce []byte) ([]byte, error) {
		return aead.Seal(out, nonce, piece, nil), nil
	}}), nil
}

// opened is the way back. Nothing of a piece comes out before all of it is proven. errDamaged says that the file will never
// be readable; every other error comes from the store.
func opened(key []byte, place string, file io.Reader) (io.Reader, error) {
	head := make([]byte, headBytes)
	if _, err := io.ReadFull(file, head); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("%w: it has no head", errDamaged)
	} else if err != nil {
		return nil, err
	}
	if head[0] != sealForm {
		return nil, fmt.Errorf("%w: it has the form %d", errDamaged, head[0])
	}
	aead, err := fileKey(key, head[1:], place)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, pieceSize)
	return &stream{pieces: newPieces(file, pieceSize+tagSize), turn: func(piece, nonce []byte) ([]byte, error) {
		plain, err := aead.Open(out, nonce, piece, nil)
		if err != nil {
			return nil, fmt.Errorf("%w: a piece does not open", errDamaged)
		}
		return plain, nil
	}}, nil
}
