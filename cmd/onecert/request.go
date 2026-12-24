package main

import (
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
)

// distribution is Apple's word for the only kind that this program orders: Apple Distribution.
const distribution = "DISTRIBUTION"

// request is the signing request of the file: a public key, signed by the private one that belongs
// to it. The private key stays where it was made.
type request struct {
	key *rsa.PublicKey
	der []byte
	sum string // SHA-256 of the public key: whoever has the private one can compute the same
}

// readRequest wants a file with one signing request and nothing else. What it says never quotes the
// file or its name: somebody may have taken the wrong one.
func readRequest(name string) (*request, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, errors.New("--request names no file that can be read")
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil {
		return nil, errors.New("--request names no file that can be read")
	}
	if len(raw) > 64<<10 { // what stands behind that, nobody has looked at
		return nil, errors.New("the file of --request is too long for one signing request")
	}
	if bytes.Contains(bytes.ToUpper(raw), []byte("PRIVATE KEY")) {
		return nil, errors.New("the file of --request holds a private key. This program never needs one, and nothing was sent. Leave the key where it was made and give only the request")
	}
	raw = bytes.TrimSpace(raw)
	block, rest := pem.Decode(raw)
	if block == nil || len(rest) > 0 || !bytes.HasPrefix(raw, []byte("-----BEGIN ")) || bytes.Count(raw, []byte("-----BEGIN ")) != 1 || len(block.Headers) > 0 ||
		block.Type != "CERTIFICATE REQUEST" && block.Type != "NEW CERTIFICATE REQUEST" {
		return nil, errors.New("the file of --request is not one signing request (PEM, BEGIN CERTIFICATE REQUEST) and nothing else")
	}
	found, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, errors.New("the signing request cannot be read")
	}
	key, is := found.PublicKey.(*rsa.PublicKey)
	if !is || key.N.BitLen() != 2048 {
		return nil, errors.New("the key of the signing request is not RSA with 2048 bits, and Apple takes nothing else for this kind")
	}
	if found.CheckSignature() != nil {
		return nil, errors.New("the signing request is not signed by its own key, so nobody shows that he has that key")
	}
	sum := sha256.Sum256(found.RawSubjectPublicKeyInfo)
	return &request{key: key, der: found.Raw, sum: hex.EncodeToString(sum[:])}, nil
}

// order is what Apple gets: the request, written anew, and the kind.
func (r *request) order() []byte {
	raw, _ := json.Marshal(map[string]any{"data": map[string]any{"type": "certificates", "attributes": map[string]string{ // texts only
		"certificateType": distribution,
		"csrContent":      string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: r.der})),
	}}})
	return raw
}
