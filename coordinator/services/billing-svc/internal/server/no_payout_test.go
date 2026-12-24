package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Nothing that pays out answers any more, and what is left still does: without
// its collaborators each of those says that it is off.
func TestNoRoutePaysOut(t *testing.T) {
	const user = "11111111-1111-4111-8111-111111111111"
	r := chi.NewRouter()
	Mount(Deps{Grid: &GridDeps{}})(r)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/v1/payouts/" + user + "/onboarding", http.StatusNotFound},
		{http.MethodGet, "/v1/payouts/" + user + "/account", http.StatusNotFound},
		{http.MethodPost, "/v1/payouts/" + user + "/instant", http.StatusNotFound},
		{http.MethodGet, "/v1/solana/wallet", http.StatusNotFound},
		{http.MethodPost, "/v1/solana/run-daily", http.StatusNotFound},
		{http.MethodPost, "/v1/solana/burn-now", http.StatusNotFound},
		{http.MethodPost, "/v1/devnet/faucet", http.StatusNotFound},

		{http.MethodPost, "/v1/grid/build-end", http.StatusServiceUnavailable},
		{http.MethodPost, "/v1/grid/session-end", http.StatusServiceUnavailable},
		{http.MethodPost, "/v1/stripe/webhook", http.StatusServiceUnavailable},
		{http.MethodPost, "/v1/subscriptions/" + user + "/checkout", http.StatusServiceUnavailable},
		{http.MethodPost, "/v1/tax/" + user + "/generate", http.StatusServiceUnavailable},
		{http.MethodPost, "/v1/offramp/start", http.StatusServiceUnavailable},
		{http.MethodGet, "/v1/", http.StatusOK},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(c.method, c.path, strings.NewReader("{}")))
		if w.Code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, w.Code, w.Body, c.want)
		}
	}
}
