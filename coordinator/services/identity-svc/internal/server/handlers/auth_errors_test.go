package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/oauth/google"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/siws"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// authCalls makes the calls of one user and keeps what the service logs.
type authCalls struct {
	svc *auth.Service
	r   *chi.Mux
	me  uuid.UUID
	log bytes.Buffer
}

func newAuthCalls(o auth.Options, challenges siws.ChallengeStore) *authCalls {
	c := &authCalls{r: chi.NewRouter(), me: uuid.New()}
	o.Logger = slog.New(slog.NewTextHandler(&c.log, nil))
	c.svc = auth.New(o).WithSiwsChallenges(challenges)
	New(c.svc, o.Store, o.Logger).Mount(c.r)
	return c
}

func (c *authCalls) call(method, path, body string) (code int, errCode, message string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	c.r.ServeHTTP(w, req.WithContext(authmw.WithAuthedUser(req.Context(), c.me)))
	var answer errResp
	_ = json.Unmarshal(w.Body.Bytes(), &answer)
	return w.Code, answer.Code, answer.Message
}

// isOurs checks an answer to a call that failed through no fault of the caller:
// it says to try again and not why, and the log has one line about it, without
// what the caller has sent.
func (c *authCalls) isOurs(t *testing.T, code int, errCode, message string, secrets ...string) {
	t.Helper()
	if code != http.StatusServiceUnavailable || errCode != "unavailable" || !strings.Contains(message, "try again") || strings.Contains(message, "127.0.0.1") {
		t.Errorf("%d %s %q, want 503 and the advice to try again", code, errCode, message)
	}
	log := c.log.String()
	if n := strings.Count(log, "level=ERROR"); n != 1 || !strings.Contains(log, "route=/v1/") {
		t.Errorf("%d errors in the log, want one with the route:\n%s", n, log)
	}
	for _, secret := range secrets {
		if strings.Contains(log, secret) || strings.Contains(message, secret) {
			t.Errorf("%q is in the log or in the answer:\n%s%s", secret, log, message)
		}
	}
	c.log.Reset()
}

type noInternet struct{}

func (noInternet) Do(*http.Request) (*http.Response, error) {
	return nil, errors.New("no route to host")
}

const (
	aWallet = "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"
	aToken  = "the-token-of-the-caller"
)

// appleToken has the form of a token of Apple and is signed by nobody.
func appleToken() string {
	part := base64.RawURLEncoding.EncodeToString
	return part([]byte(`{"alg":"RS256","kid":"k"}`)) + "." + part([]byte(`{"sub":"s"}`)) + "." + part([]byte("x"))
}

// While the database, Valkey or Apple is away, nobody knows whether a link, a
// token or a signature is good. So nobody is told that theirs is not.
func TestAFaultOfOursIsNoRefusal(t *testing.T) {
	away, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/none?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer away.Close()
	valkey := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	defer func() { _ = valkey.Close() }()
	withGoogle, err := google.New(google.Config{ClientID: "id", ClientSecret: "secret", RedirectURL: "http://localhost/callback"}, valkey)
	if err != nil {
		t.Fatal(err)
	}
	c := newAuthCalls(auth.Options{
		Store:        store.New(away),
		Google:       withGoogle,
		Apple:        auth.NewAppleValidator(auth.NewJWKSCache("https://apple.example/keys", 0, noInternet{})),
		AppleSubSalt: []byte("salt"),
	}, &siws.RedisChallengeStore{Client: valkey})
	for _, call := range []struct{ method, path, body string }{
		{http.MethodPost, "/v1/auth/magic-link/complete", `{"token":"` + aToken + `"}`},
		{http.MethodGet, "/v1/auth/magic-link/complete?token=" + aToken, ""},
		{http.MethodPost, "/v1/auth/step-up/complete", `{"magic_link_token":"` + aToken + `"}`},
		{http.MethodPost, "/v1/auth/refresh", `{"refresh_token":"` + aToken + `"}`},
		{http.MethodPost, "/v1/auth/sign-out", `{"refresh_token":"` + aToken + `"}`},
		{http.MethodPost, "/v1/auth/google/start", `{}`},
		{http.MethodPost, "/v1/auth/siws/start", `{"wallet_address":"` + aWallet + `"}`},
		{http.MethodPost, "/v1/auth/siws/complete", `{"wallet_address":"` + aWallet + `","signature":"s"}`},
		{http.MethodPost, "/v1/identity/apple-signin", `{"identity_token":"` + appleToken() + `"}`},
		{http.MethodDelete, "/v1/wallets/" + aWallet, ""},
		{http.MethodDelete, "/v1/sessions/" + uuid.NewString(), ""},
	} {
		t.Run(call.method+call.path, func(t *testing.T) {
			code, errCode, message := c.call(call.method, call.path, call.body)
			c.isOurs(t, code, errCode, message, aToken, aWallet, appleToken())
		})
	}
}

// What the caller can mend is said in its own words, and is no line in the log.
func TestARefusalSaysWhy(t *testing.T) {
	withApple := auth.NewAppleValidator(auth.NewJWKSCache("https://apple.example/keys", 0, noInternet{}))
	for _, call := range []struct {
		method, path, body string
		code               int
		errCode, says      string
		o                  auth.Options
	}{
		{method: http.MethodPost, path: "/v1/auth/magic-link/complete", body: `{}`, code: 401, errCode: "unauthenticated", says: "missing token"},
		{method: http.MethodGet, path: "/v1/auth/magic-link/complete", code: 401, errCode: "unauthenticated", says: "missing token"},
		{method: http.MethodPost, path: "/v1/auth/step-up/complete", body: `{}`, code: 401, errCode: "unauthenticated", says: "missing token"},
		{method: http.MethodPost, path: "/v1/auth/refresh", body: `{}`, code: 401, errCode: "unauthenticated", says: "missing refresh token"},
		{method: http.MethodPost, path: "/v1/auth/google/start", body: `{"return_to":"https://elsewhere.example/"}`, code: 400, errCode: "invalid_argument", says: "not allowed"},
		{method: http.MethodPost, path: "/v1/auth/google/start", body: `{}`, code: 501, errCode: "not_configured", says: "Google"},
		{method: http.MethodPost, path: "/v1/auth/google/complete", body: `{}`, code: 501, errCode: "not_configured", says: "Google"},
		{method: http.MethodPost, path: "/v1/auth/siws/start", body: `{"wallet_address":"w"}`, code: 400, errCode: "invalid_argument", says: "invalid wallet address"},
		{method: http.MethodPost, path: "/v1/auth/siws/complete", body: `{"wallet_address":"w"}`, code: 401, errCode: "unauthenticated", says: "invalid wallet address"},
		{method: http.MethodPost, path: "/v1/auth/siws/complete", body: `{"wallet_address":"` + aWallet + `"}`, code: 401, errCode: "unauthenticated", says: "challenge not found"},
		{method: http.MethodDelete, path: "/v1/wallets/w", code: 400, errCode: "invalid_argument", says: "invalid wallet address"},
		{method: http.MethodPost, path: "/v1/identity/apple-signin", body: `{"identity_token":"x"}`, code: 501, errCode: "not_configured", says: "apple"},
		{method: http.MethodPost, path: "/v1/identity/apple-signin", body: `{"identity_token":"x"}`, code: 401, errCode: "unauthenticated", says: "token invalid",
			o: auth.Options{Apple: withApple, AppleSubSalt: []byte("salt")}},
	} {
		c := newAuthCalls(call.o, siws.NewMemoryChallengeStore())
		code, errCode, message := c.call(call.method, call.path, call.body)
		if code != call.code || errCode != call.errCode || !strings.Contains(message, call.says) {
			t.Errorf("%s %s %s: %d %s %q, want %d %s and %q", call.method, call.path, call.body, code, errCode, message, call.code, call.errCode, call.says)
		}
		if c.log.Len() > 0 {
			t.Errorf("%s %s %s is in the log:\n%s", call.method, call.path, call.body, &c.log)
		}
	}
}
