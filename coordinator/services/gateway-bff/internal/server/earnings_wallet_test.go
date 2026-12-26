package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// The wallet somebody is paid to is his own, and a new one needs a sign-in of the last minutes.
func TestAnOwnerSetsHisWallet(t *testing.T) {
	const owner = "44444444-4444-4444-4444-444444444444"
	const wallet, choice = "/api/v1/provide/earnings/wallet", "/api/v1/provide/earnings/choice"
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	var got string
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(body))
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"code":"number_expired"}`)
	}))
	defer billing.Close()
	token := anyJWT{}
	token.claims.Subject = owner
	router := func(v auth.Verifier) http.Handler {
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: v, Clients: &clients.Set{
			BillingRaw: clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()},
		}})(r)
		return r
	}
	proven := token
	proven.claims.StepUp = true

	const minute = time.Minute
	never := time.Duration(-1 << 40)
	for name, c := range map[string]struct {
		from   http.Handler
		bearer string
		signed time.Duration // ago
		method string
		path   string
		body   string
		want   int
		to     string
	}{
		"which one he has": {method: "GET", path: wallet, signed: never, want: 409, to: "GET /v1/earnings/" + owner + "/wallet"},

		"where it goes": {method: "GET", path: choice, signed: never, want: 409, to: "GET /v1/earnings/" + owner + "/choice"},
		"sends it elsewhere": {
			method: "PUT", path: choice, signed: never, body: `{"goes_to":"wallet"}`, want: 409,
			to: "PUT /v1/earnings/" + owner + `/choice {"goes_to":"wallet"}`,
		},
		"sends another's elsewhere": {method: "PUT", path: choice, signed: minute, body: `{"goes_to":"wallet","owner":"x"}`, want: 400},

		"asks, just signed in":  {path: wallet + "/ask", signed: minute, body: `{"wallet":"w"}`, want: 409, to: "POST /v1/earnings/" + owner + `/wallet/ask {"wallet":"w"}`},
		"asks, an hour later":   {path: wallet + "/ask", signed: 60 * minute, body: `{"wallet":"w"}`, want: 403},
		"asks, six minutes":     {path: wallet + "/ask", signed: 6 * minute, body: `{"wallet":"w"}`, want: 403},
		"asks, nobody says so":  {path: wallet + "/ask", signed: never, body: `{"wallet":"w"}`, want: 403},
		"asks, from the future": {path: wallet + "/ask", signed: -60 * minute, body: `{"wallet":"w"}`, want: 403},
		"asks for another":      {path: wallet + "/ask", signed: minute, body: `{"wallet":"w","owner":"x"}`, want: 400},
		"asks, a token says when he signed in": {
			from: router(token), bearer: "a token", path: wallet + "/ask", signed: minute, body: `{"wallet":"w"}`, want: 403,
		},
		"asks, a token with the second proof": {
			from: router(proven), bearer: "a token", path: wallet + "/ask", signed: never, body: `{"wallet":"w"}`, want: 409,
			to: "POST /v1/earnings/" + owner + `/wallet/ask {"wallet":"w"}`,
		},

		"sets it": {
			path: wallet, signed: never, body: `{"wallet":"w","number":"n","signature":"s"}`, want: 409,
			to: "POST /v1/earnings/" + owner + `/wallet {"mail_to":"ada@example.org","number":"n","signature":"s","wallet":"w"}`,
		},
		"sets it, mail to another": {path: wallet, signed: minute, body: `{"wallet":"w","number":"n","signature":"s","mail_to":"x@example.org"}`, want: 400},

		"takes it back":                  {path: wallet + "/undo", signed: never, body: `{"id":7}`, want: 409, to: "POST /v1/earnings/" + owner + `/wallet/undo {"id":7,"mail_to":"ada@example.org"}`},
		"takes it back, mail to another": {path: wallet + "/undo", signed: minute, body: `{"id":7,"mail_to":"x@example.org"}`, want: 400},

		"nobody asks":          {bearer: "none", path: wallet + "/ask", signed: minute, body: `{"wallet":"w"}`, want: 401},
		"nobody sets it":       {bearer: "none", path: wallet, signed: minute, body: `{}`, want: 401},
		"nobody takes it back": {bearer: "none", path: wallet + "/undo", signed: minute, body: `{}`, want: 401},
		"nobody looks":         {bearer: "none", method: "GET", path: wallet, signed: minute, want: 401},
	} {
		if c.from == nil {
			c.from = router(anyJWT{})
		}
		if c.method == "" {
			c.method = "POST"
		}
		if c.bearer == "" {
			c.bearer = "s3cret"
		}
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		if c.bearer != "none" {
			r.Header.Set("Authorization", "Bearer "+c.bearer)
		}
		r.Header.Set(auth.ServiceUserIDHeader, owner)
		r.Header.Set(auth.ServiceUserEmailHeader, "ada@example.org")
		if c.signed != never {
			r.Header.Set(auth.ServiceSignedInHeader, time.Now().Add(-c.signed).UTC().Format(time.RFC3339))
		}
		w := httptest.NewRecorder()
		got = ""
		c.from.ServeHTTP(w, r)
		if w.Code != c.want || got != c.to {
			t.Errorf("%s: %d, billing-svc got %q; want %d and %q", name, w.Code, got, c.want, c.to)
		}
		if c.want == 403 && !strings.Contains(w.Body.String(), `"sign_in_again"`) {
			t.Errorf("%s: the page is not told to offer a new sign-in: %s", name, w.Body)
		}
	}
}
