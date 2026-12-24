package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

func TestIndex(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodGet, "/v1/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status: %d body=%s", w.Code, w.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["service"] != "identity-svc" {
		t.Fatalf("service: %q", body["service"])
	}
}

func TestGoogle_NotConfigured(t *testing.T) {
	r := chi.NewRouter()
	New(&auth.Service{}, nil, nil).Mount(r)
	for path, body := range map[string]string{"start": `{}`, "complete": `{"code":"c","state":"s"}`} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/auth/google/"+path, strings.NewReader(body)))
		if w.Code != http.StatusNotImplemented || !strings.Contains(w.Body.String(), "not_configured") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestSessionsList_RequiresBearer(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodGet, "/v1/sessions/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestBundleToJSON_Shape(t *testing.T) {
	now := time.Now()
	uid := uuid.New()
	b := &auth.Bundle{
		AccessToken:           "AT",
		AccessTokenExpiresAt:  now,
		RefreshToken:          "RT",
		RefreshTokenExpiresAt: now,
		NewUser:               true,
		Merged:                false,
		User: &store.User{
			ID:           uid,
			PrimaryEmail: "alice@example.com",
			DisplayName:  "Alice",
			Roles:        []string{"USER_ROLE_CUSTOMER"},
		},
	}
	got := bundleToJSON(b)
	if got["access_token"] != "AT" {
		t.Errorf("access_token: %v", got["access_token"])
	}
	if got["new_user"] != true {
		t.Errorf("new_user: %v", got["new_user"])
	}
	user, ok := got["user"].(map[string]any)
	if !ok {
		t.Fatalf("user not a map: %T", got["user"])
	}
	if user["primary_email"] != "alice@example.com" {
		t.Errorf("user.primary_email: %v", user["primary_email"])
	}
}

func TestUpdateUser_RejectsCrossUser(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodPatch, "/v1/users/"+uuid.New().String(), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
}

// SIWS wallet endpoints — sanity checks at the route layer. End-to-end
// behaviour lives in internal/auth/siws_integration_test.go (requires
// dockertest Postgres).

func TestWallets_List_RequiresBearer(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodGet, "/v1/wallets/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestWallets_Unbind_RequiresBearer(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodDelete, "/v1/wallets/SomeBase58Addr", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestRequestMagicLink_RejectsMalformedBody(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodPost, "/v1/auth/magic-link/request", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// Empty body decodes to {} → Auth.RequestMagicLink errors on empty
	// email → 400. We hit a nil-Auth panic if not protected, so this
	// test also confirms the unauthenticated path returns gracefully.
	if w.Code != http.StatusBadRequest && w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 400/500, got %d body=%s", w.Code, w.Body.String())
	}
}

// /v1/me/preferred-landing-role — EPIC #422 /welcome picker seam.

func TestSetPreferredLandingRole_RequiresBearer(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodPut, "/v1/me/preferred-landing-role",
		strings.NewReader(`{"role":"provider"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
}

// /v1/me/notification-prefs — Refs #631 notification-preferences seam.

func TestGetNotificationPrefs_RequiresBearer(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodGet, "/v1/me/notification-prefs", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestSetNotificationPrefs_RequiresBearer(t *testing.T) {
	api := New(nil, nil, nil)
	r := chi.NewRouter()
	api.Mount(r)

	req := httptest.NewRequest(http.MethodPut, "/v1/me/notification-prefs",
		strings.NewReader(`{"prefs":{"security_alerts":{"email":true,"in_app":true}}}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
}

// A non-object `prefs` value must be rejected with 400 BEFORE the
// handler touches the (nil) store, so the validation branch is what we
// exercise here — no Postgres required.
func TestSetNotificationPrefs_RejectsNonObject(t *testing.T) {
	api := New(nil, nil, nil)
	authed := uuid.New()

	req := httptest.NewRequest(http.MethodPut, "/v1/me/notification-prefs",
		strings.NewReader(`{"prefs": "not-an-object"}`))
	req = req.WithContext(authmw.WithAuthedUser(req.Context(), authed))
	w := httptest.NewRecorder()
	api.setNotificationPrefs(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", w.Code, w.Body.String())
	}
}

// An address is read at the edge, before anything else sees it.
func TestAddressesAreReadAtTheEdge(t *testing.T) {
	me := uuid.New()
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(authmw.WithAuthedUser(r.Context(), me)))
		})
	})
	New(auth.New(auth.Options{}), nil, nil).Mount(r)
	for _, call := range []struct{ method, path, field string }{
		{http.MethodPost, "/v1/auth/magic-link/request", "email"},
		{http.MethodPatch, "/v1/users/" + me.String(), "primary_email"},
	} {
		for _, typed := range []string{"kate", "Kate <kate@example.org>", "kate@example.org (a\r\nb)", "kate@xn--bcher-kva.example", "kate@example.org,ann@example.org"} {
			body, _ := json.Marshal(map[string]string{call.field: typed})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(call.method, call.path, bytes.NewReader(body)))
			if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "kate") {
				t.Errorf("%s with %q: %d %s", call.path, typed, w.Code, w.Body)
			}
		}
	}
}

func TestPreferredLandingRoleAllowlist(t *testing.T) {
	// In-process check on the in-package allowlist map — doesn't need
	// the chi router. Catches anyone adding a new value without
	// updating the allowlist + matching the Postgres enum.
	for _, ok := range []string{"", "provider", "customer", "vpn"} {
		if _, present := validPreferredLandingRoles[ok]; !present {
			t.Fatalf("expected %q to be a valid preferred-landing-role", ok)
		}
	}
	for _, bad := range []string{"admin", "vpn ", "Provider", "anonymous", "operator"} {
		if _, present := validPreferredLandingRoles[bad]; present {
			t.Fatalf("expected %q to NOT be a valid preferred-landing-role", bad)
		}
	}
}

// ipLimiter refuses everybody and keeps how the callers were counted.
type ipLimiter struct{ keys map[string]int }

func (l *ipLimiter) Allow(_ context.Context, _ time.Duration, limits ...ratelimit.Limit) (bool, error) {
	for _, limit := range limits {
		if !strings.HasPrefix(limit.Key, "ml:email:") {
			l.keys[limit.Key]++
		}
	}
	return false, nil
}

func TestRequestMagicLink_InventedAddressesAreOneClient(t *testing.T) {
	l := &ipLimiter{keys: map[string]int{}}
	r := chi.NewRouter()
	New(&auth.Service{Limiter: l}, nil, nil).Mount(r)

	for i := range 10 {
		invented := fmt.Sprintf("198.51.100.%d", i)
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/magic-link/request",
			strings.NewReader(fmt.Sprintf(`{"email":"user%d@example.com"}`, i)))
		req.Header.Set("X-Real-IP", invented)
		req.Header.Set("X-Forwarded-For", invented+", 203.0.113.7")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	}
	if len(l.keys) != 1 || l.keys["ml:ip:203.0.113.7"] != 10 {
		t.Fatalf("clients counted: %v, want 203.0.113.7 ten times", l.keys)
	}
}

// When the entry in front does not pass the caller's address on, no caller gets a
// count of their own by inventing one.
func TestRequestMagicLink_WithoutAnAddressNoneCanBeInvented(t *testing.T) {
	l := &ipLimiter{keys: map[string]int{}}
	r := chi.NewRouter()
	New(auth.New(auth.Options{Limiter: l}), nil, nil).Mount(r)

	for i, header := range []http.Header{
		{},
		{"X-Forwarded-For": {"10.42.0.1"}},
		{"X-Forwarded-For": {"198.51.100.1, 10.42.0.1"}},
		{"X-Forwarded-For": {"198.51.100.2", "fd00::1"}},
		{"X-Real-Ip": {"198.51.100.3"}, "Forwarded": {"for=198.51.100.4"}},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/magic-link/request",
			strings.NewReader(fmt.Sprintf(`{"email":"user%d@example.com"}`, i)))
		req.RemoteAddr = "10.42.0.9:4711"
		req.Header = header
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusTooManyRequests {
			t.Errorf("%v: status %d: %s", header, w.Code, w.Body)
		}
	}
	if len(l.keys) != 1 || l.keys["ml:unknown-ip"] != 5 {
		t.Errorf("callers counted: %v, want the common count five times", l.keys)
	}
}
