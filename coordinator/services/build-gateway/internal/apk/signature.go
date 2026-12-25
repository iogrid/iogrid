package apk

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	_ "crypto/sha512" // for crypto.SHA512
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
)

// The signature of an APK stands in a block in front of the list of its files, and covers every
// byte but its own: https://source.android.com/docs/security/features/apksigning/v2 and v3. We
// check it as a phone does: that one says no more than that the file is damaged, and says it when
// the person has got it already.

const (
	schemeV2  = 0x7109871a
	schemeV3  = 0xf05368c0
	schemeV31 = 0x1b93ad61 // V3 with another key for Android 13 and later

	longestBlock = 4 << 20
	longestKey   = 16384   // bits of RSA. The time to check grows with the square, and phones take no longer one
	chunk        = 1 << 20 // the file is hashed in pieces of this size
	endLen       = 22
)

// algorithm is one of those that a signer can use. DSA is not here, and neither are the hash
// trees that apksigner writes beside an ordinary one: nothing is signed with these alone today.
type algorithm struct {
	hash  crypto.Hash
	check func(key any, hash crypto.Hash, sum, signature []byte) bool
}

func pkcs1(key any, hash crypto.Hash, sum, signature []byte) bool {
	k, ok := key.(*rsa.PublicKey)
	return ok && rsa.VerifyPKCS1v15(k, hash, sum, signature) == nil
}

func pss(key any, hash crypto.Hash, sum, signature []byte) bool {
	k, ok := key.(*rsa.PublicKey)
	return ok && rsa.VerifyPSS(k, hash, sum, signature, &rsa.PSSOptions{SaltLength: hash.Size()}) == nil
}

func elliptic(key any, _ crypto.Hash, sum, signature []byte) bool {
	k, ok := key.(*ecdsa.PublicKey)
	return ok && ecdsa.VerifyASN1(k, sum, signature)
}

var algorithms = map[uint32]algorithm{
	0x0101: {crypto.SHA256, pss}, 0x0102: {crypto.SHA512, pss},
	0x0103: {crypto.SHA256, pkcs1}, 0x0104: {crypto.SHA512, pkcs1},
	0x0201: {crypto.SHA256, elliptic}, 0x0202: {crypto.SHA512, elliptic},
}

// cursor reads a part of the block from its beginning. bad is set when something is missing, and
// all that is read then is empty.
type cursor struct {
	b   []byte
	bad bool
}

func (c *cursor) take(n uint64) []byte {
	if c.bad || n > uint64(len(c.b)) {
		c.bad = true
		return nil
	}
	b := c.b[:n]
	c.b = c.b[n:]
	return b
}

func (c *cursor) number() uint32 {
	if b := c.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

// part is the next one that has its length in front.
func (c *cursor) part() *cursor { return &cursor{b: c.take(uint64(c.number())), bad: c.bad} }

// parts gives each part of c to see, and returns false if c does not consist of parts.
func (c *cursor) parts(see func(*cursor)) bool {
	for len(c.b) > 0 && !c.bad {
		see(c.part())
	}
	return !c.bad
}

var errDamaged = errors.New("its signature cannot be read")

// signature finds out who signed the app. An error says that the file could not be read just now;
// what is wrong with the signature itself stands in a.unsigned.
func (a *App) signature(f io.ReadSeeker, size int64, at archive.AndroidLayout) error {
	a.unsigned = "nobody has signed it, or zipalign ran after apksigner and took the signature away"
	if a.v1 {
		a.unsigned, a.Schemes = "", []string{"v1"}
	}
	if at.List == at.Signature {
		return nil
	}
	if at.List-at.Signature > longestBlock {
		a.unsigned, a.Schemes = "its signature is longer than one can be", nil
		return nil
	}
	block, err := read(f, at.Signature, at.List-at.Signature)
	if err != nil {
		return err
	}
	schemes, err := blocks(block)
	if err != nil {
		a.unsigned, a.Schemes = err.Error(), nil
		return nil
	}
	sums := &sums{f: f, size: size, at: at, of: map[crypto.Hash][]byte{}}
	// The last one that a phone of today knows decides whose app it is.
	for _, scheme := range []struct {
		id   uint32
		name string
	}{{schemeV2, "v2"}, {schemeV3, "v3"}, {schemeV31, ""}} {
		block, there := schemes[scheme.id]
		if !there {
			continue
		}
		cert, err := verify(block, scheme.id != schemeV2, sums)
		if sums.err != nil {
			return sums.err
		}
		if err != nil {
			a.unsigned, a.Schemes, a.Certificate, a.Subject, a.debugKey = err.Error(), nil, "", "", false
			return nil
		}
		if scheme.name != "" {
			a.Schemes = append(a.Schemes, scheme.name)
		}
		sum := sha256.Sum256(cert.Raw)
		a.unsigned, a.Certificate, a.Subject = "", hex.EncodeToString(sum[:]), cert.Subject.String()
		a.debugKey = cert.Subject.CommonName == "Android Debug"
	}
	return nil
}

// blocks reads the pairs of a number and a content that the block consists of.
func blocks(b []byte) (map[uint32][]byte, error) {
	const around = 8 + 8 + 16 // its length, twice, and the mark at the end
	if len(b) < around {
		return nil, errDamaged
	}
	c, found := &cursor{b: b[8 : len(b)-around+8]}, map[uint32][]byte{}
	for len(c.b) > 0 {
		head := c.take(8)
		if head == nil {
			return nil, errDamaged
		}
		pair := &cursor{b: c.take(binary.LittleEndian.Uint64(head))}
		id := pair.number()
		if c.bad || pair.bad || found[id] != nil {
			return nil, errDamaged
		}
		found[id] = append([]byte{}, pair.b...)
	}
	return found, nil
}

// verify returns the certificate of the first signer or, of those who sign for different versions
// of Android, of the one for the newest.
func verify(block []byte, perVersion bool, all *sums) (*x509.Certificate, error) {
	signers := (&cursor{b: block}).part()
	var cert *x509.Certificate
	var newest uint32
	var wrong error
	whole := signers.parts(func(signer *cursor) {
		c, upTo, err := verifySigner(signer, perVersion, all)
		if err != nil {
			wrong = err
		} else if cert == nil || upTo > newest {
			cert, newest = c, upTo
		}
	})
	switch {
	case wrong != nil:
		return nil, wrong
	case !whole || cert == nil:
		return nil, errDamaged
	}
	return cert, nil
}

func verifySigner(signer *cursor, perVersion bool, all *sums) (cert *x509.Certificate, upTo uint32, err error) {
	data := signer.part()
	signed := data.b
	var from uint32
	if perVersion {
		from, upTo = signer.number(), signer.number()
	}
	signatures, key := signer.part(), signer.part()

	digests := map[uint32][]byte{}
	whole := data.part().parts(func(d *cursor) { digests[d.number()] = d.part().b })
	var certs [][]byte
	whole = data.part().parts(func(c *cursor) { certs = append(certs, c.b) }) && whole
	if perVersion { // once more, and this time it is signed
		whole = data.number() == from && data.number() == upTo && whole
	}
	if !whole || signer.bad || data.bad || key.bad || len(certs) == 0 {
		return nil, 0, errDamaged
	}
	cert, err = x509.ParseCertificate(certs[0])
	if err != nil {
		return nil, 0, errors.New("the certificate in its signature cannot be read")
	}
	if !bytes.Equal(cert.RawSubjectPublicKeyInfo, key.b) {
		return nil, 0, errors.New("the certificate in its signature is for another key")
	}
	if k, ok := cert.PublicKey.(*rsa.PublicKey); ok && k.N.BitLen() > longestKey {
		return nil, 0, fmt.Errorf("the key in its signature is longer than %d bits", longestKey)
	}

	known := map[uint32]bool{}
	whole = signatures.parts(func(s *cursor) {
		id := s.number()
		how, ok := algorithms[id]
		signature := s.part().b
		if !ok || err != nil {
			return
		}
		// Each one is a hash of all that is signed. No tool signs twice in the same way, and a small file could
		// have thousands of them.
		if known[id] {
			err = errDamaged
			return
		}
		known[id] = true
		h := how.hash.New()
		_, _ = h.Write(signed)
		switch {
		case !how.check(cert.PublicKey, how.hash, h.Sum(nil), signature):
			err = errors.New("its signature is not from the key that it names")
		case !bytes.Equal(all.sum(how.hash), digests[id]):
			err = errors.New("it was changed after it was signed")
		}
	})
	switch {
	case err != nil:
		return nil, 0, err
	case !whole:
		return nil, 0, errDamaged
	case len(known) == 0:
		return nil, 0, errors.New("it is signed with a kind of key that we cannot check; RSA and elliptic curves can be")
	}
	return cert, upTo, nil
}

// sums are the hashes of all that a signature covers. err is set if the file could not be read.
type sums struct {
	f    io.ReadSeeker
	size int64
	at   archive.AndroidLayout
	of   map[crypto.Hash][]byte
	err  error
}

func (s *sums) sum(h crypto.Hash) []byte {
	if s.of[h] == nil && s.err == nil {
		s.of[h], s.err = s.whole(h)
	}
	return s.of[h]
}

// whole hashes the files, the list and the end of the archive in pieces, and then those hashes.
// The end counts as if the list began where the signature does.
func (s *sums) whole(h crypto.Hash) ([]byte, error) {
	end, err := read(s.f, s.at.End, s.size-s.at.End)
	if err != nil {
		return nil, err
	}
	if len(end) < endLen {
		return nil, fmt.Errorf("apk: the end has only %d bytes", len(end))
	}
	binary.LittleEndian.PutUint32(end[16:], uint32(s.at.Signature))

	var pieces []byte
	count := uint32(0)
	each := h.New()
	head := func(mark byte, n uint32) []byte { return binary.LittleEndian.AppendUint32([]byte{mark}, n) }
	add := func(r io.Reader, size int64) error {
		for ; size > 0; size -= chunk {
			n := min(size, chunk)
			each.Reset()
			_, _ = each.Write(head(0xa5, uint32(n)))
			if _, err := io.CopyN(each, r, n); err != nil {
				return fmt.Errorf("apk: %w", err)
			}
			pieces = each.Sum(pieces)
			count++
		}
		return nil
	}
	for _, part := range []struct{ from, to int64 }{{0, s.at.Signature}, {s.at.List, s.at.End}} {
		if _, err := s.f.Seek(part.from, io.SeekStart); err != nil {
			return nil, fmt.Errorf("apk: %w", err)
		}
		if err := add(s.f, part.to-part.from); err != nil {
			return nil, err
		}
	}
	if err := add(bytes.NewReader(end), int64(len(end))); err != nil {
		return nil, err
	}
	each.Reset()
	_, _ = each.Write(head(0x5a, count))
	_, _ = each.Write(pieces)
	return each.Sum(nil), nil
}

func read(f io.ReadSeeker, from, n int64) ([]byte, error) {
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return nil, fmt.Errorf("apk: %w", err)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, fmt.Errorf("apk: %w", err)
	}
	return b, nil
}
