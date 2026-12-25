package status

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/incidents"
)

func TestAdminAuth_DisabledWithoutToken(t *testing.T) {
	mux := chi.NewRouter()
	mux.With(AdminAuth("")).Post("/x", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("code = %d, want 503 (admin disabled)", rec.Code)
	}
}

func TestAdminAuth_RejectsMissingAndWrongToken(t *testing.T) {
	mux := chi.NewRouter()
	mux.With(AdminAuth("s3cret")).Post("/x", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	cases := []struct {
		name string
		hdr  string
		code int
	}{
		{"no header", "", http.StatusUnauthorized},
		{"wrong scheme", "Basic foo", http.StatusUnauthorized},
		{"wrong token", "Bearer wrong", http.StatusUnauthorized},
		{"right token", "Bearer s3cret", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/x", nil)
			if tc.hdr != "" {
				req.Header.Set("Authorization", tc.hdr)
			}
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.code {
				t.Errorf("code = %d, want %d", rec.Code, tc.code)
			}
		})
	}
}

func TestCreateIncidentHandler_HappyPath(t *testing.T) {
	store := incidents.NewInMemory()
	body, _ := json.Marshal(incidents.CreateIncidentInput{
		Title: "Proxy outage", Impact: incidents.ImpactCritical,
		AffectedServices: []string{"proxy-gateway"},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/status/incidents", bytes.NewReader(body))
	CreateIncidentHandler(store)(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
	active, _ := store.ListActive(req.Context())
	if len(active) != 1 {
		t.Errorf("active = %d, want 1", len(active))
	}
}

func TestCreateIncidentHandler_RejectsBadJSON(t *testing.T) {
	store := incidents.NewInMemory()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/status/incidents", bytes.NewReader([]byte("not json")))
	CreateIncidentHandler(store)(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
}

func TestSubscribeHandler_RateLimited(t *testing.T) {
	store := incidents.NewInMemory()
	h := SubscribeHandler(store)
	// First request from a fresh IP — should succeed.
	body, _ := json.Marshal(incidents.SubscribeInput{Email: "x@example.com"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/status/subscribe", bytes.NewReader(body))
	req.RemoteAddr = "9.9.9.9:1234"
	h(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first request code = %d, body=%s", rec.Code, rec.Body.String())
	}
	// Burn down the bucket from the same IP.
	for i := 0; i < 70; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/status/subscribe", bytes.NewReader(body))
		req.RemoteAddr = "10.0.0.5:1234"
		// An invented address in front does not make it another client.
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d, 9.9.9.9", i))
		h(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			return // rate limit fired — pass.
		}
	}
	t.Errorf("rate limiter never fired after 70 requests from same IP")
}

// When the entry in front does not pass the caller's address on, all of them
// have one common limit, and none gets another one by inventing an address.
func TestSubscribeHandler_CallersWithoutAnAddress(t *testing.T) {
	var out bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	synctest.Test(t, func(t *testing.T) { // the minute ends only when the test says so
		h := SubscribeHandler(incidents.NewInMemory())
		passed := func(n int, entry string) (passed int) {
			for i := range n {
				req := httptest.NewRequest(http.MethodPost, "/status/subscribe", strings.NewReader(`{"email":"x@example.com"}`))
				req.RemoteAddr = "10.42.0.9:4711"
				req.Header.Set("X-Real-IP", "198.51.100.1")
				req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d, %s", i%200, entry))
				rec := httptest.NewRecorder()
				if h(rec, req); rec.Code == http.StatusAccepted {
					passed++
				} else if rec.Code != http.StatusTooManyRequests {
					t.Fatalf("%d %s", rec.Code, rec.Body)
				}
			}
			return passed
		}
		if got := passed(200, "10.42.0.1") + passed(200, "fd00::1"); got != 300 {
			t.Errorf("%d of 400 without an address, want 300", got)
		}
		// Whoever has an address keeps their own limit, whatever the others do. The
		// addresses of one IPv6 network are one caller.
		if got := passed(100, "203.0.113.7"); got != 60 {
			t.Errorf("%d of 100 for one address, want 60", got)
		}
		if got := passed(50, "2001:db8:1:2::1") + passed(50, "2001:db8:1:2:a::2"); got != 60 {
			t.Errorf("%d of 100 for one IPv6 network, want 60", got)
		}
		if got := passed(100, "2001:db8:1:3::1"); got != 60 {
			t.Errorf("%d of 100 for the network beside it, want 60", got)
		}
		time.Sleep(time.Minute + time.Second)
		if got := passed(400, "10.42.0.1"); got != 300 {
			t.Errorf("%d of 400 a minute later, want 300", got)
		}
	})
	if got := strings.Count(out.String(), "\n"); got != 1 {
		t.Errorf("%d lines in the log, want 1:\n%s", got, out.String())
	}
}
