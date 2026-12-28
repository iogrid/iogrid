package room

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// publisher answers as GET /v1/rooms/keys does. The time of the source is the test's own.
type publisher struct {
	keys   atomic.Pointer[Keys] // nil: it answers with an error
	asked  atomic.Int32
	mu     sync.Mutex
	at     time.Time
	source *KeySource
}

func (p *publisher) now() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.at
}

func (p *publisher) wait(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at = p.at.Add(d)
}

func publish(t *testing.T, keys ...ed25519.PrivateKey) *publisher {
	t.Helper()
	p := &publisher{at: time.Unix(between, 0)}
	p.has(keys...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		p.asked.Add(1)
		keys := p.keys.Load()
		if keys == nil {
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(*keys)
	}))
	t.Cleanup(srv.Close)
	p.source = NewKeySource(srv.URL, srv.Client())
	p.source.now = p.now
	return p
}

func (p *publisher) has(private ...ed25519.PrivateKey) {
	var public []ed25519.PublicKey
	for _, key := range private {
		public = append(public, key.Public().(ed25519.PublicKey))
	}
	keys := NewKeys(public...)
	p.keys.Store(&keys)
}

// pass is a good one at the present time of the test.
func (p *publisher) pass(key ed25519.PrivateKey) string {
	now := p.now().Unix()
	return sign(aBody(map[string]any{"iat": now, "exp": now + 600}), key)
}

func (p *publisher) want(t *testing.T, text string, want error, asked int32) {
	t.Helper()
	_, err := p.source.Check(t.Context(), text, Needs{Order: anOrder})
	if !errors.Is(err, want) && err != want {
		t.Errorf("the answer is %v, want %v", err, want)
	}
	if got := p.asked.Load(); got != asked {
		t.Errorf("it has asked %d times, want %d", got, asked)
	}
}

func TestKeySource_AsksSeldom(t *testing.T) {
	p := publish(t, ourKey)
	p.want(t, "no pass", Form, 0)
	p.want(t, p.pass(ourKey), nil, 1)
	p.want(t, p.pass(ourKey), nil, 1)
	p.wait(keysFresh)
	p.want(t, p.pass(ourKey), nil, 2)
}

func TestKeySource_AnUnknownKeyIsAskedForAtOnceAndNotAgain(t *testing.T) {
	p := publish(t, ourKey)
	p.want(t, p.pass(ourKey), nil, 1)
	p.wait(keysAgain)
	p.has(ourKey, nextKey)
	p.want(t, p.pass(nextKey), nil, 2)
	for range 5 {
		p.want(t, p.pass(otherKey), Signature, 2)
	}
	p.wait(keysAgain)
	p.want(t, p.pass(otherKey), Signature, 3)
}

func TestKeySource_GoesOnForAnHourWithoutUs(t *testing.T) {
	p := publish(t, ourKey)
	p.want(t, p.pass(ourKey), nil, 1)
	p.keys.Store(nil)
	p.wait(keysLast - time.Second)
	p.want(t, p.pass(ourKey), nil, 2)
	p.wait(time.Second)
	p.want(t, p.pass(ourKey), ErrNoKeys, 2)
	p.wait(keysAgain)
	p.want(t, p.pass(ourKey), ErrNoKeys, 3)
	p.has(ourKey)
	p.wait(keysAgain)
	p.want(t, p.pass(ourKey), nil, 4)
}

// A key that we have taken away is not taken any more once we have been asked.
func TestKeySource_ForgetsAKey(t *testing.T) {
	p := publish(t, ourKey, nextKey)
	p.want(t, p.pass(ourKey), nil, 1)
	p.has(nextKey)
	p.wait(keysFresh)
	p.want(t, p.pass(ourKey), Signature, 2)
}

// An answer without a key changes nothing: it would lock everybody out.
func TestKeySource_AnEmptyAnswerIsNone(t *testing.T) {
	p := publish(t, ourKey)
	p.want(t, p.pass(ourKey), nil, 1)
	p.has()
	p.wait(keysFresh)
	p.want(t, p.pass(ourKey), nil, 2)
}

func TestKeySource_ManyAtOnceAskOnce(t *testing.T) {
	p := publish(t, ourKey)
	text := p.pass(ourKey)
	var all sync.WaitGroup
	for range 50 {
		all.Go(func() {
			if _, err := p.source.Check(t.Context(), text, Needs{Order: anOrder}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if got := p.asked.Load(); got != 1 {
		t.Errorf("it has asked %d times", got)
	}
}

// Whoever hangs up does not take the keys from the others.
func TestKeySource_SomebodyHangsUp(t *testing.T) {
	p := publish(t, ourKey)
	ctx, hangUp := context.WithCancel(t.Context())
	hangUp()
	if _, err := p.source.Check(ctx, p.pass(ourKey), Needs{Order: anOrder}); err != nil {
		t.Error(err)
	}
}

func TestKeys_LeavesOutWhatIsNoKeyOfOurs(t *testing.T) {
	raw, err := json.Marshal(NewKeys(ourKey.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	good := string(raw)
	var keys Keys
	if err := json.Unmarshal(raw, &keys); err != nil || len(keys.byID) != 1 {
		t.Fatalf("%v, %d keys", err, len(keys.byID))
	}
	id := KeyID(ourKey.Public().(ed25519.PublicKey))
	for name, bad := range map[string]string{
		"the id of another key": strings.Replace(good, id, KeyID(nextKey.Public().(ed25519.PublicKey)), 1),
		"for encryption":        strings.Replace(good, `"use":"sig"`, `"use":"enc"`, 1),
		"another curve":         strings.Replace(good, `"Ed25519"`, `"X25519"`, 1),
		"no key":                `{"keys":[]}`,
		"no set":                `[]`,
	} {
		if err := json.Unmarshal([]byte(bad), &keys); err == nil || bad == good {
			t.Errorf("%s: it was taken", name)
		}
	}
}
