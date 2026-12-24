package workload

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// inTime makes calls of web to a receiver on the clock of synctest. look is what the
// API server does when it is asked. It returns the log lines of the receiver.
func inTime(t *testing.T, key *rsa.PrivateKey, look func() error, calls func(call func(end time.Duration))) []string {
	t.Helper()
	var out bytes.Buffer
	known := published{issuer: "issuer", namespace: "ns", keys: map[string]publicKey{"k": {"RS256", crypto.SHA256, &key.PublicKey}}}
	read := func(context.Context) (published, error) { return known, look() }
	rc := &Receiver{
		name: "intime", log: slog.New(slog.NewJSONHandler(&out, nil)), accounts: map[string]string{Web: Web},
		cluster: &cluster{read: read, log: slog.New(slog.DiscardHandler)}, waiting: make(chan struct{}, 8),
	}
	calls(func(end time.Duration) {
		content := b64([]byte(`{"alg":"RS256","kid":"k"}`)) + "." + b64(fmt.Appendf(nil,
			`{"iss":"issuer","sub":"system:serviceaccount:ns:web","aud":"iogrid/intime","exp":%d}`, time.Now().Add(end).Unix()))
		digest := sha256.Sum256([]byte(content))
		signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(Header, content+"."+b64(signature))
		rc.Count(r, Web)
	})
	time.Sleep(time.Minute)
	synctest.Wait()
	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// A token is judged as of the call. It may expire while the check waits for the keys.
func TestTimeOfTheCall(t *testing.T) {
	key := newKey(t)
	synctest.Test(t, func(t *testing.T) {
		lines := inTime(t, key, func() error { time.Sleep(3 * time.Second); return nil }, func(call func(time.Duration)) {
			call(time.Second - leeway)
			call(-leeway)
		})
		if len(lines) != 2 || !strings.Contains(strings.Join(lines, "\n"), `"caller":"web","result":"ok"`) ||
			!strings.Contains(strings.Join(lines, "\n"), `"caller":"web","result":"time"`) {
			t.Errorf("want one call in time and one too late, got %q", lines)
		}
	})
}

// What is judged by an old list is called so, and goes on naming the caller.
func TestStaleKeys(t *testing.T) {
	key := newKey(t)
	synctest.Test(t, func(t *testing.T) {
		var away atomic.Bool
		look := func() error {
			if away.Load() {
				return errors.New("away")
			}
			return nil
		}
		lines := inTime(t, key, look, func(call func(time.Duration)) {
			call(time.Minute)
			time.Sleep(9 * time.Minute)
			away.Store(true)
			call(time.Minute)
			time.Sleep(time.Minute)
			call(time.Minute)
			time.Sleep(time.Second)
			call(-time.Hour)
			time.Sleep(time.Hour)
			call(time.Minute)
		})
		want := []string{`"caller":"web","result":"ok","calls":1`, `"caller":"web","result":"stale","calls":1`,
			`"caller":"web","result":"time","calls":1`, `"caller":"unknown","result":"keys","calls":1`}
		if len(lines) != len(want) {
			t.Fatalf("want %d lines, got %q", len(want), lines)
		}
		for i := range want {
			if !strings.Contains(lines[i], want[i]) {
				t.Errorf("line %d: want %s, got %s", i, want[i], lines[i])
			}
		}
	})
}
