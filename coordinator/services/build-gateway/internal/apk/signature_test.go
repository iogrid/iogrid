package apk

import (
	"crypto"
	"crypto/ecdsa"
	curves "crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"
)

func number(n uint32) []byte { return binary.LittleEndian.AppendUint32(nil, n) }

// part has its length in front.
func part(parts ...[]byte) []byte {
	all := slices.Concat(parts...)
	return append(number(uint32(len(all))), all...)
}

// signedWith is a block of a signature (v2) that names a key for RSA of so many bits. Its signature is right for nobody.
func signedWith(t *testing.T, bits int) []byte {
	t.Helper()
	n := new(big.Int).Lsh(big.NewInt(1), uint(bits-1))
	low, err := rand.Int(rand.Reader, n)
	if err != nil {
		t.Fatal(err)
	}
	n.Or(n, low).SetBit(n, 0, 1)
	key := &rsa.PublicKey{N: n, E: 1<<31 - 1}
	other, err := ecdsa.GenerateKey(curves.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Example"}, NotAfter: time.Now().AddDate(30, 0, 0)}
	cert, err := x509.CreateCertificate(rand.Reader, c, c, key, other)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	const pkcs1WithSHA256 = 0x0103
	signature := make([]byte, (bits+7)/8)
	signature[len(signature)-1] = 2
	signed := slices.Concat(part(part(number(pkcs1WithSHA256), part(make([]byte, 32)))), part(part(cert)), part())
	return part(part(part(signed), part(part(number(pkcs1WithSHA256), part(signature))), part(public)))
}

// The time for a key grows with the square of its length: one that fills a whole block takes more than an hour, and
// all that time it holds a place that others wait for.
func TestVerifyLooksAtTheLengthOfTheKeyFirst(t *testing.T) {
	const wrong = "its signature is not from the key that it names"
	for bits, want := range map[int]string{4096: wrong, 16384: wrong, 131072: "the key in its signature is longer than 16384 bits"} {
		t.Run(fmt.Sprint(bits), func(t *testing.T) {
			b := signedWith(t, bits)
			from := time.Now()
			if _, err := verify(b, false, &sums{}); err == nil || err.Error() != want {
				t.Errorf("a block of %d KB, after %v: %v", len(b)>>10, time.Since(from), err)
			}
		})
	}
}

// One signer has one signature of each kind. Each more would be a hash of all that he has signed.
func TestVerifyTakesASignatureOfAKindOnce(t *testing.T) {
	key, err := ecdsa.GenerateKey(curves.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Example"}, NotAfter: time.Now().AddDate(30, 0, 0)}
	cert, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	const withSHA256, withSHA512 = 0x0201, 0x0202
	file := map[crypto.Hash][]byte{crypto.SHA256: make([]byte, 32), crypto.SHA512: make([]byte, 64)}
	signed := slices.Concat(part(part(number(withSHA256), part(file[crypto.SHA256])), part(number(withSHA512), part(file[crypto.SHA512]))), part(part(cert)), part())
	signature := func(id uint32, sum []byte) []byte {
		s, err := ecdsa.SignASN1(rand.Reader, key, sum)
		if err != nil {
			t.Fatal(err)
		}
		return part(number(id), part(s))
	}
	short, long := sha256.Sum256(signed), sha512.Sum512(signed)
	one, other := signature(withSHA256, short[:]), signature(withSHA512, long[:])
	for name, c := range map[string]struct {
		signatures [][]byte
		want       error
	}{
		"one":                {[][]byte{one}, nil},
		"one of each kind":   {[][]byte{one, other}, nil},
		"one of them twice":  {[][]byte{one, other, one}, errDamaged},
		"another, same kind": {[][]byte{one, signature(withSHA256, short[:])}, errDamaged},
	} {
		if _, err := verify(part(part(part(signed), part(c.signatures...), part(public))), false, &sums{of: file}); err != c.want {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
