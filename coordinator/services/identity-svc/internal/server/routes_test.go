package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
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

// The website and the admin console ask before each mail. The service token
// guards that, and the person counts, not the website that asks for them.
func TestInternalSignInMail(t *testing.T) {
	const token = "the-service-token"
	router := func(configured string) http.Handler {
		r := chi.NewRouter()
		svc := auth.New(auth.Options{Limiter: ratelimit.NewMemory(), MagicLinkPerIPPerHour: 5})
		MountFunc(MountConfig{API: handlers.New(svc, nil, nil), ServiceToken: configured})(r)
		return r
	}
	r := router(token)
	ask := func(r http.Handler, authorization, forwardedFor, body string) int {
		req := httptest.NewRequest("POST", "/internal/v1/sign-in-mails", strings.NewReader(body))
		req.RemoteAddr = "10.42.0.9:4711" // the website
		req.Header.Set("Authorization", authorization)
		req.Header.Set("X-Forwarded-For", forwardedFor)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code == 204 && w.Body.Len() > 0 {
			t.Errorf("204 with a body: %s", w.Body)
		}
		return w.Code
	}
	const right = "Bearer " + token
	const person, home, other = `{"email":"a@example.org"}`, "203.0.113.7", "203.0.113.8"
	for _, c := range []struct {
		name string
		got  int
		want int
	}{
		{"no token", ask(r, "", home, person), 401},
		{"a wrong token", ask(r, "Bearer other", home, person), 401},
		{"none configured", ask(router(""), "Bearer ", home, person), 503},
		{"no body", ask(r, right, home, ""), 400},
		{"no address", ask(r, right, home, `{"email":""}`), 400},
		{"an address with a name", ask(r, right, home, `{"email":"x<a@example.org>"}`), 400},
		{"the first mail", ask(r, right, home, person), 204},
		{"the second", ask(r, right, "198.51.100.1, "+home, person), 204},
		{"the third", ask(r, right, home, person), 204},
		{"the fourth", ask(r, right, home, person), 429},
		{"the fourth, for another caller", ask(r, right, other, person), 429},
		{"the first at the console", ask(r, right, home, `{"email":"a@example.org","console":true}`), 204},
		{"the caller's fifth", ask(r, right, home, `{"email":"b@example.org"}`), 204},
		{"the caller's sixth", ask(r, right, home, `{"email":"c@example.org"}`), 429},
		{"the same for another caller", ask(r, right, other, `{"email":"c@example.org"}`), 204},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", c.name, c.got, c.want)
		}
	}
}
