// Package tokens centralises every random-number / cryptographic-hash /
// JWT operation in identity-svc. Keeping these primitives in one place
// makes them easy to audit and stub out in tests.
package tokens

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/hkdf"
)

// Random32 returns 32 cryptographically random bytes encoded as a URL-safe
// base64 string (no padding). Used for refresh tokens and magic-link
// tokens — both are opaque blobs, never re-derivable from the public DB.
func Random32() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("crypto/rand: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// SHA256Hex returns hex-encoded SHA-256 of the input. Used to hash refresh
// tokens and magic-link tokens before storage so a DB compromise cannot
// replay outstanding credentials.
func SHA256Hex(in string) string {
	sum := sha256.Sum256([]byte(in))
	return hex.EncodeToString(sum[:])
}

// PKCEVerifier returns a 32-byte URL-safe random string suitable as a PKCE
// `code_verifier` per RFC 7636 §4.1.
func PKCEVerifier() (string, error) {
	return Random32()
}

// PKCEChallengeS256 derives the S256 PKCE challenge from a verifier
// (base64-url(sha256(verifier))).
func PKCEChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// --- JWT signer -----------------------------------------------------------

// Signer signs access tokens with one key. Verify takes the tokens of that key
// and of the others it was given, and Keys has the public half of all of them
// for the services that check tokens (gateway-bff), so a change of the key signs
// nobody out.
type Signer struct {
	key       crypto.Signer
	method    jwt.SigningMethod
	keyID     string
	accepted  map[string]crypto.PublicKey // by key id
	issuer    string
	audience  []string
	ttlAccess time.Duration
}

// SignerConfig captures everything Signer needs at boot. The signing key comes
// either from Secret or from the two files.
type SignerConfig struct {
	Secret         string // a random text; the key is derived from it
	PrivateKeyPath string
	PublicKeyPath  string
	KeyID          string // of the key in the files

	// Keys that do not sign, only verify: the one before a change, or the next
	// one while not every replica has it yet.
	PreviousSecret  string
	VerifyOnlyPaths []string // "<key id>=<file with an RSA public key>"

	Issuer         string
	Audience       []string
	AccessTokenTTL time.Duration
}

// NewSigner returns a ready signer. Key files are PEM-encoded RSA keys.
func NewSigner(cfg SignerConfig) (*Signer, error) {
	s := &Signer{
		accepted:  map[string]crypto.PublicKey{},
		issuer:    cfg.Issuer,
		audience:  cfg.Audience,
		ttlAccess: cfg.AccessTokenTTL,
	}
	var pub crypto.PublicKey
	switch files := cfg.PrivateKeyPath != "" || cfg.PublicKeyPath != ""; {
	case cfg.Secret != "" && files:
		return nil, errors.New("tokens: JWT_SIGNING_SECRET is set together with key files (JWT_PRIVATE_KEY_PATH, JWT_PUBLIC_KEY_PATH) or JWT_KEYPAIR_AUTOGEN: remove one of them")
	case cfg.Secret != "":
		key, err := deriveKey(cfg.Secret)
		if err != nil {
			return nil, fmt.Errorf("tokens: JWT_SIGNING_SECRET: %w", err)
		}
		s.key, pub, s.keyID = key, key.Public(), thumbprint(key)
	case cfg.PrivateKeyPath == "" || cfg.PublicKeyPath == "":
		return nil, errors.New("tokens: set JWT_SIGNING_SECRET, or both JWT_PRIVATE_KEY_PATH and JWT_PUBLIC_KEY_PATH")
	default:
		privBytes, err := os.ReadFile(cfg.PrivateKeyPath)
		if err != nil {
			return nil, fmt.Errorf("read private key %q: %w", cfg.PrivateKeyPath, err)
		}
		priv, err := jwt.ParseRSAPrivateKeyFromPEM(privBytes)
		if err != nil {
			return nil, fmt.Errorf("parse private key: %w", err)
		}
		if pub, err = readPublicKey(cfg.PublicKeyPath); err != nil {
			return nil, err
		}
		s.key, s.keyID = priv, cfg.KeyID
	}
	s.method = methodFor(pub)
	s.accepted[s.keyID] = pub

	if cfg.PreviousSecret != "" {
		key, err := deriveKey(cfg.PreviousSecret)
		if err != nil {
			return nil, fmt.Errorf("tokens: JWT_PREVIOUS_SIGNING_SECRET: %w", err)
		}
		s.accepted[thumbprint(key)] = key.Public()
	}
	for _, entry := range cfg.VerifyOnlyPaths {
		keyID, path, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || keyID == "" {
			return nil, errors.New("tokens: an entry of JWT_VERIFIER_PUBLIC_KEY_PATHS is not <key id>=<path>")
		}
		if _, taken := s.accepted[keyID]; taken {
			return nil, fmt.Errorf("tokens: two keys have the id %q: a new key needs a new JWT_KEY_ID", keyID)
		}
		key, err := readPublicKey(path)
		if err != nil {
			return nil, err
		}
		s.accepted[keyID] = key
	}
	return s, nil
}

func readPublicKey(path string) (*rsa.PublicKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read public key %q: %w", path, err)
	}
	key, err := jwt.ParseRSAPublicKeyFromPEM(b)
	if err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}
	return key, nil
}

const (
	// derivationLabel must never change: it is part of every derived key.
	derivationLabel = "iogrid identity-svc access token signing key, Ed25519, v1"
	minSecretLength = 32
)

// deriveKey makes the signing key out of a random text, always the same one out
// of the same text (HKDF-SHA256, RFC 5869).
func deriveKey(secret string) (ed25519.PrivateKey, error) {
	if n := utf8.RuneCountInString(secret); n < minSecretLength {
		return nil, fmt.Errorf("it has %d characters, but at least %d random ones are needed", n, minSecretLength)
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := io.ReadFull(hkdf.New(sha256.New, []byte(secret), nil, []byte(derivationLabel)), seed); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// thumbprint is the key id of a derived key (RFC 7638), so a new secret has a
// new id without another setting.
func thumbprint(key ed25519.PrivateKey) string {
	x := base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	sum := sha256.Sum256([]byte(`{"crv":"Ed25519","kty":"OKP","x":"` + x + `"}`))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// methodFor returns the one algorithm that goes with a kind of key. The header
// of a token does not choose it.
func methodFor(key crypto.PublicKey) jwt.SigningMethod {
	if _, ok := key.(ed25519.PublicKey); ok {
		return jwt.SigningMethodEdDSA
	}
	return jwt.SigningMethodRS256
}

// EnsureAutogenKeypair mints a fresh RSA-2048 keypair and writes both
// PEM files (PKCS#8 private + PKIX public) under dir. Returns the
// concrete file paths. Intended for dev / e2e boot where mounting a
// real Secret is unwanted; callers should log a loud warning and
// document that tokens do not survive pod restart.
//
// dir is created with 0700 if missing. The PEM files are written with
// 0600 / 0644 respectively. If dir lives on a tmpfs (e.g. an emptyDir
// medium=Memory mount) the keys never touch persistent storage.
func EnsureAutogenKeypair(dir string) (privPath, pubPath string, err error) {
	if dir == "" {
		dir = "/tmp/jwt-keys"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("create %s: %w", dir, err)
	}
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", fmt.Errorf("rsa.GenerateKey: %w", err)
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", fmt.Errorf("marshal pkcs8 private: %w", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return "", "", fmt.Errorf("marshal pkix public: %w", err)
	}
	privPath = filepath.Join(dir, "jwt_autogen.key")
	pubPath = filepath.Join(dir, "jwt_autogen.pub")
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})
	if err := os.WriteFile(privPath, privPEM, 0o600); err != nil {
		return "", "", fmt.Errorf("write %s: %w", privPath, err)
	}
	if err := os.WriteFile(pubPath, pubPEM, 0o644); err != nil {
		return "", "", fmt.Errorf("write %s: %w", pubPath, err)
	}
	return privPath, pubPath, nil
}

// NewSignerFromKeys is the test-friendly constructor that accepts an
// in-memory RSA key instead of disk paths.
func NewSignerFromKeys(priv *rsa.PrivateKey, keyID, issuer string, audience []string, ttl time.Duration) *Signer {
	return &Signer{
		key:       priv,
		method:    jwt.SigningMethodRS256,
		keyID:     keyID,
		accepted:  map[string]crypto.PublicKey{keyID: &priv.PublicKey},
		issuer:    issuer,
		audience:  audience,
		ttlAccess: ttl,
	}
}

// AccessClaims is the structured payload for our access token.
// Mirrors the JwtClaims proto so downstream services can deserialize
// uniformly.
//
// SolanaAddresses carries the base58-encoded Solana wallets bound to
// this user via SIWS. Downstream services (billing-svc payout queue,
// providers-svc payout routing) read the claim directly to avoid a
// round-trip to identity-svc on every authenticated request.
type AccessClaims struct {
	jwt.RegisteredClaims
	Identifiers     []string `json:"identifiers,omitempty"`
	PrimaryEmail    string   `json:"primary_email,omitempty"`
	Roles           []string `json:"roles,omitempty"`
	StepUp          bool     `json:"step_up,omitempty"`
	SolanaAddresses []string `json:"solana_addresses,omitempty"`
}

// IssueAccessToken signs a fresh access token for the given user/session.
// solanaAddresses carries the base58-encoded Solana wallets bound to
// the user via SIWS (see internal/siws/); pass nil when none are bound.
func (s *Signer) IssueAccessToken(userID, sessionID uuid.UUID, primaryEmail string, roles, identifiers []string, stepUp bool, solanaAddresses []string) (string, time.Time, error) {
	now := time.Now().UTC()
	exp := now.Add(s.ttlAccess)
	claims := AccessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			Issuer:    s.issuer,
			Audience:  jwt.ClaimStrings(s.audience),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        sessionID.String(),
		},
		Identifiers:     identifiers,
		PrimaryEmail:    primaryEmail,
		Roles:           roles,
		StepUp:          stepUp,
		SolanaAddresses: solanaAddresses,
	}
	t := jwt.NewWithClaims(s.method, claims)
	t.Header["kid"] = s.keyID
	tok, err := t.SignedString(s.key)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign access token: %w", err)
	}
	return tok, exp, nil
}

// Verify validates the token and returns the parsed claims. Returns an
// error if the signature is invalid, the token is expired, or the
// issuer/audience do not match.
func (s *Signer) Verify(token string) (*AccessClaims, error) {
	claims := &AccessClaims{}
	tok, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		key, ok := s.accepted[kid]
		if !ok {
			return nil, fmt.Errorf("unknown key id %q", kid)
		}
		if t.Method != methodFor(key) {
			return nil, fmt.Errorf("unexpected alg: %v", t.Method.Alg())
		}
		return key, nil
	}, jwt.WithIssuer(s.issuer))
	if err != nil {
		return nil, err
	}
	if !tok.Valid {
		return nil, errors.New("token invalid")
	}
	return claims, nil
}

// JWK is a public key as RFC 7517 writes it, of type RSA or OKP (RFC 8037).
type JWK struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
}

// Keys returns every key that Verify accepts, for the JWKS endpoint.
func (s *Signer) Keys() []JWK {
	keys := make([]JWK, 0, len(s.accepted))
	for _, kid := range slices.Sorted(maps.Keys(s.accepted)) {
		k := JWK{Kid: kid, Alg: methodFor(s.accepted[kid]).Alg(), Use: "sig"}
		switch pub := s.accepted[kid].(type) {
		case *rsa.PublicKey:
			k.Kty = "RSA"
			k.N = base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
			k.E = base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
		case ed25519.PublicKey:
			k.Kty, k.Crv, k.X = "OKP", "Ed25519", base64.RawURLEncoding.EncodeToString(pub)
		}
		keys = append(keys, k)
	}
	return keys
}

// KeyID exposes the kid header used when signing.
func (s *Signer) KeyID() string { return s.keyID }
