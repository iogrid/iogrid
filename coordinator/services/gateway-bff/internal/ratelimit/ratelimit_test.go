package ratelimit

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

func TestLimiter_AllowAndExhaust(t *testing.T) {
	l := New(10, 3, time.Minute)
	now := time.Unix(0, 0)
	l.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		ok, _ := l.Allow("k1")
		if !ok {
			t.Fatalf("allow %d: want true", i)
		}
	}
	ok, retry := l.Allow("k1")
	if ok {
		t.Fatal("4th request must be rate-limited")
	}
	if retry <= 0 {
		t.Fatal("retry-after should be positive")
	}
}

func TestLimiter_RefillsOverTime(t *testing.T) {
	l := New(10, 1, time.Minute)
	now := time.Unix(0, 0)
	l.now = func() time.Time { return now }

	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("first should pass")
	}
	if ok, _ := l.Allow("k"); ok {
		t.Fatal("second should fail (burst=1, no refill yet)")
	}
	// 200ms passes — at 10/s that's 2 tokens credited but capped to burst=1.
	now = now.Add(200 * time.Millisecond)
	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("after refill should succeed")
	}
}

func TestLimiter_PerKeyIsolation(t *testing.T) {
	l := New(10, 1, time.Minute)
	now := time.Unix(0, 0)
	l.now = func() time.Time { return now }

	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("a should pass once")
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("b is independent and should pass")
	}
}

func TestLimiter_Reap(t *testing.T) {
	l := New(10, 1, 10*time.Millisecond)
	now := time.Unix(0, 0)
	l.now = func() time.Time { return now }

	_, _ = l.Allow("temp")
	if l.Size() != 1 {
		t.Fatalf("size after allow = %d", l.Size())
	}
	now = now.Add(time.Second)
	l.Reap()
	if l.Size() != 0 {
		t.Fatalf("reap left buckets: %d", l.Size())
	}
}

func TestMiddleware_Authed429(t *testing.T) {
	authed := New(100, 1, time.Minute)
	anon := New(100, 100, time.Minute)
	now := time.Unix(0, 0)
	authed.now = func() time.Time { return now }
	anon.now = func() time.Time { return now }

	mw := Middleware(authed, anon, anon, slog.Default())
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))

	c := &auth.Claims{}
	c.Subject = uuid.NewString()

	r1 := httptest.NewRequest("GET", "/", nil).WithContext(auth.NewContextForTesting(httptest.NewRequest("GET", "/", nil).Context(), c))
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code != 200 {
		t.Fatalf("first should pass, got %d", w1.Code)
	}
	r2 := httptest.NewRequest("GET", "/", nil).WithContext(auth.NewContextForTesting(httptest.NewRequest("GET", "/", nil).Context(), c))
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("second should be 429, got %d", w2.Code)
	}
	if w2.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
}

func TestMiddleware_AnonByIP(t *testing.T) {
	authed := New(100, 100, time.Minute)
	anon := New(100, 1, time.Minute)
	now := time.Unix(0, 0)
	authed.now = func() time.Time { return now }
	anon.now = func() time.Time { return now }

	mw := Middleware(authed, anon, authed, slog.Default())
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))

	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "203.0.113.1:1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("first anon should pass, got %d", w.Code)
	}
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "203.0.113.1:1234"
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("second anon should be 429, got %d", w2.Code)
	}
}

func TestMiddleware_InventedAddressesAreOneClient(t *testing.T) {
	anon := New(1, 3, time.Minute)
	now := time.Unix(0, 0)
	anon.now = func() time.Time { return now }
	unknown := New(1, 100, time.Minute)
	handler := Middleware(New(1, 1, time.Minute), anon, unknown, slog.Default())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	passed := 0
	for i := range 10 {
		invented := fmt.Sprintf("198.51.100.%d", i)
		if i%2 == 1 { // to get at the larger limit
			invented = fmt.Sprintf("10.42.0.%d", i)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("X-Real-IP", invented)
		r.Header.Set("X-Forwarded-For", invented+", 203.0.113.7")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code == http.StatusOK {
			passed++
		}
	}
	if passed != 3 || anon.Size() != 1 || unknown.Size() != 0 {
		t.Fatalf("%d of 10 requests passed a limit of 3, %d clients counted, %d without an address", passed, anon.Size(), unknown.Size())
	}
}

// When the entry in front does not pass the caller's address on, all of them
// have one common limit, and none gets another one by inventing an address.
func TestMiddleware_CallersWithoutAnAddress(t *testing.T) {
	var out bytes.Buffer
	now := time.Unix(0, 0)
	limiter := func(burst int) *Limiter {
		l := New(1, burst, time.Minute)
		l.now = func() time.Time { return now }
		return l
	}
	authed, anon, unknown := limiter(1), limiter(3), limiter(20)
	handler := Middleware(authed, anon, unknown, slog.New(slog.NewTextHandler(&out, nil)))(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	passed := func(n int, peer string, header func(i int) http.Header) (passed int) {
		for i := range n {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr, r.Header = peer, header(i)
			w := httptest.NewRecorder()
			if handler.ServeHTTP(w, r); w.Code == http.StatusOK {
				passed++
			} else if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
				t.Errorf("%d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
			}
		}
		return passed
	}
	got := passed(5, "10.42.0.9:4711", func(int) http.Header { return http.Header{} })
	got += passed(5, "[fd00::9]:4711", func(int) http.Header { return http.Header{} })
	got += passed(20, "10.42.0.9:4711", func(i int) http.Header {
		invented := fmt.Sprintf("198.51.100.%d", i)
		return http.Header{"X-Forwarded-For": {invented + ", 10.42.0.1"}, "X-Real-Ip": {invented}}
	})
	if got != 20 || unknown.Size() != 1 || anon.Size() != 0 {
		t.Errorf("%d of 30 requests passed a limit of 20, counted as %d callers and %d with an address", got, unknown.Size(), anon.Size())
	}
	if lines := strings.Count(out.String(), "\n"); lines != 1 {
		t.Errorf("%d lines in the log, want 1:\n%s", lines, out.String())
	}
	// Whoever has an address keeps their own limit, whatever the others do. The
	// addresses of one IPv6 network are one caller.
	for _, address := range []string{"203.0.113.7", "2001:db8:1:2::%x", "2001:db8:1:3::%x"} {
		if got := passed(10, "10.42.0.9:4711", func(i int) http.Header {
			return http.Header{"X-Forwarded-For": {strings.Replace(address, "%x", fmt.Sprintf("%x", i), 1)}}
		}); got != 3 {
			t.Errorf("%s: %d of 10 requests passed a limit of 3", address, got)
		}
	}
}

func TestNewPer_RefillsOverThePeriod(t *testing.T) {
	l := NewPer(2, time.Hour)
	now := time.Unix(0, 0)
	l.now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("k"); !ok {
			t.Fatalf("request %d refused", i+1)
		}
	}
	if ok, retry := l.Allow("k"); ok || retry.Round(time.Minute) != 30*time.Minute {
		t.Fatalf("third request: %v, retry after %s, want 30m", ok, retry)
	}
	now = now.Add(31 * time.Minute)
	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("refused after half the period")
	}
	// A bucket idle for longer than the period is full, so it may go.
	now = now.Add(61 * time.Minute)
	if l.Reap(); l.Size() != 0 {
		t.Fatalf("%d buckets left", l.Size())
	}
}
