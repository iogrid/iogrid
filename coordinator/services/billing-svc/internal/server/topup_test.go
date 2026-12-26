package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
)

// shopWith returns a shop that is connected to a stand-in for Ping.
func shopWith(t *testing.T, l *ledger.Ledger) (*pingtest.Ping, *ping.Shop) {
	t.Helper()
	gateway, shop, _ := shopAndFiles(t, l)
	return gateway, shop
}

func shopAndFiles(t *testing.T, l *ledger.Ledger) (*pingtest.Ping, *ping.Shop, string) {
	t.Helper()
	gateway, dir := pingtest.New(), t.TempDir()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)
	for name, value := range map[string]string{"token": gateway.Tokens[0], "events": gateway.Secrets[0]} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := ping.NewSettings(srv.URL, pingtest.Wallet, dir, "https://shop.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	return gateway, ping.NewShop(settings, l, slog.New(slog.DiscardHandler)), dir
}

// tellService brings a message of Ping to the route, as gateway-bff does.
func tellService(d *CreditDeps, header http.Header, body []byte) *httptest.ResponseRecorder {
	var flat []string
	for name, values := range header {
		flat = append(flat, name, values[0])
	}
	return asService(d, http.MethodPost, "/v1/credit/ping/events", string(body), flat...)
}

// What Ping hears from us, and so whether it sends a message again. The database is away.
func TestTheAnswersToPing(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	l := ledger.New(pool, ledger.Limits{})
	gateway, shop := shopWith(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}
	off := *d
	off.Ping = ping.NewShop(ping.Settings{}, l, slog.New(slog.DiscardHandler))
	broken := *d
	_, shop, dir := shopAndFiles(t, l)
	broken.Ping = shop
	if err := os.WriteFile(filepath.Join(dir, "events"), []byte("nonsense"), 0o600); err != nil {
		t.Fatal(err)
	}

	nothing, paid := []byte(`{"type":"shop.changed"}`), []byte(`{"type":"payment.paid","payment":{"id":"pay_test_1"}}`)
	now := time.Now()
	for _, c := range []struct {
		name   string
		d      *CreditDeps
		header http.Header
		body   []byte
		want   int
	}{
		{"a message about nothing we sell", d, gateway.Sign(nothing, now), nothing, http.StatusNoContent},
		{"not signed", d, nil, nothing, http.StatusUnauthorized},
		{"signed for another message", d, gateway.Sign(nothing, now), paid, http.StatusUnauthorized},
		{"too old", d, gateway.Sign(nothing, now.Add(-time.Hour)), nothing, http.StatusUnauthorized},
		{"the database is away", d, gateway.Sign(paid, now), paid, http.StatusServiceUnavailable},
		{"not connected", &off, gateway.Sign(paid, now), paid, http.StatusNotFound},
		{"our file is wrong", &broken, gateway.Sign(paid, now), paid, http.StatusServiceUnavailable},
	} {
		w := tellService(c.d, c.header, c.body)
		if w.Code != c.want || w.Code == http.StatusServiceUnavailable && w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %v %s, want %d", c.name, w.Code, w.Header(), w.Body, c.want)
		}
	}
}
