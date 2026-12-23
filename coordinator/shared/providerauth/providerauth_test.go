package providerauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	provA = "11111111-1111-4111-8111-111111111111"
	provB = "22222222-2222-4222-8222-222222222222"
)

func newKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return k, der
}

func TestVerify(t *testing.T) {
	keyA, derA := newKey(t)
	keyB, derB := newKey(t)
	keys := func(_ context.Context, id string) ([]byte, error) {
		switch id {
		case provA:
			return derA, nil
		case provB:
			return derB, nil
		}
		return nil, ErrInvalid
	}
	tok, err := Token(provA, keyA)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := Verify(context.Background(), tok, keys); err != nil || id != provA {
		t.Fatalf("own token: %q, %v", id, err)
	}
	signedByB, _ := Token(provA, keyB)
	for name, bad := range map[string]string{
		"nothing":                     "",
		"another scheme":              "iog_0123456789",
		"no signature":                "iogridp1." + provA + ".",
		"signature is not hex":        "iogridp1." + provA + ".zz",
		"A's signature under B's id":  strings.Replace(tok, provA, provB, 1),
		"A's id signed with B's key":  signedByB,
		"unknown provider":            strings.Replace(tok, provA, "33333333-3333-4333-8333-333333333333", 1),
		"id that is not a plain uuid": strings.Replace(tok, provA, "../"+provA, 1),
	} {
		if id, err := Verify(context.Background(), bad, keys); !errors.Is(err, ErrInvalid) || id != "" {
			t.Errorf("%s: %q, %v", name, id, err)
		}
	}
}

// The same format made without this package: OpenSSL signed the message with a
// key that no longer exists. The daemon signs with ring, in Rust.
func TestVerifyForeignSignature(t *testing.T) {
	const (
		pub = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAElcGDRVEH8efjMF3f0iobpsq1WYIv8vsViclJq+llzdVSaCF3xXYCgyVfyKhRvtGUZgxa7TGUoacWcNabDzmOgQ=="
		tok = "iogridp1." + provA + ".30440220695e6f0b87e0ca196aaff8a3f44d3427852ff6fe5f3fe12a34f31ed595c093d8" +
			"0220522ad9ff27cee33823905c48c54e3b3d377227f78222749a285e66d57936b100"
	)
	id, err := Verify(context.Background(), tok, func(context.Context, string) ([]byte, error) {
		return base64.StdEncoding.DecodeString(pub)
	})
	if err != nil || id != provA {
		t.Fatalf("%q, %v", id, err)
	}
}

func TestAuthenticateStatus(t *testing.T) {
	key, _ := newKey(t)
	tok, _ := Token(provA, key)
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"refused provider":       {ErrInvalid, http.StatusUnauthorized},
		"key lookup not working": {errors.New("down"), http.StatusServiceUnavailable},
	} {
		w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		if _, ok := Authenticate(w, r, func(context.Context, string) ([]byte, error) { return nil, c.err }); ok || w.Code != c.want {
			t.Errorf("%s: ok=%v code=%d, want %d", name, ok, w.Code, c.want)
		}
	}
}

func TestRemoteKeys(t *testing.T) {
	_, der := newKey(t)
	calls, status := 0, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !svcauth.Allowed(r, "s3cret") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/internal/v1/providers/"+provA+"/public-key" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(PublicKey{PublicKey: der})
	}))
	defer srv.Close()
	ctx := context.Background()

	keys := RemoteKeys(srv.URL+"/", "s3cret")
	for i := 0; i < 2; i++ {
		if got, err := keys(ctx, provA); err != nil || string(got) != string(der) {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	if calls != 1 {
		t.Errorf("%d calls for two lookups, want 1", calls)
	}
	if _, err := keys(ctx, provB); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown provider: %v", err)
	}
	// Whatever else goes wrong must not look like a refusal, and must not pass.
	if _, err := RemoteKeys(srv.URL, "wrong")(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("wrong service token: %v", err)
	}
	if _, err := RemoteKeys("", "s3cret")(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("no URL: %v", err)
	}
	status = http.StatusBadGateway
	if _, err := RemoteKeys(srv.URL, "s3cret")(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("providers-svc in trouble: %v", err)
	}
}
