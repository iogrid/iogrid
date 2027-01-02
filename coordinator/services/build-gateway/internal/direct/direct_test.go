package direct

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// The table of section 3 of the contract, from both ends.
func TestBetween(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want how
	}{
		{"usual", "usual", straight}, {"usual", "hard", straight}, {"", "hard", straight}, {"", "", straight}, {"hard", "hard", over},
		{"none", "usual", not}, {"none", "hard", not}, {"none", "none", not}, {"none", "", not}, {"what", "usual", not}, {"what", "hard", not},
	} {
		for _, six := range [][2]bool{{}, {true, false}, {true, true}} {
			want := c.want
			if six[0] && six[1] {
				want = straight
			}
			a, b := network{c.a, six[0]}, network{c.b, six[1]}
			if got, back := between(a, b), between(b, a); got != want || back != want {
				t.Errorf("%+v and %+v: %d and %d, want %d", a, b, got, back, want)
			}
		}
	}
}

func TestVPN(t *testing.T) {
	answer := `{"computers":[{"id":"a","key":"k","reach":"hard","v6":true,"customers":true},{"id":"b"}]}`
	status := http.StatusOK
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, "t") {
			t.Error("it does not show who it is")
		}
		switch r.URL.String() {
		case "/internal/v1/vpn/way/computers?id=a&id=b", "/internal/v1/vpn/way/carriers":
		default:
			t.Errorf("it asks for %s", r.URL)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer s.Close()
	v, err := NewVPN(s.URL+"/", svcauth.Transport("t", nil))
	if err != nil {
		t.Fatal(err)
	}
	all, err := v.Computers(t.Context(), []string{"a", "b"})
	if want := []Here{{"a", "k", network{"hard", true}, true}, {ID: "b"}}; err != nil || !slices.Equal(all, want) {
		t.Errorf("%+v, %v", all, err)
	}
	answer = `{"free":3}`
	if n, err := v.Carriers(t.Context()); err != nil || n != 3 {
		t.Errorf("%d, %v", n, err)
	}
	status = http.StatusServiceUnavailable
	if _, err := v.Carriers(t.Context()); err == nil {
		t.Error("503 is an answer")
	}
	status, answer = http.StatusOK, "x"
	if _, err := v.Computers(t.Context(), []string{"a", "b"}); err == nil {
		t.Error("x is an answer")
	}
	for _, wrong := range []string{"", "vpn-svc:8080", "ftp://vpn-svc", "http://"} {
		if _, err := NewVPN(wrong, nil); err == nil {
			t.Errorf("%q is an address", wrong)
		}
	}
}

func putKey(t *testing.T, dir, name string, key any) {
	t.Helper()
	kind, marshal := "PRIVATE KEY", x509.MarshalPKCS8PrivateKey
	if _, ok := key.(ed25519.PublicKey); ok {
		kind, marshal = "PUBLIC KEY", x509.MarshalPKIXPublicKey
	}
	raw, err := marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: raw}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func edKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func aPass() shared.Pass {
	now := time.Now().Truncate(time.Second).UTC()
	return shared.Pass{JTI: strings.Repeat("a", 32), Signs: [32]byte{1}, From: [32]byte{2}, To: [32]byte{3}, ToID: strings.Repeat("d", 32), Kind: "ai", Run: strings.Repeat("b", 32), For: strings.Repeat("c", 32), Most: 20, Issued: now, Expires: now.Add(shared.Longest)}
}

// A key goes out of use without a pass that nobody takes: the next one is known before it signs, the one before is
// known after it, and a folder that cannot be read changes nothing.
func TestTheKeyChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		oldPublic, old := edKey(t)
		nextPublic, next := edKey(t)
		putKey(t, dir, "current.pem", old)
		putKey(t, dir, "next.pem", nextPublic)
		s, err := NewSigner(dir, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		go s.Run(t.Context())
		before, err := s.Sign(aPass())
		if err != nil {
			t.Fatal(err)
		}
		known := s.Public() // a computer keeps them for a day
		if _, err := known.Check(before, time.Now()); err != nil || len(known) != 2 {
			t.Errorf("%v with %d keys", err, len(known))
		}
		putKey(t, dir, "current.pem", next)
		putKey(t, dir, "previous.pem", oldPublic)
		time.Sleep(readAgain + time.Second)
		after, err := s.Sign(aPass())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := known.Check(after, time.Now()); err != nil {
			t.Errorf("who knows the keys from before does not take the new pass: %v", err)
		}
		if _, err := s.Public().Check(before, time.Now()); err != nil {
			t.Errorf("the pass from before is not taken any more: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "current.pem"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(readAgain)
		if text, err := s.Sign(aPass()); err != nil || len(s.Public()) != 2 {
			t.Errorf("%q, %v", text, err)
		}
	})
}

func TestTheFolderOfTheKeys(t *testing.T) {
	public, private := edKey(t)
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, make := range map[string]func(dir string){
		"nothing":                 func(string) {},
		"the public half alone":   func(dir string) { putKey(t, dir, "current.pem", public) },
		"a key of another kind":   func(dir string) { putKey(t, dir, "current.pem", curve) },
		"a next one that is none": func(dir string) { putKey(t, dir, "current.pem", private); putKey(t, dir, "next.pem", curve) },
	} {
		dir := t.TempDir()
		make(dir)
		if _, err := NewSigner(dir, slog.New(slog.DiscardHandler)); err == nil {
			t.Errorf("%s: it signs", name)
		}
	}
	dir := t.TempDir()
	putKey(t, dir, "current.pem", private)
	s, err := NewSigner(dir, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{"%v", "%+v", "%#v", "%x"} {
		text := fmt.Sprintf(form, s) + fmt.Sprintf(form, &Passes{Signer: s})
		if strings.Contains(text, fmt.Sprintf("%x", private.Seed())) || strings.Contains(text, strings.Trim(fmt.Sprint(private.Seed()), "[]")) {
			t.Errorf("%s prints the key", form)
		}
	}
}
