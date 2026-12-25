package apk

import (
	"crypto/ecdsa"
	curves "crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"
)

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
	number := func(n uint32) []byte { return binary.LittleEndian.AppendUint32(nil, n) }
	part := func(parts ...[]byte) []byte {
		all := slices.Concat(parts...)
		return append(number(uint32(len(all))), all...)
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
