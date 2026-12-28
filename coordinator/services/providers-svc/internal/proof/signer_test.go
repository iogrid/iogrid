package proof

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/room"
)

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func put(t *testing.T, dir, name string, key any) {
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

func newSigner(t *testing.T) (*Signer, string) {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, "current.pem", newKey(t))
	s, err := NewSigner(dir, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func signOne(t *testing.T, s *Signer) string {
	t.Helper()
	now := time.Now()
	text, err := s.Sign(room.Pass{ID: newID(), From: now, Until: now.Add(room.Longest), Order: anOrder, Run: aRun, Level: room.Standard, Version: "0.1.10", Room: roomKey})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// The three steps of the contract, section 7. At each one, a door that has the keys of the step before and one
// that has just read them take every pass that is not over.
func TestSigner_AChangeOfTheKeyWithoutAnOutage(t *testing.T) {
	s, dir := newSigner(t)
	oldKey := newKey(t)
	next := newKey(t)
	var passes []string
	before := room.Keys{}
	step := func(name string, change func()) {
		t.Helper()
		change()
		if err := s.read(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		passes = append(passes, signOne(t, s))
		doors := []room.Keys{s.Public()}
		if len(passes) > 1 {
			doors = append(doors, before)
		}
		for i, keys := range doors {
			for _, text := range passes[max(0, len(passes)-2):] {
				if _, err := keys.Check(text, room.Needs{Order: anOrder}, time.Now()); err != nil {
					t.Errorf("%s: door %d: %v", name, i, err)
				}
			}
		}
		before = s.Public()
	}
	remove := func(name string) {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	step("the old key", func() { put(t, dir, "current.pem", oldKey) })
	step("1", func() { put(t, dir, "next.pem", next) })
	step("2", func() {
		put(t, dir, "current.pem", next)
		put(t, dir, "previous.pem", oldKey.Public())
	})
	step("3", func() { remove("next.pem"); remove("previous.pem") })
	if _, err := s.Public().Check(passes[0], room.Needs{Order: anOrder}, time.Now()); err != room.Signature {
		t.Errorf("a pass of the old key, when that is gone: %v", err)
	}
}

func TestSigner_KeysThatCannotBeRead(t *testing.T) {
	s, dir := newSigner(t)
	good, err := os.ReadFile(filepath.Join(dir, "current.pem"))
	if err != nil {
		t.Fatal(err)
	}
	text := signOne(t, s)
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(){
		"nothing there":         func() { _ = os.Remove(filepath.Join(dir, "current.pem")) },
		"no PEM":                func() { _ = os.WriteFile(filepath.Join(dir, "current.pem"), []byte("a secret word"), 0o600) },
		"half of a file":        func() { _ = os.WriteFile(filepath.Join(dir, "current.pem"), good[:len(good)/2], 0o600) },
		"the public half":       func() { put(t, dir, "current.pem", newKey(t).Public()) },
		"another kind of key":   func() { put(t, dir, "current.pem", other) },
		"a broken previous one": func() { _ = os.WriteFile(filepath.Join(dir, "previous.pem"), []byte("a secret word"), 0o600) },
	} {
		if err := os.WriteFile(filepath.Join(dir, "current.pem"), good, 0o600); err != nil {
			t.Fatal(err)
		}
		change()
		err := s.read()
		if err == nil {
			t.Errorf("%s: it was taken", name)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error has what is in the file: %v", name, err)
		}
		if _, err := NewSigner(dir, slog.New(slog.DiscardHandler)); err == nil {
			t.Errorf("%s: a service began with it", name)
		}
		// The one from before goes on.
		if _, err := s.Public().Check(text, room.Needs{Order: anOrder}, time.Now()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		signOne(t, s)
	}
}

func TestSigner_ReadsAgainEveryMinute(t *testing.T) {
	s, dir := newSigner(t)
	next := newKey(t)
	synctest.Test(t, func(t *testing.T) {
		go s.Run(t.Context())
		put(t, dir, "current.pem", next)
		time.Sleep(readAgain + time.Second)
		synctest.Wait()
		text := signOne(t, s)
		if _, err := room.NewKeys(next.Public().(ed25519.PublicKey)).Check(text, room.Needs{Order: anOrder}, time.Now()); err != nil {
			t.Errorf("the new key does not sign: %v", err)
		}
	})
}

// Whatever prints a signer, or an office with one, does not print the key.
func TestSigner_PrintsNoKey(t *testing.T) {
	s, dir := newSigner(t)
	key := newKey(t)
	put(t, dir, "current.pem", key)
	if err := s.read(); err != nil {
		t.Fatal(err)
	}
	office := New(runs{}, nil, nil, s)
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d", "%q"} {
		fmt.Fprintf(&out, verb+"\n"+verb+"\n"+verb+"\n", s, *office, struct{ s any }{office}) //nolint:govet // on purpose: a mistake in a log line
	}
	slog.New(slog.NewTextHandler(&out, nil)).Info("x", "signer", s, "office", office)
	slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "signer", s, "office", office)
	raw, _ := json.Marshal([]any{s, office})
	out.Write(raw)
	seed := key.Seed()
	for name, form := range map[string]string{
		"hex":     hex.EncodeToString(seed),
		"base64":  base64.StdEncoding.EncodeToString(seed)[:40],
		"b64url":  base64.RawURLEncoding.EncodeToString(seed),
		"numbers": strings.Trim(fmt.Sprintf("%d", seed), "[]"),
		"go":      strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%#v", seed), "[]byte{"), "}"),
		"text":    string(seed),
	} {
		if strings.Contains(out.String(), form) {
			t.Errorf("the key was printed as %s", name)
		}
	}
	if out.Len() < 1000 {
		t.Errorf("nothing was printed: %s", out.String())
	}
}
