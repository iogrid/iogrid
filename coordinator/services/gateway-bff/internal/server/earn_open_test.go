package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// The application offers a part as soon as its word stands here, so without the setting there is none.
func TestEarnOpen(t *testing.T) {
	for set, want := range map[string]string{
		"":                  `{"open":[]}`,
		"programs":          `{"open":["programs"]}`,
		"programs,internet": `{"open":["programs","internet"]}`,
	} {
		t.Setenv("IOGRID_EARN_OPEN", set)
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		bff := chi.NewRouter()
		Mount(Deps{Config: cfg, Clients: &clients.Set{}, Verifier: noJWT{}})(bff)
		w := httptest.NewRecorder()
		bff.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/earn/open", nil))
		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != want {
			t.Errorf("%q: %d %s", set, w.Code, got)
		}
	}
}
