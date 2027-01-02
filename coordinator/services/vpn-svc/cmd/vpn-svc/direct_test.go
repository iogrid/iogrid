package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// Who uses the VPN, from where and for how long, is in no trace.
func TestTheDirectWayIsInNoTrace(t *testing.T) {
	spans := tracetest.NewInMemoryExporter()
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	defer otel.SetTracerProvider(before)
	counts := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry() // each name may stand there once
	defer func() { prometheus.DefaultRegisterer = counts }()
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Setenv("PROVIDERS_SVC_URL", "http://127.0.0.1:1")
	t.Setenv("VPN_DIRECT", "on")
	mount, _, err := buildDirect(pool, "a-service-token-that-is-long-enough", nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	address, ended := freeport.Addr(t), make(chan error, 1)
	go func() {
		ended <- sharedserver.Run(ctx, sharedserver.Options{ServiceName: serviceName, ListenAddr: address, SecretPaths: untraced, Mount: mount})
	}()
	ask := func(method, path string) (int, error) {
		req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, nil)
		if err != nil {
			return 0, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		return resp.StatusCode, resp.Body.Close()
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := ask("GET", "/healthz"); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	const account = "/internal/v1/vpn/accounts/somebody"
	for _, route := range []string{"GET /v1/vpn/way", "POST /v1/vpn/devices", "GET " + account + "/devices", "DELETE " + account, "GET /internal/v1/vpn/way/computers"} {
		method, path, _ := strings.Cut(route, " ")
		if code, err := ask(method, path); err != nil || code == http.StatusNotFound {
			t.Errorf("%s: %d, %v", route, code, err)
		}
	}
	stop()
	if err := <-ended; err != nil {
		t.Error(err)
	}
	all := spans.GetSpans()
	if len(all) == 0 {
		t.Error("nothing at all is traced, so this proves nothing")
	}
	for _, span := range all {
		if about := fmt.Sprint(span.Name, span.Attributes); strings.Contains(about, "vpn/") {
			t.Error(about)
		}
	}
}

func TestTheDirectWayIsOffUntilItIsSwitchedOn(t *testing.T) {
	const token = "a-service-token-that-is-long-enough"
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none") // it is not asked
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Setenv("PROVIDERS_SVC_URL", "http://127.0.0.1:1")
	counts := prometheus.DefaultRegisterer
	defer func() { prometheus.DefaultRegisterer = counts }()
	code := func(method, path string) int {
		t.Helper()
		prometheus.DefaultRegisterer = prometheus.NewRegistry() // each name may stand there once
		mount, _, err := buildDirect(pool, token, nil, slog.Default())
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
	// Without a database none was ever kept. That is an answer: with a refusal an account could never go.
	mount, _, err := buildDirect(nil, token, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	r, w := chi.NewRouter(), httptest.NewRecorder()
	mount(r)
	leaves := httptest.NewRequestWithContext(t.Context(), "DELETE", account, nil)
	leaves.Header.Set("Authorization", "Bearer "+token)
	r.ServeHTTP(w, leaves)
	if w.Code != http.StatusNoContent {
		t.Errorf("without a database: %d", w.Code)
	}
	for _, wrong := range []struct{ name, value, says string }{
		{"VPN_DIRECT", "yes", "neither on nor off"},
		{"VPN_NOT_OFFERED_IN", "France", "no country code"},
		{"VPN_HOMES", "yes", "neither on nor off"},
		{"VPN_HOMES", "on", "VPN_DIRECT must be on as well"},
		{"VPN_HOMES_OF", "ann", "is no account"},
		{"VPN_WAY_PASS_KEYS", "program-gateway", "is no address of keys"},
	} {
		t.Run(wrong.name, func(t *testing.T) {
			t.Setenv(wrong.name, wrong.value)
			if _, _, err := buildDirect(pool, token, nil, slog.Default()); err == nil || !strings.Contains(err.Error(), wrong.says) {
				t.Errorf("%s=%s: %v", wrong.name, wrong.value, err)
			}
		})
	}
	// With keys for passes only computers and customers' doors come in, and a device hears what it hears without them.
	t.Setenv("VPN_WAY_PASS_KEYS", "http://127.0.0.1:1/v1/direct/keys")
	for route, want := range map[string]int{"GET /v1/vpn/way": http.StatusUnauthorized, "GET /internal/v1/vpn/way/computers": http.StatusUnauthorized,
		"GET /internal/v1/vpn/way/carriers": http.StatusUnauthorized, "DELETE " + account: http.StatusUnauthorized,
		"POST /v1/vpn/devices": http.StatusNotFound, "GET " + account + "/devices": http.StatusNotFound} {
		method, path, _ := strings.Cut(route, " ")
		if got := code(method, path); got != want {
			t.Errorf("only doors: %s: %d", route, got)
		}
	}
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	if _, _, err := buildDirect(nil, token, nil, slog.Default()); err == nil || !strings.Contains(err.Error(), "must be set") {
		t.Errorf("doors without a database: %v", err)
	}
	t.Setenv("VPN_WAY_PASS_KEYS", "")
	t.Setenv("VPN_DIRECT", "on")
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	if _, homes, err := buildDirect(pool, token, nil, slog.Default()); homes != nil || err != nil {
		t.Errorf("somebody can go out through a home that is not theirs, and nobody has switched that on: %v", err)
	}
	const noGuests = account + "/homes/one/guests"
	if got := code("DELETE", noGuests); got != http.StatusNotFound {
		t.Errorf("the homes of others are off: %d", got)
	}
	t.Setenv("VPN_HOMES", "on")
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	if _, homes, err := buildDirect(pool, token, nil, slog.Default()); homes == nil || homes.Pick == nil || homes.Add == nil || homes.Over == nil || err != nil {
		t.Errorf("the homes of others are on: %+v, %v", homes, err)
	}
	if got := code("DELETE", noGuests); got != http.StatusUnauthorized {
		t.Errorf("the homes of others are on: %d", got)
	}
	for what, build := range map[string]func() error{
		"no database": func() error { _, _, err := buildDirect(nil, token, nil, slog.Default()); return err },
		"no token":    func() error { _, _, err := buildDirect(pool, "", nil, slog.Default()); return err },
	} {
		if err := build(); err == nil || !strings.Contains(err.Error(), "must be set") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if got := code("GET", "/v1/vpn/way"); got != http.StatusUnauthorized {
		t.Errorf("on: %d", got)
	}
}

func TestWhoseComputersMayBeHomes(t *testing.T) {
	const one, other = "11111111-2222-4333-8444-5555555555ab", "11111111-2222-4333-8444-5555555555cd"
	for list, want := range map[string][]string{
		"":    nil,
		" , ": nil,
		"all": {way.Everybody},
		" " + strings.ToUpper(one) + " ,\n" + other: {one, other},
	} {
		if got, err := accounts(list); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %v, %v", list, got, err)
		}
	}
	for _, list := range []string{"ALL", "everybody", one + " " + other} {
		if got, err := accounts(list); err == nil {
			t.Errorf("%q: %v", list, got)
		}
	}
}
