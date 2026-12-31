package testflight

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Key is a key of a customer for the App Store Connect API. It is printed as "[an Apple key]" in every form, so that no log
// and no error can have it.
type Key struct {
	id      string // what Apple calls it; the only part that anybody sees again
	issuer  string // of a team key; empty for the key of one person
	private *ecdsa.PrivateKey
}

// Format covers every way to print one.
func (Key) Format(to fmt.State, _ rune) { _, _ = io.WriteString(to, "[an Apple key]") }

// MarshalJSON is for a log that writes JSON.
func (Key) MarshalJSON() ([]byte, error) { return []byte(`"[an Apple key]"`), nil }

// Kind is "team" or "individual", in Apple's words.
func (k *Key) Kind() string {
	if k.issuer == "" {
		return "individual"
	}
	return "team"
}

// WrongKey says which part of a key cannot be right, in words for its owner. It quotes nothing: somebody may have put the
// key where another part belongs.
type WrongKey struct{ Field, Message string }

func (w *WrongKey) Error() string { return w.Field + " " + w.Message }

var (
	keyIDForm  = regexp.MustCompile(`^[A-Za-z0-9]{8,20}$`)
	issuerForm = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

// NewKey takes the parts of a key as Apple gives them. private is the content of the .p8 file, or that as base64.
func NewKey(id, issuer, private string) (*Key, error) {
	id, issuer = strings.TrimSpace(id), strings.ToLower(strings.TrimSpace(issuer))
	switch {
	case !keyIDForm.MatchString(id):
		return nil, &WrongKey{"key_id", "is the ID that App Store Connect shows beside the key, ten letters and digits"}
	case issuer != "" && !issuerForm.MatchString(issuer):
		return nil, &WrongKey{"issuer_id", "is the issuer ID that App Store Connect shows above the team keys, such as 57246542-96fe-1a63-e053-0824d011072a; leave it out for an individual key"}
	}
	parsed := parsePrivate(private)
	if parsed == nil {
		return nil, &WrongKey{"private_key", "is the whole content of the file AuthKey_….p8 that Apple gave you once"}
	}
	return &Key{id: id, issuer: issuer, private: parsed}, nil
}

// parsePrivate returns nil if text is no key: the errors of the parsers can quote it.
func parsePrivate(text string) *ecdsa.PrivateKey {
	if raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), "")); err == nil {
		text = string(raw)
	}
	block, _ := pem.Decode([]byte(strings.TrimSpace(text)))
	if block == nil {
		return nil
	}
	return p256(block.Bytes)
}

func p256(pkcs8 []byte) *ecdsa.PrivateKey {
	found, err := x509.ParsePKCS8PrivateKey(pkcs8)
	if key, is := found.(*ecdsa.PrivateKey); err == nil && is && key.Curve == elliptic.P256() {
		return key
	}
	return nil
}

const (
	tokenLife  = 10 * time.Minute // Apple takes up to 20
	clockSlack = 30 * time.Second // our clock may be a little fast
)

// token is what Apple takes for the key, for some minutes. The key itself is never sent.
func (k *Key) token(now time.Time) (string, error) {
	part := func(v map[string]any) string {
		raw, _ := json.Marshal(v) // texts and numbers
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	claims := map[string]any{"iat": now.Add(-clockSlack).Unix(), "exp": now.Add(tokenLife).Unix(), "aud": "appstoreconnect-v1"}
	if k.issuer == "" {
		claims["sub"] = "user"
	} else {
		claims["iss"] = k.issuer
	}
	text := part(map[string]any{"alg": "ES256", "kid": k.id, "typ": "JWT"}) + "." + part(claims)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, k.private, sum[:])
	if err != nil {
		return "", errors.New("testflight: the key signs nothing")
	}
	var signature [64]byte // r and s, 32 bytes each: RFC 7518, 3.4
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return text + "." + base64.RawURLEncoding.EncodeToString(signature[:]), nil
}

// sealer encrypts the keys for our database, with AES-256-GCM. Each is bound to its workspace and its ID: a row that is copied
// to another workspace cannot be opened there.
type sealer struct{ aead cipher.AEAD }

// newSealer takes the setting with which the service encrypts what customers give it. The key here is another one than those
// that builds, programs and phones make of it.
func newSealer(setting string) (*sealer, error) {
	if len(setting) < 32 {
		return nil, errors.New("testflight: the key for customers' secrets needs at least 32 characters")
	}
	sum := sha256.Sum256([]byte("apple keys " + setting))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead}, nil
}

// inside is what is encrypted.
type inside struct {
	Issuer  string `json:"issuer,omitempty"`
	Private []byte `json:"private"` // PKCS #8
}

func boundTo(workspaceID, keyID string) []byte { return []byte(workspaceID + "\x00" + keyID) }

func (s *sealer) seal(workspaceID string, k *Key) ([]byte, error) {
	private, err := x509.MarshalPKCS8PrivateKey(k.private)
	if err != nil {
		return nil, errors.New("testflight: the key cannot be written down")
	}
	plain, err := json.Marshal(inside{k.issuer, private})
	if err != nil {
		return nil, errors.New("testflight: the key cannot be written down")
	}
	nonce := make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce) // it never fails
	return s.aead.Seal(nonce, nonce, plain, boundTo(workspaceID, k.id)), nil
}

// open is called by the one that uploads, and by nobody who answers a request.
func (s *sealer) open(workspaceID, keyID string, sealed []byte) (*Key, error) {
	unreadable := errors.New("testflight: a stored key cannot be read; was BUILD_GATEWAY_SECRETS_KEY changed?")
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return nil, unreadable
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], boundTo(workspaceID, keyID))
	if err != nil {
		return nil, unreadable
	}
	var in inside
	if json.Unmarshal(plain, &in) != nil {
		return nil, unreadable
	}
	private := p256(in.Private)
	if private == nil {
		return nil, unreadable
	}
	return &Key{id: keyID, issuer: in.Issuer, private: private}, nil
}
