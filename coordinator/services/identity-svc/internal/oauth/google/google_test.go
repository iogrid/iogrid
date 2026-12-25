package google

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
)

func TestWithoutAClientGoogleIsOff(t *testing.T) {
	c, err := New(Config{RedirectURL: "http://localhost/callback"}, nil)
	if err != nil || c != nil {
		t.Fatalf("New: %v, %v", c, err)
	}
	if _, err := c.Start(context.Background(), "/"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Start: %v", err)
	}
	if _, err := c.Complete(context.Background(), "code", "state"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Complete: %v", err)
	}
	if _, err := New(Config{ClientID: "id", RedirectURL: "http://localhost/callback"}, nil); err == nil {
		t.Error("a client id without its secret is a mistake, not a choice")
	}
}

// Google is asked at the first sign-in, more than once if need be, and a sign-in
// that failed because of that can be repeated.
func TestDiscoveryOnUse(t *testing.T) {
	calls, failures := 0, discoveryTries+1
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls <= failures {
			http.Error(w, "away", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"jwks_uri":%q}`, srv.URL, srv.URL+"/keys")
	}))
	defer srv.Close()
	c, err := New(Config{ClientID: "id", ClientSecret: "secret", RedirectURL: "http://localhost/callback"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.issuer = srv.URL
	ctx := context.Background()
	started, err := c.Start(ctx, "/")
	if err != nil || calls != 0 {
		t.Fatalf("Start: %v, and %d calls to Google", err, calls)
	}
	if _, err := c.Complete(ctx, "code", started.State); !errors.Is(err, ErrUnavailable) || calls != discoveryTries {
		t.Fatalf("Complete while Google is away: %v after %d calls", err, calls)
	}
	if _, err := c.store.pop(ctx, started.State); err != nil {
		t.Errorf("the sign-in cannot be repeated: %v", err)
	}
	for range 2 {
		if _, err := c.idTokenVerifier(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls != failures+1 {
		t.Errorf("%d calls, want %d: one failure more, one success, and no call after that", calls, failures+1)
	}
}

// A store that is away and a Google that is away say nothing about the caller. A
// state that nobody knows and a code that Google refuses do.
func TestWhatIsNoFaultOfTheCaller(t *testing.T) {
	answer, says := http.StatusBadRequest, `{"error":"invalid_grant"}`
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			w.Header().Set("Content-Type", "application/json") // as Google does
			w.WriteHeader(answer)
			_, _ = fmt.Fprint(w, says)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"jwks_uri":%q}`, srv.URL, srv.URL+"/keys")
	}))
	defer srv.Close()
	ctx := context.Background()
	valkey := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	defer func() { _ = valkey.Close() }()
	client := func(r *redis.Client) *Client {
		c, err := New(Config{ClientID: "id", ClientSecret: "secret", RedirectURL: "http://localhost/callback"}, r)
		if err != nil {
			t.Fatal(err)
		}
		c.issuer = srv.URL
		c.oauthConfig.Endpoint = oauth2.Endpoint{TokenURL: srv.URL + "/token", AuthStyle: oauth2.AuthStyleInParams}
		return c
	}
	refused := func(what string, c *Client, state string, want bool) {
		t.Helper()
		if _, err := c.Complete(ctx, "code", state); err == nil || errors.Is(err, ErrUnavailable) == want {
			t.Errorf("%s: %v; is it about the caller? want %v", what, err, want)
		}
	}
	c := client(nil)
	started := func() string {
		t.Helper()
		s, err := c.Start(ctx, "/")
		if err != nil {
			t.Fatal(err)
		}
		return s.State
	}
	refused("a state that nobody knows", c, "state", true)
	refused("a code that Google refuses", c, started(), true)
	says = `{"error":"invalid_client"}`
	refused("Google does not know us", c, started(), false)
	answer, says = http.StatusBadGateway, "{}"
	refused("Google is away", c, started(), false)
	srv.Config.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	refused("Google hangs up", c, started(), false)

	away := client(valkey)
	away.verifier.Store(c.verifier.Load())
	refused("the store of the states is away", away, "state", false)
}

func TestMemoryStateStore_RoundTrip(t *testing.T) {
	store := newMemoryStateStore()
	want := pendingState{CodeVerifier: "abc", ReturnTo: "/x", Nonce: "n"}
	if err := store.put(context.Background(), "key1", want, time.Minute); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := store.pop(context.Background(), "key1")
	if err != nil {
		t.Fatalf("pop: %v", err)
	}
	if got.CodeVerifier != want.CodeVerifier || got.ReturnTo != want.ReturnTo || got.Nonce != want.Nonce {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	// Second pop must fail — single-use.
	if _, err := store.pop(context.Background(), "key1"); err == nil {
		t.Fatalf("second pop should fail")
	}
}

func TestMemoryStateStore_ExpiredEntryRejected(t *testing.T) {
	store := newMemoryStateStore()
	store.put(context.Background(), "k", pendingState{}, time.Nanosecond)
	time.Sleep(2 * time.Millisecond)
	if _, err := store.pop(context.Background(), "k"); err == nil {
		t.Fatalf("expired entry should not pop")
	}
}

func TestS256Challenge_RFCVector(t *testing.T) {
	// RFC 7636 §A.3 reference.
	got := s256Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
	const want = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got != want {
		t.Fatalf("s256Challenge mismatch: got %q want %q", got, want)
	}
}

func TestRandString_NonEmptyAndDistinct(t *testing.T) {
	a, err := randString(16)
	if err != nil {
		t.Fatalf("randString: %v", err)
	}
	if a == "" {
		t.Fatalf("randString returned empty")
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("randString returned non-URL-safe chars: %q", a)
	}
	b, _ := randString(16)
	if a == b {
		t.Fatalf("randString returned same value twice")
	}
}

func TestDefaultScopes_IncludesOpenID(t *testing.T) {
	scopes := DefaultScopes()
	if len(scopes) < 3 {
		t.Fatalf("expected >=3 scopes, got %v", scopes)
	}
	var hasOpenID, hasEmail, hasUserEmails bool
	for _, s := range scopes {
		switch {
		case s == "openid":
			hasOpenID = true
		case s == "email":
			hasEmail = true
		case strings.Contains(s, "user.emails.read"):
			hasUserEmails = true
		}
	}
	if !hasOpenID || !hasEmail || !hasUserEmails {
		t.Fatalf("missing required scopes: %v", scopes)
	}
}
