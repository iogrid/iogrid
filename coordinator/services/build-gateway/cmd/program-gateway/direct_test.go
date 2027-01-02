package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/direct"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Off it gives out nothing, and takes the receipts all the same; on it does not begin with half of what it needs.
func TestBuildDirect(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	p := parts{logger: slog.New(slog.DiscardHandler), settings: auth.NewStaticValidator(), closed: func(context.Context, string) (bool, error) { return false, nil },
		passes: direct.NewTable(pool), computers: providerauth.NewRemote("", "t", providerauth.KindProgram)}
	ask := func(mount func(chi.Router), method, path string) (int, string) {
		t.Helper()
		r := chi.NewRouter()
		mount(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader("{}")))
		return w.Code, w.Body.String()
	}
	isOff := func(mount func(chi.Router), method, path string) {
		t.Helper()
		if status, body := ask(mount, method, path); status != http.StatusServiceUnavailable || !strings.Contains(body, "programs_off") {
			t.Errorf("%s: %d %s", path, status, body)
		}
	}
	mount, err := buildDirect(t.Context(), p, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"start", "keys"} {
		isOff(mount, http.MethodGet, "/v1/direct/"+path)
	}
	isOff(mount, http.MethodPost, "/v1/direct/passes")
	isOff(mount, http.MethodPost, "/v1/direct/receipts")

	keys := t.TempDir()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, "current.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	good := map[string]string{"PROGRAM_GATEWAY_AI": "on", "BILLING_SVC_URL": "http://billing-svc:8080", svcauth.EnvVar: "t",
		"PROGRAM_GATEWAY_AI_WORKSPACE": "22222222-2222-4222-8222-222222222222", "PROGRAM_GATEWAY_AI_MODELS": "piper=" + strings.Repeat("a", 32),
		"PROGRAM_GATEWAY_DIRECT_KEYS": keys, "PROGRAM_GATEWAY_DIRECT_WAY": "wss://api.example/v1/vpn/way", "VPN_SVC_URL": "http://vpn-svc:8080"}
	for name, value := range good {
		t.Setenv(name, value)
	}
	if mount, err = buildDirect(t.Context(), p, nil); err != nil {
		t.Fatal(err)
	}
	isOff(mount, http.MethodPost, "/v1/direct/passes")
	if status, body := ask(mount, http.MethodPost, "/v1/direct/receipts"); status != http.StatusUnauthorized {
		t.Errorf("a receipt of a pass from before: %d %s", status, body)
	}

	t.Setenv("PROGRAM_GATEWAY_DIRECT", "on")
	if _, err := buildDirect(t.Context(), p, nil); err == nil || !strings.Contains(err.Error(), "PROGRAM_GATEWAY_AI") {
		t.Errorf("without the door for AI: %v", err)
	}
	_, door, err := buildAI(t.Context(), p, noLines{})
	if err != nil {
		t.Fatal(err)
	}
	if mount, err = buildDirect(t.Context(), p, door); err != nil {
		t.Fatal(err)
	}
	if status, body := ask(mount, http.MethodGet, "/v1/direct/start"); status != http.StatusOK || !strings.Contains(body, `"stun.cloudflare.com:3478","stun.l.google.com:19302"`) {
		t.Errorf("%d %s", status, body)
	}
	if status, body := ask(mount, http.MethodGet, "/v1/direct/keys"); status != http.StatusOK || !strings.Contains(body, `"Ed25519"`) {
		t.Errorf("%d %s", status, body)
	}
	if status, body := ask(mount, http.MethodPost, "/v1/direct/passes"); status != http.StatusUnauthorized || !strings.Contains(body, "invalid_api_key") {
		t.Errorf("%d %s", status, body)
	}
	for _, c := range [][2]string{
		{"BILLING_SVC_URL", ""}, {"PROGRAM_GATEWAY_DIRECT_KEYS", ""}, {"PROGRAM_GATEWAY_DIRECT_KEYS", t.TempDir()}, {"PROGRAM_GATEWAY_DIRECT_WAY", ""},
		{"PROGRAM_GATEWAY_DIRECT_WAY", "ws://api.example/v1/vpn/way"}, {"VPN_SVC_URL", ""}, {"PROGRAM_GATEWAY_DIRECT", "perhaps"},
		{"PROGRAM_GATEWAY_DIRECT_THROUGH", "perhaps"}, {"PROGRAM_GATEWAY_DIRECT_STUN", "a:1"}, {"PROGRAM_GATEWAY_DIRECT_STUN", "a:1,b"}, {"PROGRAM_GATEWAY_DIRECT_STUN", "a:1,b:2,c:3"},
	} {
		t.Run(c[0]+"="+c[1], func(t *testing.T) {
			t.Setenv(c[0], c[1])
			if _, err := buildDirect(t.Context(), p, door); err == nil || !strings.Contains(err.Error(), c[0]) {
				t.Errorf("%v", err)
			}
		})
	}
}
