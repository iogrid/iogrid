package workload

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"time"
)

// leeway is how far the clocks of two machines may be apart, the same minute that
// Kubernetes itself allows for these tokens.
const leeway = time.Minute

type token struct {
	keyID, algorithm string
	content          []byte // what is signed
	signature        []byte
	claims           claims
}

type claims struct {
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
	Audience  oneOrAll `json:"aud"`
	Expires   *float64 `json:"exp"`
	NotBefore float64  `json:"nbf"`
}

func (c claims) validAt(now time.Time) bool {
	at, slack := float64(now.Unix()), leeway.Seconds()
	return at < *c.Expires+slack && at >= c.NotBefore-slack
}

// oneOrAll is a string or a list of strings.
type oneOrAll []string

func (a *oneOrAll) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = oneOrAll{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(a))
}

// parse takes a token apart. It proves nothing yet. Without an end it is none.
func parse(raw string) (token, bool) {
	if len(raw) > longest {
		return token{}, false
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return token{}, false
	}
	var piece [3][]byte
	for i, p := range parts {
		b, err := base64.RawURLEncoding.Strict().DecodeString(p)
		if err != nil {
			return token{}, false
		}
		piece[i] = b
	}
	var header struct {
		Algorithm string          `json:"alg"`
		KeyID     string          `json:"kid"`
		Critical  json.RawMessage `json:"crit"` // names what we would have to understand
	}
	t := token{content: []byte(parts[0] + "." + parts[1]), signature: piece[2]}
	if json.Unmarshal(piece[0], &header) != nil || header.KeyID == "" || header.Critical != nil ||
		json.Unmarshal(piece[1], &t.claims) != nil || t.claims.Expires == nil {
		return token{}, false
	}
	t.keyID, t.algorithm = header.KeyID, header.Algorithm
	return t, true
}

// publicKey is a key with the one algorithm that it signs with. The key decides
// that, never the token: "none" and HS256 have no key here.
type publicKey struct {
	algorithm string
	hash      crypto.Hash
	public    crypto.PublicKey
}

func (k publicKey) signed(t token) bool {
	if t.algorithm != k.algorithm {
		return false
	}
	h := k.hash.New()
	h.Write(t.content)
	digest := h.Sum(nil)
	switch public := k.public.(type) {
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(public, k.hash, digest, t.signature) == nil
	case *ecdsa.PublicKey:
		size := (public.Curve.Params().BitSize + 7) / 8
		if len(t.signature) != 2*size {
			return false
		}
		return ecdsa.Verify(public, digest, new(big.Int).SetBytes(t.signature[:size]), new(big.Int).SetBytes(t.signature[size:]))
	}
	return false
}

// jwk is a public key as the API server publishes it.
type jwk struct {
	Type      string `json:"kty"`
	ID        string `json:"kid"`
	Use       string `json:"use"`
	Algorithm string `json:"alg"`
	N, E      string // RSA
	Curve     string `json:"crv"`
	X, Y      string
}

// key returns the key, unless it is one that Kubernetes does not sign with.
func (j jwk) key() (publicKey, bool) {
	k, good := publicKey{}, false
	switch j.Type {
	case "RSA":
		k, good = j.rsa()
	case "EC":
		k, good = j.ecdsa()
	}
	good = good && j.ID != "" && (j.Use == "" || j.Use == "sig") && (j.Algorithm == "" || j.Algorithm == k.algorithm)
	return k, good
}

func (j jwk) rsa() (publicKey, bool) {
	n, err := base64.RawURLEncoding.DecodeString(j.N)
	e, err2 := base64.RawURLEncoding.DecodeString(j.E)
	if err != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
		return publicKey{}, false
	}
	public := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	return publicKey{"RS256", crypto.SHA256, public}, public.N.BitLen() >= 2048 && public.E >= 3
}

func (j jwk) ecdsa() (publicKey, bool) {
	k, curve := publicKey{}, elliptic.Curve(nil)
	switch j.Curve {
	case "P-256":
		k, curve = publicKey{algorithm: "ES256", hash: crypto.SHA256}, elliptic.P256()
	case "P-384":
		k, curve = publicKey{algorithm: "ES384", hash: crypto.SHA384}, elliptic.P384()
	case "P-521":
		k, curve = publicKey{algorithm: "ES512", hash: crypto.SHA512}, elliptic.P521()
	default:
		return publicKey{}, false
	}
	x, err := base64.RawURLEncoding.DecodeString(j.X)
	y, err2 := base64.RawURLEncoding.DecodeString(j.Y)
	if err != nil || err2 != nil {
		return publicKey{}, false
	}
	// It refuses a point that is not on the curve, and any other length.
	public, err := ecdsa.ParseUncompressedPublicKey(curve, append(append([]byte{4}, x...), y...))
	k.public = public
	return k, err == nil
}
