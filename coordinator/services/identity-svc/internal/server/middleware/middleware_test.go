package middleware

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
)

func freshSigner(t *testing.T) *tokens.Signer {
	t.Helper()
	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	return tokens.NewSignerFromKeys(priv, "k1", "https://t.iogrid.org", []string{"x"}, 15*time.Minute)
}

func TestVerifyBearer_NoHeader_PassesThroughUnauthed(t *testing.T) {
	signer := freshSigner(t)
	called := false
	h := VerifyBearer(signer, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if _, ok := AuthedUser(r.Context()); ok {
			t.Errorf("expected no authed user")
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !called {
		t.Fatalf("handler not called")
	}
}

func TestVerifyBearer_ValidToken_SetsUser(t *testing.T) {
	signer := freshSigner(t)
	uid := uuid.New()
	tok, _, _ := signer.IssueAccessToken(uid, uuid.New(), "x@x.x", nil, nil, false, nil)

	called := false
	h := VerifyBearer(signer, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		gotID, ok := AuthedUser(r.Context())
		if !ok || gotID != uid {
			t.Errorf("authed user mismatch: got %v ok=%v", gotID, ok)
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !called {
		t.Fatalf("handler not called")
	}
}

func TestRequireBearer_RejectsAnonymous(t *testing.T) {
	h := RequireBearer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Errorf("handler should not have been called")
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

func TestRequireStepUp_RequiresFlag(t *testing.T) {
	h := RequireStepUp(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Errorf("handler should not have been called without step_up")
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
}

// --- BFF service-token bypass (#232) -------------------------------------
//
// These cover the Phase 0 stop-gap in VerifyBearer that lets the Next.js
// BFF assert a user identity on behalf of an authenticated browser
// session that does not yet hold a real identity-svc JWT. End state:
// the bypass is removed once the NextAuth→identity-svc token exchange
// ships.

func TestVerifyBearer_ServiceToken_SetsUserFromHeader(t *testing.T) {
	signer := freshSigner(t)
	t.Setenv("IOGRID_SERVICE_TOKEN", "shh-secret")
	uid := uuid.New()

	var seen uuid.UUID
	var sawClaims bool
	h := VerifyBearer(signer, nil, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		id, ok := AuthedUser(r.Context())
		if !ok {
			t.Fatalf("expected authed user via service-token path")
		}
		seen = id
		_, sawClaims = AuthedClaims(r.Context())
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer shh-secret")
	req.Header.Set("X-Iogrid-User-Id", uid.String())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if seen != uid {
		t.Fatalf("user id mismatch: got %s want %s", seen, uid)
	}
	// Step-up must NOT be claimable via the service-token path.
	if sawClaims {
		t.Fatalf("service-token path must not synthesize JWT claims")
	}
}

func TestVerifyBearer_ServiceToken_RefusedFromOutside(t *testing.T) {
	t.Setenv("IOGRID_SERVICE_TOKEN", "shh-secret")
	h := VerifyBearer(freshSigner(t), nil, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if id, ok := AuthedUser(r.Context()); ok {
			t.Errorf("a caller from outside is user %s", id)
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer shh-secret")
	req.Header.Set("X-Iogrid-User-Id", uuid.NewString())
	req.Header.Set("X-Iogrid-From-Outside", "1")
	h.ServeHTTP(httptest.NewRecorder(), req)
}

func TestVerifyBearer_ServiceToken_BadHeaderRejected(t *testing.T) {
	signer := freshSigner(t)
	t.Setenv("IOGRID_SERVICE_TOKEN", "shh-secret")

	h := VerifyBearer(signer, nil, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if _, ok := AuthedUser(r.Context()); ok {
			t.Errorf("malformed X-Iogrid-User-Id must not authenticate")
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer shh-secret")
	req.Header.Set("X-Iogrid-User-Id", "not-a-uuid")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
}

func TestVerifyBearer_ServiceToken_DisabledWhenEnvUnset(t *testing.T) {
	signer := freshSigner(t)
	t.Setenv("IOGRID_SERVICE_TOKEN", "")
	uid := uuid.New()

	h := VerifyBearer(signer, nil, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if _, ok := AuthedUser(r.Context()); ok {
			t.Errorf("service-token bypass must be disabled when env unset")
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer anything")
	req.Header.Set("X-Iogrid-User-Id", uid.String())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
}

func TestVerifyBearer_ServiceToken_WrongSecretFallsThroughToJWT(t *testing.T) {
	signer := freshSigner(t)
	t.Setenv("IOGRID_SERVICE_TOKEN", "shh-secret")
	uid := uuid.New()

	h := VerifyBearer(signer, nil, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Wrong secret — falls through to signer.Verify which rejects
		// the opaque token. Final state: no authed user.
		if _, ok := AuthedUser(r.Context()); ok {
			t.Errorf("wrong secret must not authenticate")
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer wrong-secret")
	req.Header.Set("X-Iogrid-User-Id", uid.String())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
}

// A token lives on for some minutes after the account is deleted, and the website names the user of its
// cookie. Both are then nobody, so nothing is written for that id again, and a new account can begin.
func TestVerifyBearer_ADeletedAccountIsNotSignedIn(t *testing.T) {
	const service = "the-service-token"
	t.Setenv("IOGRID_SERVICE_TOKEN", service)
	signer := freshSigner(t)
	here, deleted, unsure := uuid.New(), uuid.New(), uuid.New()
	h := VerifyBearer(signer, nil, func(_ context.Context, user uuid.UUID) (bool, error) {
		if user == unsure {
			return false, errors.New("the database does not answer")
		}
		return user == deleted, nil
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, ok := AuthedUser(r.Context()); ok {
			w.Header().Set("As", user.String())
		}
		if claims, _ := AuthedClaims(r.Context()); claims != nil {
			w.Header().Set("Claims", "yes")
		}
	}))
	for _, website := range []bool{false, true} {
		for user, want := range map[uuid.UUID]struct {
			status int
			as     string
		}{here: {200, here.String()}, deleted: {200, ""}, unsure: {500, ""}} {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			if website {
				req.Header.Set("Authorization", "Bearer "+service)
				req.Header.Set("X-Iogrid-User-Id", user.String())
			} else {
				token, _, err := signer.IssueAccessToken(user, uuid.New(), "x@example.org", nil, nil, false, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if as := w.Header().Get("As"); w.Code != want.status || as != want.as || (w.Header().Get("Claims") != "") != (as != "" && !website) {
				t.Errorf("website %t: %d as %q with %q, want %+v", website, w.Code, as, w.Header().Get("Claims"), want)
			}
		}
	}
}
