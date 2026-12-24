package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/handlers"
)

// The caller of the website's sign-in says who somebody is: without the service
// token nobody may, and an address that is not proven names nobody.
func TestInternalSignInIsGuarded(t *testing.T) {
	const token = "the-service-token"
	person := `{"kind":"magic_link","email":"a@example.org","email_verified":true}`
	for _, c := range []struct {
		name, configured, authorization, body string
		want                                  int
	}{
		{"no token", token, "", person, 401},
		{"a wrong token", token, "Bearer other", person, 401},
		{"none configured", "", "Bearer ", person, 503},
		{"no body", token, "Bearer " + token, "", 400},
		{"an address that is not proven", token, "Bearer " + token, `{"kind":"magic_link","email":"a@example.org"}`, 403},
	} {
		r := chi.NewRouter()
		MountFunc(MountConfig{API: handlers.New(nil, nil, nil), ServiceToken: c.configured})(r)
		req := httptest.NewRequest("POST", "/internal/v1/users/sign-in", strings.NewReader(c.body))
		if c.authorization != "" {
			req.Header.Set("Authorization", c.authorization)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, w.Code, w.Body, c.want)
		}
	}
}
