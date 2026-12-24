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
// configured. (There is no build service and no build b1 here: a call that gets past the
// check gets another answer.)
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
		for path, method := range map[string]string{
			"/internal/v1/builds/b1/status": "POST", "/internal/v1/builds/b1/logs": "POST", "/internal/v1/builds/b1/heartbeat": "POST",
			"/internal/v1/builds/b1/job": "GET", "/internal/v1/builds/b1/source": "GET", "/internal/v1/builds/b1/artifacts/a": "PUT",
		} {
			for _, sent := range []string{"", "wrong"} {
				req := httptest.NewRequest(method, path, strings.NewReader(`{"status":"succeeded"}`))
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
