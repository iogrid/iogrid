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

// Who may sign in, and who has asked, is for our own services alone.
func TestInternalInvitedIsGuarded(t *testing.T) {
	const token = "the-service-token"
	for _, route := range []string{"POST /invited", "POST /wishes", "GET /wishes", "POST /wishes/mine", "POST /wishes/take-back", "POST /wishes/invite", "POST /wishes/forget", "POST /people/find", "GET /people/accounts", "POST /acts", "GET /acts", "POST /acts/1/end", "GET /misuse", "POST /misuse"} {
		for authorization, want := range map[string]int{"": 401, "Bearer other": 401, "Bearer " + token: 400} {
			method, path, _ := strings.Cut(route, " ")
			if method == "GET" && want == 400 {
				continue // there is nothing in it to refuse
			}
			r := chi.NewRouter()
			MountFunc(MountConfig{API: handlers.New(nil, nil, nil), ServiceToken: token})(r)
			req := httptest.NewRequest(method, "/internal/v1"+path, strings.NewReader(""))
			req.Header.Set("Authorization", authorization)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != want {
				t.Errorf("%s, %q: %d %s, want %d", route, authorization, w.Code, w.Body, want)
			}
		}
	}
}

// The website and the admin console ask before each link. The service token guards
// that, and each of the two has its own count for a mailbox.
func TestInternalSignInMail(t *testing.T) {
	const token = "the-service-token"
	router := func(configured string) http.Handler {
		r := chi.NewRouter()
		svc := auth.New(auth.Options{Limiter: ratelimit.NewMemory(), MagicLinkPerIPPerHour: 1})
		MountFunc(MountConfig{API: handlers.New(svc, nil, nil), ServiceToken: configured})(r)
		return r
	}
	r := router(token)
	ask := func(r http.Handler, path, authorization, body string) int {
		req := httptest.NewRequest("POST", "/internal/v1/sign-in-mails"+path, strings.NewReader(body))
		req.RemoteAddr = "10.42.0.9:4711" // the website
		req.Header.Set("Authorization", authorization)
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	const right, person, console = "Bearer " + token, `{"email":"a@example.org"}`, `{"email":"a@example.org","console":true}`
	for _, path := range []string{"", "/leaves", "/failed"} {
		for _, c := range []struct {
			name string
			got  int
			want int
		}{
			{"no token", ask(r, path, "", person), 401},
			{"a wrong token", ask(r, path, "Bearer other", person), 401},
			{"none configured", ask(router(""), path, "Bearer ", person), 503},
			{"no body", ask(r, path, right, ""), 400},
			{"no address", ask(r, path, right, `{"email":""}`), 400},
			{"an address with a name", ask(r, path, right, `{"email":"x<a@example.org>"}`), 400},
		} {
			if c.got != c.want {
				t.Errorf("%s: %s: %d, want %d", path, c.name, c.got, c.want)
			}
		}
	}
	for i := range 5 {
		// The limit for a caller is one mail here; the console counts after the answer.
		want := 204
		if i > 0 {
			want = 202
		}
		if got := ask(r, "", right, person); got != want {
			t.Errorf("link %d at the website: %d, want %d", i+1, got, want)
		}
		if got := ask(r, "", right, console); got != 202 {
			t.Errorf("link %d at the console: %d, want 202", i+1, got)
		}
		want = 204
		if i > 2 {
			want = 429
		}
		if got := ask(r, "/leaves", right, console); got != want {
			t.Errorf("mail %d of the console: %d, want %d", i+1, got, want)
		}
	}
}
