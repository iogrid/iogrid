package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// Whoever asks for an invitation needs no login, identity-svc hears where he is, and the list is
// for the operators alone.
func TestWishes(t *testing.T) {
	const person = "44444444-4444-4444-4444-444444444444"
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	got, status := "", http.StatusAccepted
	identity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/internal/v1/acts") {
			keepAct(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/gone") { // whether the account of whoever asks is still here
			_, _ = io.WriteString(w, `{"gone":false}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(body))
		if r.Header.Get("Authorization") != "Bearer s3cret" || r.Header.Get("X-Forwarded-For") != "203.0.113.7" {
			t.Errorf("identity-svc gets the headers %v", r.Header)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(identity.Close)
	r := chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: noJWT{}, Clients: &clients.Set{
		IdentityRaw: clients.IdentityRawForwarder{BaseURL: identity.URL, ServiceToken: "s3cret", HTTPClient: identity.Client()},
	}})(r)

	const own, find = "/internal/v1/wishes", "/internal/v1/people/find"
	const nobody, she, operator = "", "she", "an operator"
	for name, c := range map[string]struct {
		who, method, path, body string
		says, want              int
		to                      string
	}{
		"asks":                    {nobody, "POST", "/ask", `{"mail":"a@example.org","wants":"mac"}`, 202, 202, "POST " + own + ` {"mail":"a@example.org","what":"invitation","wants":"mac"}`},
		"asks too often":          {nobody, "POST", "/ask", `{"mail":"a@example.org","wants":"mac"}`, 429, 429, "POST " + own + ` {"mail":"a@example.org","what":"invitation","wants":"mac"}`},
		"asks for something else": {nobody, "POST", "/ask", `{"mail":"a@example.org","what":"vpn"}`, 202, 400, ""},
		"tell me":                 {nobody, "POST", "/tell-me", `{"what":"vpn","mail":"a@example.org"}`, 202, 202, "POST " + own + ` {"mail":"a@example.org","what":"vpn"}`},
		"tell me, no address":     {nobody, "POST", "/tell-me", `{"what":"vpn"}`, 400, 400, "POST " + own + ` {"mail":"","what":"vpn"}`},
		"tell me, signed in":      {she, "POST", "/tell-me", `{"what":"gpu"}`, 202, 202, "POST " + own + ` {"mail":"she@example.org","what":"gpu"}`},
		"mine":                    {she, "GET", "/me/wishes", "", 200, 200, "POST " + own + `/mine {"mail":"she@example.org"}`},
		"mine, a stranger":        {nobody, "GET", "/me/wishes", "", 200, 401, ""},
		"mine, of another":        {she, "GET", "/me/wishes?mail=a@example.org", `{"mail":"a@example.org"}`, 200, 200, "POST " + own + `/mine {"mail":"she@example.org"}`},
		"takes back":              {she, "DELETE", "/me/wishes/gpu", "", 204, 204, "POST " + own + `/take-back {"mail":"she@example.org","what":"gpu"}`},
		"takes back, a stranger":  {nobody, "DELETE", "/me/wishes/gpu", `{"mail":"she@example.org"}`, 204, 401, ""},
		"takes back of another":   {she, "DELETE", "/me/wishes/gpu?mail=a@example.org", `{"mail":"a@example.org"}`, 204, 204, "POST " + own + `/take-back {"mail":"she@example.org","what":"gpu"}`},
		"takes back no wish":      {she, "DELETE", "/me/wishes/gold", "", 400, 400, "POST " + own + `/take-back {"mail":"she@example.org","what":"gold"}`},
		"the list, a stranger":    {nobody, "GET", "/admin/wishes", "", 200, 401, ""},
		"the list, signed in":     {she, "GET", "/admin/wishes", "", 200, 403, ""},
		"the list":                {operator, "GET", "/admin/wishes", "", 200, 200, "GET " + own},
		"invites, signed in":      {she, "POST", "/admin/wishes/invite", `{"mail":"she@example.org"}`, 204, 403, ""},
		"invites":                 {operator, "POST", "/admin/wishes/invite", `{"mail":"a@example.org"}`, 204, 204, "POST " + own + `/invite {"mail":"a@example.org","by":"` + person + `"}`},
		"invites as another":      {operator, "POST", "/admin/wishes/invite", `{"mail":"a@example.org","by":"x"}`, 204, 400, ""},
		"forgets":                 {operator, "POST", "/admin/wishes/forget", `{"mail":"a@example.org"}`, 204, 204, "POST " + own + `/forget {"mail":"a@example.org","by":"` + person + `"}`},
		"finds, a stranger":       {nobody, "POST", "/admin/people/find", `{"mail":"a@example.org"}`, 200, 401, ""},
		"finds, signed in":        {she, "POST", "/admin/people/find", `{"mail":"she@example.org"}`, 200, 403, ""},
		"finds":                   {operator, "POST", "/admin/people/find", `{"mail":"a@example.org"}`, 200, 200, "POST " + find + ` {"mail":"a@example.org","by":"` + person + `"}`},
		"finds as another":        {operator, "POST", "/admin/people/find", `{"mail":"a@example.org","by":"x"}`, 200, 400, ""},
		"an address in the query": {operator, "GET", "/admin/people/find?mail=a@example.org", "", 200, 405, ""},
	} {
		got, status = "", c.says
		req := httptest.NewRequest(c.method, "/api/v1"+c.path, strings.NewReader(c.body))
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		if c.who != nobody {
			req.Header.Set("Authorization", "Bearer s3cret")
			req.Header.Set(auth.ServiceUserIDHeader, person)
			req.Header.Set(auth.ServiceUserEmailHeader, "she@example.org")
		}
		if c.who == operator {
			req.Header.Set(auth.ServiceUserRolesHeader, "ADMIN")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != c.want || got != c.to {
			t.Errorf("%s: %d %s and %q, want %d and %q", name, w.Code, w.Body, got, c.want, c.to)
		}
	}
}
