package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
)

// A final status posted to the internal routes is recorded as the provider's
// share. They take the dispatch token only, and nothing at all when no token is
// configured. (There is no build service here: a call that gets past the check
// panics.)
func TestInternalRoutesFailClosed(t *testing.T) {
	keys := auth.NewStaticValidator()
	keys.Add("customer-key", auth.Identity{WorkspaceID: "ws"})
	for _, configured := range []string{"", "secret-dispatch-token"} {
		r := chi.NewRouter()
		server.New(server.Deps{Validator: keys, DispatchToken: configured})(r)
		want := http.StatusUnauthorized
		if configured == "" {
			want = http.StatusServiceUnavailable
		}
		for _, path := range []string{
			"/internal/v1/builds/b1/status", "/internal/v1/builds/b1/logs", "/internal/v1/builds/b1/heartbeat",
			"/v1/builds/b1/artifacts?name=a",
		} {
			for _, sent := range []string{"", "wrong"} {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"status":"succeeded"}`))
				req.Header.Set("Authorization", "Bearer customer-key")
				if sent != "" {
					req.Header.Set("X-Iogrid-Dispatch-Token", sent)
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				if w.Code != want {
					t.Errorf("configured %q, sent %q, %s: %d, want %d", configured, sent, path, w.Code, want)
				}
			}
		}
	}
}
