package webhook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A name can lead to a host inside of the cluster, and nobody has looked at that before.
func TestDeliver_ToThePublicInternetOnly(t *testing.T) {
	inside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a host inside was called")
	}))
	defer inside.Close()
	d := NewAsyncDispatcher(t.Context(), nil, 1, 1)
	d.maxAttempts, d.baseBackoff = 2, time.Millisecond
	for _, host := range []string{"127.0.0.1", "localhost"} {
		d.deliver(t.Context(), pending{url: strings.Replace(inside.URL, "127.0.0.1", host, 1), secret: "s", body: []byte("{}"), id: "1"})
	}
}

// Only the address that the customer registered was checked. One that sends us on could
// name a host inside of the cluster.
func TestDeliver_DoesNotFollowRedirects(t *testing.T) {
	inside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a redirect was followed")
	}))
	defer inside.Close()
	asked := make(chan struct{}, 10)
	customer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		http.Redirect(w, r, inside.URL, http.StatusTemporaryRedirect)
	}))
	defer customer.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d := NewAsyncDispatcher(ctx, nil, 1, 1)
	d.httpClient = client(nil) // the customer of this test is on this machine
	d.maxAttempts, d.baseBackoff = 2, time.Millisecond
	d.deliver(ctx, pending{url: customer.URL, secret: "s", body: []byte("{}"), id: "1"})
	if len(asked) != 2 {
		t.Errorf("the customer was asked %d times, want 2", len(asked))
	}
}

// An answer without an end does not keep one of the few workers.
func TestDeliver_DoesNotReadWithoutEnd(t *testing.T) {
	customer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for text := []byte(strings.Repeat("x", 4096)); ; {
			if _, err := w.Write(text); err != nil {
				return
			}
		}
	}))
	defer customer.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d := NewAsyncDispatcher(ctx, nil, 1, 1)
	d.httpClient = client(nil)
	begin := time.Now()
	d.deliver(ctx, pending{url: customer.URL, secret: "s", body: []byte("{}"), id: "1"})
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("it took %s", took)
	}
}
