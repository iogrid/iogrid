package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// The balance is unavailable for everybody. A made-up zero would look like an
// empty wallet (#417).
func TestBalanceIsUnavailable(t *testing.T) {
	r := chi.NewRouter()
	Mount(Deps{Grid: &GridDeps{}})(r)
	for _, query := range []string{"", "?wallet=not-a-pubkey", "?wallet=11111111111111111111111111111111"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/grid/balance"+query, nil))
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "balance unavailable") {
			t.Errorf("GET /v1/grid/balance%s: %d %s, want 503", query, w.Code, w.Body)
		}
	}
}
