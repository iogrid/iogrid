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
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestSignedBy(t *testing.T) {
	keyA, derA := newKey(t)
	keyB, derB := newKey(t)
	fromA, _ := Token(provA, keyA)
	fromB, _ := Token(provA, keyB)
	of := func(keys ...[]byte) func(string) [][]byte {
		return func(id string) [][]byte {
			if id != provA {
				t.Errorf("asked for %q", id)
			}
			return keys
		}
	}
	for name, c := range map[string]struct {
		token string
		keys  [][]byte
		want  string
	}{
		"one of two":   {fromA, [][]byte{derB, derA}, provA},
		"none of them": {fromB, [][]byte{derA, {}}, ""},
		"no key there": {fromA, nil, ""},
		"no token":     {"iog_1", [][]byte{derA}, ""},
		"half a token": {fromA[:60], [][]byte{derA}, ""},
		"empty":        {"", [][]byte{derA}, ""},
	} {
		if got := SignedBy(c.token, of(c.keys...)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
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

// remoteKeys is Remote.Key with a clock.
func remoteKeys(providersURL, serviceToken string, now func() time.Time) KeyFunc {
	r := NewRemote(providersURL, serviceToken, EveryKind)
	r.now = now
	return r.Key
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
		_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: der})
	}))
	defer srv.Close()
	ctx := context.Background()

	keys := RemoteKeys(srv.URL+"/", "s3cret", KindProgram)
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
	if _, err := RemoteKeys(srv.URL, "wrong", KindProgram)(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("wrong service token: %v", err)
	}
	if _, err := RemoteKeys("", "s3cret", KindProgram)(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("no URL: %v", err)
	}
	status = http.StatusBadGateway
	if _, err := RemoteKeys(srv.URL, "s3cret", KindProgram)(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("providers-svc in trouble: %v", err)
	}
}

// While providers-svc is away, a provider it knew a moment ago can still report
// its build. What providers-svc does answer counts at once.
func TestRemoteKeys_Outage(t *testing.T) {
	_, der := newKey(t)
	const cut, hangUp = 0, 1 // besides a real status: what happens to the call
	var (
		answer atomic.Int64
		clock  = time.Now()
		leave  context.CancelFunc
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		status := int(answer.Load())
		switch status {
		case cut:
			panic(http.ErrAbortHandler)
		case hangUp:
			leave()
			time.Sleep(50 * time.Millisecond)
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: der})
	}))
	defer srv.Close()
	ctx := context.Background()
	next := func(status int, later time.Duration) {
		answer.Store(int64(status))
		clock = clock.Add(later)
	}
	start := func() KeyFunc {
		t.Helper()
		next(http.StatusOK, 0)
		keys := remoteKeys(srv.URL, "s3cret", func() time.Time { return clock })
		if _, err := keys(ctx, provA); err != nil {
			t.Fatal(err)
		}
		return keys
	}

	for name, down := range map[string]int{"answers 503": http.StatusServiceUnavailable, "cuts the connection": cut} {
		keys := start()
		next(down, 2*time.Minute)
		if got, err := keys(ctx, provA); err != nil || string(got) != string(der) {
			t.Errorf("%s for 2 minutes: %v", name, err)
		}
		if _, err := keys(ctx, provB); err == nil || errors.Is(err, ErrInvalid) {
			t.Errorf("%s, a provider not seen before: %v", name, err)
		}
		next(down, keyMaxAge)
		if _, err := keys(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
			t.Errorf("%s for longer than keyMaxAge: %v", name, err)
		}
	}

	// It comes back and has suspended the provider meanwhile.
	keys := start()
	next(http.StatusServiceUnavailable, 2*time.Minute)
	if _, err := keys(ctx, provA); err != nil {
		t.Fatal(err)
	}
	next(http.StatusNotFound, keyRetry)
	if _, err := keys(ctx, provA); !errors.Is(err, ErrInvalid) {
		t.Errorf("suspended after an outage: %v", err)
	}
	next(http.StatusServiceUnavailable, 0)
	if _, err := keys(ctx, provA); err == nil {
		t.Error("the key of a suspended provider came back in the next outage")
	}

	// A wrong service token is a mistake of ours, not an outage.
	keys = start()
	next(http.StatusUnauthorized, 2*time.Minute)
	if _, err := keys(ctx, provA); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("401: %v", err)
	}

	// A suspended provider that hangs up during the lookup gains nothing.
	keys = start()
	gone, cancel := context.WithCancel(ctx)
	defer cancel()
	leave = cancel
	next(hangUp, 2*time.Minute)
	if _, err := keys(gone, provA); err == nil {
		t.Error("the caller hung up and was let in")
	}
	next(http.StatusNotFound, 0)
	if _, err := keys(ctx, provA); !errors.Is(err, ErrInvalid) {
		t.Errorf("suspended, after a call that hung up: %v", err)
	}
}

// providers-svc accepts the connection but never answers. A caller with the
// daemon's shortest limit, 5 s, is still served the last known key.
func TestRemoteKeys_HangingProvidersSvc(t *testing.T) {
	_, der := newKey(t)
	var hang atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hang.Load() {
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: der})
	}))
	defer srv.Close()
	clock := time.Now()
	keys := remoteKeys(srv.URL, "s3cret", func() time.Time { return clock })
	if _, err := keys(context.Background(), provA); err != nil {
		t.Fatal(err)
	}
	hang.Store(true)
	clock = clock.Add(2 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if got, err := keys(ctx, provA); err != nil || string(got) != string(der) {
		t.Errorf("a caller that waits 5 s: %v", err)
	}
}

// Its owner has removed the provider: everybody refuses it, and who asks learns the key.
func TestRemoteKeys_Removed(t *testing.T) {
	key, der := newKey(t)
	var removed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if removed.Load() {
			w.WriteHeader(http.StatusGone)
		}
		_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: der})
	}))
	defer srv.Close()
	clock := time.Now()
	keys := remoteKeys(srv.URL, "s3cret", func() time.Time { return clock })
	tok, err := Token(provA, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(context.Background(), tok, keys); err != nil {
		t.Fatal(err)
	}
	removed.Store(true)
	clock = clock.Add(keyTTL)
	_, err = Verify(context.Background(), tok, keys)
	var gone *RemovedError
	if !errors.Is(err, ErrInvalid) || !errors.As(err, &gone) || string(gone.Key) != string(der) {
		t.Errorf("removed: %v", err)
	}
	w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	if _, ok := Authenticate(w, r, keys); ok || w.Code != http.StatusUnauthorized {
		t.Errorf("removed: ok=%v code=%d, want 401", ok, w.Code)
	}
	removed.Store(false) // it has joined again
	if _, err := Verify(context.Background(), tok, keys); err != nil {
		t.Errorf("joined again: %v", err)
	}
}

// A host is set up again: its new key counts at once, and with it the old one ends here too. Wrong signatures do not
// become questions to providers-svc.
func TestRemoteKeys_SetUpAgain(t *testing.T) {
	oldKey, oldDER := newKey(t)
	newOne, newDER := newKey(t)
	wrong, _ := newKey(t)
	var calls atomic.Int64
	var again, slow, away atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if slow.Load() {
			time.Sleep(200 * time.Millisecond)
		}
		if away.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		der := oldDER
		if again.Load() {
			der = newDER
		}
		_ = json.NewEncoder(w).Encode(PublicKey{PublicKey: der, Limits: true})
	}))
	defer srv.Close()
	clock := time.Now()
	keys := remoteKeys(srv.URL, "s3cret", func() time.Time { return clock })
	token := func(key *ecdsa.PrivateKey) string {
		t.Helper()
		tok, err := Token(provA, key)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	let := func(when string, key *ecdsa.PrivateKey, want error, asks int64) {
		t.Helper()
		before := calls.Load()
		if _, err := Verify(context.Background(), token(key), keys); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", when, err, want)
		}
		if got := calls.Load() - before; got != asks {
			t.Errorf("%s: %d questions to providers-svc, want %d", when, got, asks)
		}
	}
	// atOnce sends it 20 times together, while providers-svc is slow.
	atOnce := func(when string, key *ecdsa.PrivateKey, want error) {
		t.Helper()
		slow.Store(true)
		defer slow.Store(false)
		before, tok := calls.Load(), token(key)
		var all sync.WaitGroup
		for i := range 20 {
			all.Go(func() {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if i == 0 { // hangs up, and the others learn it all the same
					time.AfterFunc(50*time.Millisecond, cancel)
				}
				if _, err := Verify(ctx, tok, keys); !errors.Is(err, want) && ctx.Err() == nil {
					t.Errorf("%s: %v, want %v", when, err, want)
				}
			})
			// It is the one that asks. A second is enough: where nobody asks, the count below says so.
			for tries := 0; i == 0 && calls.Load() == before && tries < 1000; tries++ {
				time.Sleep(time.Millisecond)
			}
		}
		all.Wait()
		if got := calls.Load() - before; got != 1 {
			t.Errorf("%s: %d questions to providers-svc, want 1", when, got)
		}
	}
	let("the program from before", oldKey, nil, 1)
	again.Store(true)
	clock = clock.Add(keyPause - time.Millisecond)
	let("the new one, in the same moment", newOne, ErrInvalid, 0)
	clock = clock.Add(time.Millisecond)
	// The daemon begins several things at once, and one of them waits ten minutes after a 401.
	atOnce("the new one", newOne, nil)
	let("the new one, after that", newOne, nil, 0)
	let("the program from before, after that", oldKey, ErrInvalid, 0)
	clock = clock.Add(keyPause)
	let("somebody", wrong, ErrInvalid, 1)
	for range 20 {
		let("somebody, over and over", wrong, ErrInvalid, 0)
	}
	clock = clock.Add(keyPause)
	atOnce("many wrong ones", wrong, ErrInvalid)

	// Nobody can say whether there is a new key: then it is no refusal.
	clock = clock.Add(keyPause)
	away.Store(true)
	let("another key in an outage", wrong, errOutage, 1)
	let("another key in an outage, once more", wrong, errOutage, 0)
	let("the known one in an outage", newOne, nil, 0)
	away.Store(false)
	clock = clock.Add(keyPause)
	let("another key after the outage", wrong, ErrInvalid, 1)
	let("the known one after the outage", newOne, nil, 0)
}

// A stream asks whether its key still counts. The minute of the cache must not answer for the key from before.
func TestNewest(t *testing.T) {
	oldKey, oldDER := newKey(t)
	newOne, newDER := newKey(t)
	var again, away atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		der := oldDER
		if again.Load() {
			der = newDER
		}
		if away.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(PublicKey{PublicKey: der, Limits: true})
	}))
	defer srv.Close()
	clock := time.Now()
	keys := remoteKeys(srv.URL, "s3cret", func() time.Time { return clock })
	old, _ := Token(provA, oldKey)
	fresh, _ := Token(provA, newOne)
	ctx := context.Background()
	still := func(when, token string, want error) {
		t.Helper()
		if _, err := Verify(Newest(ctx), token, keys); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", when, err, want)
		}
	}
	if _, err := Verify(ctx, old, keys); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(keyPause)
	still("nothing has happened", old, nil)
	again.Store(true)
	clock = clock.Add(keyPause)
	if _, err := Verify(ctx, old, keys); err != nil {
		t.Errorf("a new call, by the cache: %v", err)
	}
	away.Store(true)
	still("nobody can say", old, errOutage)
	away.Store(false)
	clock = clock.Add(keyPause)
	still("the machine was set up again", old, ErrInvalid)
	still("its new program", fresh, nil)
	if _, err := Verify(ctx, old, keys); !errors.Is(err, ErrInvalid) {
		t.Errorf("a new call after that: %v", err)
	}
}

// Whoever waits for an answer that is none, like a 429, must not hear that his credential is wrong: the program then
// waits ten minutes.
func TestRemoteKeys_AnAnswerThatIsNone(t *testing.T) {
	_, oldDER := newKey(t)
	newOne, _ := newKey(t)
	var odd atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if odd.Load() {
			time.Sleep(100 * time.Millisecond)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(PublicKey{PublicKey: oldDER, Limits: true})
	}))
	defer srv.Close()
	clock := time.Now()
	keys := remoteKeys(srv.URL, "s3cret", func() time.Time { return clock })
	tok, _ := Token(provA, newOne)
	if _, err := Verify(context.Background(), tok, keys); !errors.Is(err, ErrInvalid) {
		t.Fatalf("decided: %v", err)
	}
	clock = clock.Add(keyPause)
	odd.Store(true)
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() {
			if _, err := Verify(context.Background(), tok, keys); err == nil || errors.Is(err, ErrInvalid) {
				t.Errorf("not decided: %v", err)
			}
		})
	}
	all.Wait()
}

// A provider that an administrator has stopped by hand still connects, and what the last answer said of
// it counts as long as its key does.
func TestRemote_Held(t *testing.T) {
	held, down := true, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: []byte("key"), Held: held})
	}))
	defer srv.Close()
	clock := time.Now()
	r := NewRemote(srv.URL, "s3cret", EveryKind)
	r.now = func() time.Time { return clock }
	const id = "11111111-1111-4111-8111-111111111111"
	if r.Held(id) {
		t.Error("nobody has asked yet")
	}
	is := func(when string, want bool) {
		t.Helper()
		if key, err := r.Key(context.Background(), id); err != nil || string(key) != "key" || r.Held(id) != want {
			t.Errorf("%s: %q, %v, held %v; want %v", when, key, err, r.Held(id), want)
		}
	}
	is("stopped", true)
	held = false
	is("within the minute", true)
	down, clock = true, clock.Add(keyTTL)
	is("without an answer", true)
	down, clock = false, clock.Add(keyRetry)
	is("it works again", false)
}

// Whoever gives a provider something new asks again, within the minute too.
func TestRemote_HeldNow(t *testing.T) {
	const ok = http.StatusOK
	held, code, asked := false, ok, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: []byte("key"), Held: held})
	}))
	defer srv.Close()
	clock := time.Now()
	r := NewRemote(srv.URL, "s3cret", EveryKind)
	r.now = func() time.Time { return clock }
	const id = "11111111-1111-4111-8111-111111111111"
	is := func(when string, answers int, says, want bool, questions int) {
		t.Helper()
		code, held = answers, says
		before := asked
		if got := r.HeldNow(context.Background(), id); got != want || asked-before != questions {
			t.Errorf("%s: %v after %d questions; want %v after %d", when, got, asked-before, want, questions)
		}
	}
	const down = http.StatusServiceUnavailable
	is("an outage at the start stops nobody", down, false, false, 1)
	is("it works", ok, false, false, 1)
	is("paused a moment later", ok, true, true, 1)
	if !r.Held(id) {
		t.Error("the last answer counts for Held too")
	}
	is("an outage: the last answer", down, false, true, 1)
	is("and nobody waits for it each time", down, false, true, 0)
	if key, err := r.Key(context.Background(), id); err != nil || string(key) != "key" {
		t.Errorf("its key: %q, %v", key, err)
	}
	clock = clock.Add(keyRetry)
	is("it goes on", ok, false, false, 1)
	is("removed", http.StatusGone, false, true, 1)
	is("nobody knows it", http.StatusNotFound, false, true, 1)
	r.url = "http://127.0.0.1:1"
	is("nobody is there, and there is no last answer", ok, true, false, 0)
}
