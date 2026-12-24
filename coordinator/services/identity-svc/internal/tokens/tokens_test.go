package tokens

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// freshSigner mints an in-memory RSA key + Signer for tests.
func freshSigner(t *testing.T) *Signer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen rsa: %v", err)
	}
	return NewSignerFromKeys(priv, "test", "https://test.iogrid.org", []string{"gateway-bff"}, 15*time.Minute)
}

func TestRandom32_ReturnsURLSafeBase64(t *testing.T) {
	a, err := Random32()
	if err != nil {
		t.Fatalf("Random32: %v", err)
	}
	if len(a) < 32 {
		t.Fatalf("Random32 too short: %d", len(a))
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("Random32 returned non-URL-safe chars: %q", a)
	}
	b, _ := Random32()
	if a == b {
		t.Fatalf("Random32 returned same value twice (entropy bug?)")
	}
}

func TestSHA256Hex_IsStable(t *testing.T) {
	got := SHA256Hex("hello")
	const want = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got != want {
		t.Fatalf("SHA256Hex(hello) = %q, want %q", got, want)
	}
}

func TestPKCEChallengeS256_MatchesRFC7636Vectors(t *testing.T) {
	// Vector from RFC 7636 §A.3.
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	got := PKCEChallengeS256(verifier)
	const want = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got != want {
		t.Fatalf("PKCEChallengeS256 = %q, want %q", got, want)
	}
}

func TestSigner_RoundTrip(t *testing.T) {
	signer := freshSigner(t)
	userID := uuid.New()
	sessionID := uuid.New()
	tok, exp, err := signer.IssueAccessToken(userID, sessionID, "alice@example.com",
		[]string{"USER_ROLE_PROVIDER"}, []string{"google"}, false, nil)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	if exp.Before(time.Now()) {
		t.Fatalf("expiry %v is in the past", exp)
	}
	claims, err := signer.Verify(tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims.Subject != userID.String() {
		t.Errorf("Subject = %q, want %q", claims.Subject, userID.String())
	}
	if claims.PrimaryEmail != "alice@example.com" {
		t.Errorf("PrimaryEmail = %q", claims.PrimaryEmail)
	}
	if claims.StepUp {
		t.Errorf("StepUp = true, want false")
	}
}

func TestSigner_VerifyRejectsTampered(t *testing.T) {
	signer := freshSigner(t)
	tok, _, _ := signer.IssueAccessToken(uuid.New(), uuid.New(), "x@x.x", nil, nil, false, nil)
	// Flip a byte in the payload section.
	bad := tok[:len(tok)-5] + "AAAAA"
	if _, err := signer.Verify(bad); err == nil {
		t.Fatalf("Verify accepted tampered token")
	}
}

func TestEnsureAutogenKeypair_WritesUsableKeys(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jwt-keys")

	privPath, pubPath, err := EnsureAutogenKeypair(dir)
	if err != nil {
		t.Fatalf("EnsureAutogenKeypair: %v", err)
	}
	if privPath == "" || pubPath == "" {
		t.Fatalf("EnsureAutogenKeypair returned empty paths: %q, %q", privPath, pubPath)
	}

	// Both files exist, PEM-shaped, correct mode.
	privBytes, err := os.ReadFile(privPath)
	if err != nil {
		t.Fatalf("read priv: %v", err)
	}
	if !strings.Contains(string(privBytes), "PRIVATE KEY") {
		t.Errorf("priv PEM missing header: %q", privBytes[:60])
	}
	pubBytes, err := os.ReadFile(pubPath)
	if err != nil {
		t.Fatalf("read pub: %v", err)
	}
	if !strings.Contains(string(pubBytes), "PUBLIC KEY") {
		t.Errorf("pub PEM missing header: %q", pubBytes[:60])
	}

	// NewSigner against the autogen paths round-trips a token.
	signer, err := NewSigner(SignerConfig{
		PrivateKeyPath: privPath,
		PublicKeyPath:  pubPath,
		KeyID:          "autogen",
		Issuer:         "https://test.iogrid.org",
		Audience:       []string{"gateway-bff"},
		AccessTokenTTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewSigner against autogen keypair: %v", err)
	}
	tok, _, err := signer.IssueAccessToken(uuid.New(), uuid.New(), "x@x.x", nil, nil, false, nil)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	if _, err := signer.Verify(tok); err != nil {
		t.Fatalf("Verify against autogen keypair: %v", err)
	}
}

func TestEnsureAutogenKeypair_RegeneratesOnEachCall(t *testing.T) {
	// Each call writes a fresh keypair — verifies we don't accidentally
	// hand back stale keys when the autogen dir already has files.
	dir := t.TempDir()
	priv1, _, err := EnsureAutogenKeypair(dir)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	bytes1, _ := os.ReadFile(priv1)

	priv2, _, err := EnsureAutogenKeypair(dir)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	bytes2, _ := os.ReadFile(priv2)

	if string(bytes1) == string(bytes2) {
		t.Errorf("EnsureAutogenKeypair returned identical private key on second call — autogen must be ephemeral")
	}
}

const (
	secretA = "0123456789abcdefghijklmnopqrstuv" // 32 characters
	secretB = "vutsrqponmlkjihgfedcba9876543210"
)

func newSigner(t *testing.T, cfg SignerConfig) *Signer {
	t.Helper()
	cfg.Issuer, cfg.AccessTokenTTL = "https://test.iogrid.org", time.Minute
	s, err := NewSigner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func issue(t *testing.T, s *Signer) string {
	t.Helper()
	tok, _, err := s.IssueAccessToken(uuid.New(), uuid.New(), "x@x.x", nil, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// The key must be the same after every start and in every later release, or all
// users are signed out.
func TestDerivedKeyNeverChanges(t *testing.T) {
	s := newSigner(t, SignerConfig{Secret: secretA})
	// Computed with another implementation (Python's cryptography).
	const (
		wantKid = "_WviWZ80rTk_BZeg9Qk90m6UdMku0waXgCR7NAFtGvg"
		wantX   = "YLNNNhK05-ANGUwFQc0KHFURAytqVVaiR4lXJ2QFGDo"
	)
	if k := s.Keys(); len(k) != 1 || k[0].Kid != wantKid || k[0].X != wantX || s.KeyID() != wantKid ||
		k[0].Kty != "OKP" || k[0].Crv != "Ed25519" || k[0].Alg != "EdDSA" {
		t.Errorf("the key is %+v", k)
	}
	if newSigner(t, SignerConfig{Secret: secretB}).KeyID() == wantKid {
		t.Error("another text gives the same key")
	}
}

func TestSigningKeyHasOneSource(t *testing.T) {
	priv, pub, err := EnsureAutogenKeypair(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]SignerConfig{
		"none":           {},
		"both":           {Secret: secretA, PrivateKeyPath: priv, PublicKeyPath: pub},
		"half a pair":    {PrivateKeyPath: priv},
		"short":          {Secret: secretA[1:]},
		"short in bytes": {Secret: strings.Repeat("é", 31)},
		"short previous": {Secret: secretA, PreviousSecret: "short"},
		"same id twice":  {PrivateKeyPath: priv, PublicKeyPath: pub, KeyID: "a", VerifyOnlyPaths: []string{"a=" + pub}},
		"path alone":     {Secret: secretA, VerifyOnlyPaths: []string{pub}},
	} {
		s, err := NewSigner(cfg)
		if err == nil {
			t.Errorf("%s: accepted, key %s", name, s.KeyID())
		} else if strings.Contains(err.Error(), secretA[1:]) {
			t.Errorf("%s: the error has the secret in it", name)
		}
	}
}

// From key files to a secret and from one secret to the next: the tokens of the
// key before stay good as long as it is given as a previous one.
func TestChangeOfTheKey(t *testing.T) {
	priv, pub, err := EnsureAutogenKeypair(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := newSigner(t, SignerConfig{PrivateKeyPath: priv, PublicKeyPath: pub, KeyID: "primary"})
	first := newSigner(t, SignerConfig{Secret: secretA, VerifyOnlyPaths: []string{"primary=" + pub}})
	second := newSigner(t, SignerConfig{Secret: secretB, PreviousSecret: secretA})
	for _, c := range []struct {
		name     string
		from, by *Signer
		ok       bool
	}{
		{"files by files", files, files, true},
		{"files by first", files, first, true},
		{"first by first", first, first, true},
		{"first by second", first, second, true},
		{"second by second", second, second, true},
		{"files by second", files, second, false},
		{"second by first", second, first, false},
	} {
		if _, err := c.by.Verify(issue(t, c.from)); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if n := len(second.Keys()); n != 2 {
		t.Errorf("%d keys are published during the change, want 2", n)
	}
}

// A token cannot choose how it is checked.
func TestVerifyTakesOnlyTheAlgorithmOfTheKey(t *testing.T) {
	path, pub, err := EnsureAutogenKeypair(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := newSigner(t, SignerConfig{PrivateKeyPath: path, PublicKeyPath: pub, KeyID: "primary"})
	derived := newSigner(t, SignerConfig{Secret: secretA})
	for _, c := range []struct {
		name   string
		by     *Signer
		method jwt.SigningMethod
		key    any
		ok     bool
	}{
		{"its own algorithm", files, jwt.SigningMethodRS256, files.key, true},
		{"another RSA algorithm", files, jwt.SigningMethodPS256, files.key, false},
		{"another hash", files, jwt.SigningMethodRS512, files.key, false},
		{"its own algorithm", derived, jwt.SigningMethodEdDSA, derived.key, true},
		{"public key as a shared secret", derived, jwt.SigningMethodHS256, []byte(derived.key.Public().(ed25519.PublicKey)), false},
		{"no signature", derived, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, false},
	} {
		tok := jwt.NewWithClaims(c.method, jwt.MapClaims{"iss": "https://test.iogrid.org", "exp": time.Now().Add(time.Minute).Unix()})
		tok.Header["kid"] = c.by.keyID
		raw, err := tok.SignedString(c.key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.by.Verify(raw); (err == nil) != c.ok {
			t.Errorf("%s (%s): %v", c.name, c.method.Alg(), err)
		}
	}
}
