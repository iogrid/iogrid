package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTheDirectWayIsOffUntilItIsSwitchedOn(t *testing.T) {
	const token = "a-service-token-that-is-long-enough"
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none") // it is not asked
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Setenv("PROVIDERS_SVC_URL", "http://127.0.0.1:1")
	code := func(method, path string) int {
		t.Helper()
		mount, err := buildDirect(pool, token, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		r := chi.NewRouter()
		mount(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, nil))
		return w.Code
	}
	const account = "/internal/v1/vpn/accounts/somebody"
	for _, off := range []string{"", "off"} {
		t.Setenv("VPN_DIRECT", off)
		for _, route := range []string{"GET /v1/vpn/way", "POST /v1/vpn/devices", "GET " + account + "/devices", "POST " + account + "/device-codes"} {
			method, path, _ := strings.Cut(route, " ")
			if got := code(method, path); got != http.StatusNotFound {
				t.Errorf("%q: %s is there: %d", off, route, got)
			}
		}
		// Whoever leaves us leaves no device behind, on or off.
		if got := code("DELETE", account); got != http.StatusUnauthorized {
			t.Errorf("%q: nobody can forget a person: %d", off, got)
		}
	}
	for _, wrong := range []struct{ name, value, says string }{
		{"VPN_DIRECT", "yes", "neither on nor off"},
		{"VPN_NOT_OFFERED_IN", "France", "no country code"},
	} {
		t.Run(wrong.name, func(t *testing.T) {
			t.Setenv(wrong.name, wrong.value)
			if _, err := buildDirect(pool, token, slog.Default()); err == nil || !strings.Contains(err.Error(), wrong.says) {
				t.Errorf("%s=%s: %v", wrong.name, wrong.value, err)
			}
		})
	}
	t.Setenv("VPN_DIRECT", "on")
	for what, build := range map[string]func() error{
		"no database": func() error { _, err := buildDirect(nil, token, slog.Default()); return err },
		"no token":    func() error { _, err := buildDirect(pool, "", slog.Default()); return err },
	} {
		if err := build(); err == nil || !strings.Contains(err.Error(), "must be set") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if got := code("GET", "/v1/vpn/way"); got != http.StatusUnauthorized {
		t.Errorf("on: %d", got)
	}
}
