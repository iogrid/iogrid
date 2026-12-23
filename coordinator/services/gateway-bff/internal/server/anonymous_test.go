package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

type noJWT struct{}

func (noJWT) Verify(string) (*auth.Claims, error) { return nil, errors.New("no") }

func startBFF(serviceToken string) chi.Router {
	r := chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: serviceToken}, Clients: &clients.Set{}, Verifier: noJWT{}})(r)
	return r
}

func send(h http.Handler, method, path, bearer, body string) int {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

// This service answers every path of api.iogrid.org that is not routed
// elsewhere. A route added without a login check fails here.
func TestAPIRoutesRefuseAnonymous(t *testing.T) {
	public := map[string]bool{
		"POST /api/v1/account/sign-in/google":          true, // signing in
		"POST /api/v1/account/sign-in/google/complete": true,
		"POST /api/v1/account/sign-in/magic":           true,
		"POST /api/v1/account/sign-in/magic/complete":  true,
		"POST /api/v1/account/sign-out":                true, // the refresh token in the body is the credential
		"POST /api/v1/onboard/poll":                    true, // the pairing code is
		"GET /api/v1/offramp/providers":                true, // static list of partners
		"POST /api/v1/webhooks/offramp/{providerName}": true, // billing-svc checks the partner's signature
	}
	bff, n := startBFF("s3cret"), 0
	err := chi.Walk(bff, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.ReplaceAll(strings.TrimSuffix(route, "/"), "/*", "")
		if !strings.HasPrefix(route, "/api/v1/") || public[method+" "+route] {
			return nil
		}
		n++
		path := strings.NewReplacer("{id}", "11111111-1111-4111-8111-111111111111", "{", "", "}", "").Replace(route)
		code := send(bff, method, path, "", "{}")
		if code == http.StatusNotFound { // registered with a trailing slash
			code = send(bff, method, path+"/", "", "{}")
		}
		if code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Errorf("%s %s without a login: %d", method, route, code)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 50 {
		t.Errorf("only %d routes checked", n)
	}
}

// The quarterly transparency report is published under our name.
func TestTransparencyPublishNeedsAToken(t *testing.T) {
	const path, report = "/api/v1/transparency/publish", `{"year":2026,"quarter":4}`
	for name, c := range map[string]struct {
		configured, sent string
		want             int
	}{
		"nothing sent":            {"s3cret", "", http.StatusUnauthorized},
		"wrong token":             {"s3cret", "wrong", http.StatusUnauthorized},
		"no token configured":     {"", "", http.StatusUnauthorized},
		"the CronJob's own token": {"s3cret", "s3cret", http.StatusAccepted},
	} {
		if code := send(startBFF(c.configured), http.MethodPost, path, c.sent, report); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
}
