package workload

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// stand is an API server without a network, on the clock of synctest.
type stand struct {
	mu    sync.Mutex
	ids   []string
	err   error
	takes time.Duration
	looks int
}

func (s *stand) read(ctx context.Context) (published, error) {
	s.mu.Lock()
	s.looks++
	ids, err, takes := s.ids, s.err, s.takes
	s.mu.Unlock()
	select {
	case <-time.After(takes):
	case <-ctx.Done():
		return published{}, ctx.Err()
	}
	if err != nil {
		return published{}, err
	}
	p := published{issuer: "issuer", namespace: "ns", keys: map[string]publicKey{}}
	for _, id := range ids {
		p.keys[id] = publicKey{algorithm: id}
	}
	return p, nil
}

func (s *stand) set(err error, takes time.Duration, ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err, s.takes, s.ids = err, takes, ids
}

func (s *stand) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.looks
}

func newStand(ids ...string) (*stand, *cluster) {
	s := &stand{ids: ids, takes: 10 * time.Millisecond}
	return s, &cluster{read: s.read, log: slog.New(slog.DiscardHandler)}
}

func mustKnow(t *testing.T, c *cluster, id string) {
	t.Helper()
	if p, k, err := c.key(id, true); err != nil || k.algorithm != id || p.issuer != "issuer" {
		t.Fatalf("key %q: %v %v", id, k, err)
	}
}

// A key that the cluster has just begun to use is asked for once, by however many
// calls, and the call that brings it is not taken for a wrong one.
func TestNewKeyIsFetchedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, c := newStand("a")
		mustKnow(t, c, "a")
		time.Sleep(pause)
		s.set(nil, time.Second, "a", "b")
		if _, _, err := c.key("b", false); !errors.Is(err, errNotYet) {
			t.Errorf("a call that must not wait: %v", err)
		}
		var all sync.WaitGroup
		for range 200 {
			all.Go(func() { mustKnow(t, c, "b") })
		}
		all.Wait()
		mustKnow(t, c, "a")
		if n := s.count(); n != 2 {
			t.Errorf("the API server was asked %d times, want twice: once for each key", n)
		}
	})
}

// Whoever sends tokens with ever new key ids does not make us ask for each.
func TestFloodOfUnknownKeysIsNoFloodOfFetches(t *testing.T) {
	for name, failure := range map[string]error{"readable": nil, "unreadable": errors.New("away")} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, c := newStand("a")
				s.set(failure, 10*time.Millisecond, "a")
				start, i := time.Now(), 0
				var all sync.WaitGroup
				for time.Since(start) < time.Minute {
					for range 20 {
						i++
						id := fmt.Sprint("unknown-", i)
						all.Go(func() {
							if _, _, err := c.key(id, true); err == nil || errors.Is(err, errNoSuchKey) != (failure == nil) {
								t.Errorf("%s: %v", id, err)
							}
						})
					}
					time.Sleep(20 * time.Millisecond)
				}
				all.Wait()
				if n, most := s.count(), int(time.Minute/pause)+1; n < 2 || n > most {
					t.Errorf("the API server was asked %d times in a minute by %d calls, want at most %d", n, i, most)
				}
			})
		})
	}
}

// A service goes on with the keys that it has while the API server is away or
// slow, and a call with a known key never waits for it.
func TestKnownKeyNeedsNoAPIServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, c := newStand("a")
		mustKnow(t, c, "a")
		s.set(nil, time.Hour, "a")
		for range 50 {
			time.Sleep(time.Minute)
			before := time.Now()
			mustKnow(t, c, "a")
			if waited := time.Since(before); waited != 0 {
				t.Fatalf("it waited %s", waited)
			}
		}
		if n := s.count(); n < 3 {
			t.Errorf("the API server was asked %d times: keys that are never read again hide one that was taken out", n)
		}
		time.Sleep(fetchTime)
	})
}

func TestKeyThatWasTakenOutIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, c := newStand("a", "b")
		mustKnow(t, c, "b")
		s.set(nil, 10*time.Millisecond, "a")
		time.Sleep(keep)
		mustKnow(t, c, "b") // this call brings the new look
		time.Sleep(time.Second)
		if _, _, err := c.key("b", true); !errors.Is(err, errNoSuchKey) {
			t.Errorf("the key still counts: %v", err)
		}
		mustKnow(t, c, "a")
	})
}

// An API server that never answers holds a check for the time of one look.
func TestAPIServerThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, c := newStand("a")
		s.set(nil, time.Hour, "a")
		before := time.Now()
		if _, _, err := c.key("a", true); !errors.Is(err, context.DeadlineExceeded) || time.Since(before) != fetchTime {
			t.Errorf("after %s: %v", time.Since(before), err)
		}
		if _, _, err := c.key("a", true); err == nil || time.Since(before) != fetchTime {
			t.Errorf("the next one waits too: %s, %v", time.Since(before), err)
		}
		s.set(nil, 0, "a")
		time.Sleep(pause)
		mustKnow(t, c, "a")
	})
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Kubernetes signs with RSA or one of three curves. Each key has one algorithm.
func TestKeysOfACluster(t *testing.T) {
	content := []byte("header.claims")
	for algorithm, curve := range map[string]elliptic.Curve{"ES256": elliptic.P256(), "ES384": elliptic.P384(), "ES512": elliptic.P521()} {
		private, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		point, err := private.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		size := len(point) / 2
		j := jwk{Type: "EC", ID: "k", Use: "sig", Algorithm: algorithm, Curve: curve.Params().Name, X: b64(point[1 : 1+size]), Y: b64(point[1+size:])}
		k, good := j.key()
		if !good || k.algorithm != algorithm {
			t.Fatalf("%s: %v %v", algorithm, k, good)
		}
		h := k.hash.New()
		h.Write(content)
		r, s, err := ecdsa.Sign(rand.Reader, private, h.Sum(nil))
		if err != nil {
			t.Fatal(err)
		}
		signature := append(r.FillBytes(make([]byte, size)), s.FillBytes(make([]byte, size))...)
		if !k.signed(token{algorithm: algorithm, content: content, signature: signature}) {
			t.Errorf("%s: a good signature is refused", algorithm)
		}
		for name, bad := range map[string]token{
			"other algorithm": {algorithm: "RS256", content: content, signature: signature},
			"other content":   {algorithm: algorithm, content: []byte("header.other"), signature: signature},
			"cut off":         {algorithm: algorithm, content: content, signature: signature[:size]},
			"none":            {algorithm: algorithm, content: content},
			"zeros":           {algorithm: algorithm, content: content, signature: make([]byte, 2*size)},
		} {
			if k.signed(bad) {
				t.Errorf("%s: %s is accepted", algorithm, name)
			}
		}
		for name, change := range map[string]func(*jwk){
			"no id":            func(j *jwk) { j.ID = "" },
			"to encrypt":       func(j *jwk) { j.Use = "enc" },
			"other algorithm":  func(j *jwk) { j.Algorithm = "HS256" },
			"unknown curve":    func(j *jwk) { j.Curve = "secp256k1" },
			"unknown type":     func(j *jwk) { j.Type = "oct" },
			"not on the curve": func(j *jwk) { j.Y = j.X },
			"half a point":     func(j *jwk) { j.Y = "" },
		} {
			other := j
			change(&other)
			if _, good := other.key(); good {
				t.Errorf("%s: a key %s is accepted", algorithm, name)
			}
		}
	}

	small, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	n := small.N.Bytes()
	if _, good := (jwk{Type: "RSA", ID: "k", N: b64(n), E: "AQAB"}).key(); !good {
		t.Error("a key of 2048 bits is refused")
	}
	for name, j := range map[string]jwk{
		"1024 bits":           {Type: "RSA", ID: "k", N: b64(n[:128]), E: "AQAB"},
		"exponent 1":          {Type: "RSA", ID: "k", N: b64(n), E: b64(big.NewInt(1).Bytes())},
		"exponent too long":   {Type: "RSA", ID: "k", N: b64(n), E: "AQABAQAB"},
		"signs with PS256":    {Type: "RSA", ID: "k", N: b64(n), E: "AQAB", Algorithm: "PS256"},
		"no modulus":          {Type: "RSA", ID: "k", E: "AQAB"},
		"modulus is no value": {Type: "RSA", ID: "k", N: "***", E: "AQAB"},
	} {
		if _, good := j.key(); good {
			t.Errorf("RSA: a key with %s is accepted", name)
		}
	}
}

func TestHourly(t *testing.T) {
	var h hourly
	now := time.Now()
	for i, want := range []struct {
		kind  string
		after time.Duration
		calls int
		due   bool
	}{
		{"a", 0, 1, true}, {"a", time.Second, 0, false}, {"b", time.Second, 1, true}, {"a", time.Minute, 0, false},
		{"a", time.Hour, 3, true}, {"a", 61 * time.Minute, 0, false}, {"a", 3 * time.Hour, 2, true},
	} {
		if n, due := h.due(want.kind, now.Add(want.after)); n != want.calls || due != want.due {
			t.Errorf("%d: %d %v, want %+v", i, n, due, want)
		}
	}
}
