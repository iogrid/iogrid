package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/ratelimit"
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
		"GET /api/v1/offramp/providers":                true, // static list of partners
		"POST /api/v1/webhooks/offramp/{providerName}": true, // billing-svc checks the partner's signature
		"POST /api/v1/webhooks/ping":                   true, // billing-svc checks Ping's signature, then asks Ping
		"GET /api/v1/payments/{id}":                    true, // the two ids of an order, which nobody can guess, are the credential
		"POST /api/v1/ask":                             true, // somebody without an invitation asks for one
		"POST /api/v1/tell-me":                         true, // or wants to hear when something opens
		"GET /api/v1/earn/open":                        true, // a setting of ours, the same for all
		"POST /api/v1/wallet-proofs":                   true, // billing-svc checks the proof, and it becomes nobody's wallet before a login says yes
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

// The two limits for requests without a login are the ones of the settings.
func TestLimitsWithoutALogin(t *testing.T) {
	t.Setenv(auth.ServiceTokenEnv, "service")
	synctest.Test(t, func(t *testing.T) { // no time passes between the requests
		var out bytes.Buffer
		r := chi.NewRouter()
		Mount(Deps{
			Config:                   &config.Config{AnonymousUnknownIPRatePerSec: 7, AnonymousUnknownIPBurst: 30, ServiceToken: "service"},
			Clients:                  &clients.Set{},
			Verifier:                 noJWT{},
			AuthedLimiter:            ratelimit.New(1, 1, 0),
			AnonLimiter:              ratelimit.New(1, 4, 0),
			TransparencyPublishToken: "publish",
			Logger:                   slog.New(slog.NewTextHandler(&out, nil)),
		})(r)
		header := http.Header{}
		passed := func(address string) (passed int) {
			for range 35 {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/offramp/providers", nil)
				req.Header = header.Clone()
				req.Header.Set("X-Forwarded-For", address)
				w := httptest.NewRecorder()
				if r.ServeHTTP(w, req); w.Code != http.StatusTooManyRequests {
					passed++
				}
			}
			return passed
		}
		check := func(address string, want int) {
			t.Helper()
			if got := passed(address); got != want {
				t.Errorf("%s: %d of 35 requests passed, want %d", address, got, want)
			}
		}
		// A service of ours has no such limit and uses up nothing of it.
		for _, token := range []string{"service", "publish"} {
			header.Set("Authorization", "Bearer "+token)
			check("10.42.0.1", 35)
		}
		// Who is signed in at the website, which asks for them, has the limit of a user.
		header.Set("Authorization", "Bearer service")
		header.Set(auth.ServiceUserIDHeader, "11111111-1111-4111-8111-111111111111")
		check("10.42.0.1", 1)
		header.Del(auth.ServiceUserIDHeader)
		if out.Len() != 0 {
			t.Errorf("the log says %s", out.String())
		}
		// The token counts only inside, and a wrong one is none.
		header.Set("X-Iogrid-From-Outside", "1")
		check("203.0.113.8", 4)
		header = http.Header{"Authorization": {"Bearer other"}}
		check("203.0.113.9", 4)
		header = http.Header{}
		check("10.42.0.1", 30)
		check("203.0.113.7", 4)
		time.Sleep(time.Second)
		check("10.42.0.1", 7)
		check("203.0.113.7", 1)
	})
}

type anyJWT struct{ claims auth.Claims }

func (v anyJWT) Verify(string) (*auth.Claims, error) { return &v.claims, nil }

type identifierRecorder struct {
	clients.IdentityClient
	stored []string
}

func (i *identifierRecorder) EnsureIdentifier(_ context.Context, r *identityv1.EnsureIdentifierRequest) (*identityv1.EnsureIdentifierResponse, error) {
	i.stored = append(i.stored, r.GetUserId().GetValue()+" "+r.GetVerifiedEmail())
	return &identityv1.EnsureIdentifierResponse{}, nil
}

// identity-svc stores the e-mail of this call as verified and later signs its
// owner in to the account, so a user must not be able to name one himself.
func TestIdentifiersAreRegisteredByTheWebOnly(t *testing.T) {
	const user, body = "11111111-1111-4111-8111-111111111111", `{"kind":"IDENTIFIER_KIND_MAGIC_LINK","verified_email":"victim@example.org"}`
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	ids, jwt := &identifierRecorder{}, anyJWT{}
	jwt.claims.Subject = user
	r := chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Clients: &clients.Set{Identity: ids}, Verifier: jwt})(r)

	if code := send(r, http.MethodPost, "/api/v1/me/identifiers", "a-user's-login", body); code != http.StatusUnauthorized || len(ids.stored) != 0 {
		t.Errorf("a signed-in user: %d, stored %q", code, ids.stored)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/me/identifiers", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer s3cret")
	req.Header.Set(auth.ServiceUserIDHeader, user)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || len(ids.stored) != 1 || ids.stored[0] != user+" victim@example.org" {
		t.Errorf("the web's server: %d %s, stored %q", w.Code, w.Body, ids.stored)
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
