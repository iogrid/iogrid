package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// claimsForUser builds an *auth.Claims for a specific user id so the
// per-test handle-collision case can simulate a *second* user trying to
// claim the same handle. Mirrors the withAuth helper in handlers_test.go.
func claimsForUser(userID string) *auth.Claims {
	c := &auth.Claims{}
	c.RegisteredClaims = jwt.RegisteredClaims{Subject: userID}
	return c
}

func aWorkspace() (uuid.UUID, error) { return uuid.New(), nil }

// newOnboarding is an API whose identity-svc makes workspaces and writes down who makes a key.
func newOnboarding(t *testing.T) *API {
	w := newWorld(t)
	w.api.Workspaces = &stubWorkspaceClient{createResp: &identityv1.CreateWorkspaceResponse{Workspace: &identityv1.Workspace{Id: &commonv1.UUID{Value: leaverOwn}}}}
	return w.api
}

// The workspace is one of identity-svc and the key has a maker, so both end with the account.
func TestOnboardCustomer_EndsWithTheAccount(t *testing.T) {
	w := newWorld(t)
	w.api.WithCustomerOnboardStore(NewMemoryCustomerOnboardStore())
	team := &stubWorkspaceClient{err: connect.NewError(connect.CodeUnavailable, errors.New("away"))}
	w.api.Workspaces = team
	ask := func() *httptest.ResponseRecorder {
		w.calls = nil
		rec := httptest.NewRecorder()
		w.api.OnboardCustomer(rec, withAuth(onboardCustomerReq(map[string]any{"handle": "example-prod", "display_name": "Example"})))
		return rec
	}
	if rec := ask(); rec.Code != http.StatusServiceUnavailable || len(w.calls) != 0 {
		t.Errorf("identity-svc is away: %d %s, %q", rec.Code, rec.Body, w.calls)
	}
	team.err = nil
	team.createResp = &identityv1.CreateWorkspaceResponse{Workspace: &identityv1.Workspace{Id: &commonv1.UUID{Value: leaverOwn}}}
	rec := ask()
	var made CustomerOnboardResponse
	mustReadJSON(t, rec.Body, &made)
	want := `identity POST /internal/v1/keys {"id":"` + made.APIKey.ID.String() + `","workspace_id":"` + leaverOwn + `","maker":"` + fakeUserID + `"}`
	if rec.Code != http.StatusCreated || made.WorkspaceID != leaverOwn || team.lastCreateReq.GetName() != "Example" || !slices.Equal(w.calls, []string{want}) {
		t.Errorf("%d, workspace %s named %q, %q", rec.Code, made.WorkspaceID, team.lastCreateReq.GetName(), w.calls)
	}
	// The account is being deleted: identity-svc writes nothing down, and the key has ended.
	w.says["identity POST /internal/v1/keys"] = `403 {"code":"permission_denied"}`
	keys, _ := w.api.APIKeyStore.List(t.Context(), uuid.MustParse(leaverOwn))
	rec = ask()
	after, _ := w.api.APIKeyStore.List(t.Context(), uuid.MustParse(leaverOwn))
	if rec.Code != http.StatusForbidden || len(after) != len(keys) || strings.Contains(rec.Body.String(), "iog_") {
		t.Errorf("%d %s, %d keys, before %d", rec.Code, rec.Body, len(after), len(keys))
	}
}

// onboardCustomerReq builds a POST /api/v1/onboard/customer request.
func onboardCustomerReq(body map[string]any) *http.Request {
	b, _ := json.Marshal(body)
	return httptest.NewRequest(http.MethodPost, "/api/v1/onboard/customer", bytes.NewReader(b))
}

func TestOnboardCustomer_RequiresAuth(t *testing.T) {
	api := newOnboarding(t).WithCustomerOnboardStore(NewMemoryCustomerOnboardStore())
	w := httptest.NewRecorder()
	api.OnboardCustomer(w, onboardCustomerReq(map[string]any{
		"handle":       "vcard-prod",
		"display_name": "vCard Production",
	}))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", w.Code)
	}
}

func TestOnboardCustomer_RejectsMalformedHandle(t *testing.T) {
	cases := []string{
		"",           // empty
		"a",          // too short (1 char)
		"ab",         // too short (2 chars)
		"-leading",   // starts with -
		"1vcard",     // starts with digit
		"VCardProd",  // uppercase
		"vcard prod", // space
		"vcard_prod", // underscore
		"vcard-",     // trailing -
		strings.Repeat("a", 33), // too long
	}
	for _, h := range cases {
		t.Run(h, func(t *testing.T) {
			api := newOnboarding(t).WithCustomerOnboardStore(NewMemoryCustomerOnboardStore())
			r := withAuth(onboardCustomerReq(map[string]any{
				"handle":       h,
				"display_name": "vCard",
			}))
			w := httptest.NewRecorder()
			api.OnboardCustomer(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("handle %q: want 400, got %d (body=%s)", h, w.Code, w.Body.String())
			}
		})
	}
}

func TestOnboardCustomer_RejectsReservedHandle(t *testing.T) {
	for _, h := range []string{"admin", "iogrid", "api", "billing"} {
		t.Run(h, func(t *testing.T) {
			api := newOnboarding(t).WithCustomerOnboardStore(NewMemoryCustomerOnboardStore())
			r := withAuth(onboardCustomerReq(map[string]any{
				"handle":       h,
				"display_name": "Reserved",
			}))
			w := httptest.NewRecorder()
			api.OnboardCustomer(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("reserved %q: want 400, got %d", h, w.Code)
			}
			if !strings.Contains(w.Body.String(), "reserved") {
				t.Fatalf("response must explain reservation: %s", w.Body.String())
			}
		})
	}
}

func TestOnboardCustomer_RejectsMalformedBillingEmail(t *testing.T) {
	api := newOnboarding(t).WithCustomerOnboardStore(NewMemoryCustomerOnboardStore())
	r := withAuth(onboardCustomerReq(map[string]any{
		"handle":        "vcard-prod",
		"display_name":  "vCard",
		"billing_email": "not-an-email",
	}))
	w := httptest.NewRecorder()
	api.OnboardCustomer(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", w.Code)
	}
}

func TestOnboardCustomer_HappyPathReturnsKeyOnce(t *testing.T) {
	api := newOnboarding(t).WithCustomerOnboardStore(NewMemoryCustomerOnboardStore())
	api.ProxyEndpoint = "proxy.example.org:1443"
	r := withAuth(onboardCustomerReq(map[string]any{
		"handle":                  "vcard-prod",
		"display_name":            "Example App — Production",
		"billing_email":           "billing@example.org",
		"initial_api_key_label":   "linkedin-enrich-cronjob",
	}))
	w := httptest.NewRecorder()
	api.OnboardCustomer(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d (body=%s)", w.Code, w.Body.String())
	}
	var resp CustomerOnboardResponse
	mustReadJSON(t, w.Body, &resp)

	if resp.Handle != "vcard-prod" {
		t.Errorf("handle: %q", resp.Handle)
	}
	if resp.DisplayName != "Example App — Production" {
		t.Errorf("display_name: %q", resp.DisplayName)
	}
	if resp.BillingEmail != "billing@example.org" {
		t.Errorf("billing_email: %q", resp.BillingEmail)
	}
	if resp.WorkspaceID == "" {
		t.Error("workspace_id empty")
	}
	if resp.APIKey.Plaintext == "" {
		t.Error("api_key.plaintext must be returned on first signup")
	}
	if resp.APIKey.Label != "linkedin-enrich-cronjob" {
		t.Errorf("api_key.label: %q", resp.APIKey.Label)
	}
	if resp.ProxyEndpoint != "proxy.example.org:1443" || !resp.ProxyAvailable {
		t.Errorf("proxy_endpoint: %q, proxy_available: %v", resp.ProxyEndpoint, resp.ProxyAvailable)
	}
	if !strings.Contains(resp.OnboardingGuide, "phase0") {
		t.Errorf("onboarding_guide should point at Phase 0 docs: %q", resp.OnboardingGuide)
	}
}

func TestOnboardCustomer_WithoutAProxy(t *testing.T) {
	api := newOnboarding(t).WithCustomerOnboardStore(NewMemoryCustomerOnboardStore())
	w := httptest.NewRecorder()
	api.OnboardCustomer(w, withAuth(onboardCustomerReq(map[string]any{"handle": "example-prod", "display_name": "Example"})))
	if body := w.Body.String(); w.Code != http.StatusCreated ||
		!strings.Contains(body, `"proxy_available":false`) || !strings.Contains(body, `"proxy_endpoint":""`) {
		t.Fatalf("%d %s", w.Code, body)
	}
}

func TestOnboardCustomer_HandleCollisionReturns409(t *testing.T) {
	store := NewMemoryCustomerOnboardStore()
	api := newOnboarding(t).WithCustomerOnboardStore(store)

	// First user claims the handle.
	r1 := withAuth(onboardCustomerReq(map[string]any{
		"handle":       "vcard-prod",
		"display_name": "vCard",
	}))
	w1 := httptest.NewRecorder()
	api.OnboardCustomer(w1, r1)
	if w1.Code != http.StatusCreated {
		t.Fatalf("first signup: want 201, got %d", w1.Code)
	}

	// Second DIFFERENT user tries the same handle → 409.
	r2 := httptest.NewRequest(http.MethodPost, "/api/v1/onboard/customer", bytes.NewReader([]byte(`{"handle":"vcard-prod","display_name":"Other"}`)))
	r2 = r2.WithContext(withClaimsForTest(r2.Context(), claimsForUser("99999999-9999-9999-9999-999999999999")))
	w2 := httptest.NewRecorder()
	api.OnboardCustomer(w2, r2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("collision: want 409, got %d (body=%s)", w2.Code, w2.Body.String())
	}
}

func TestOnboardCustomer_NoStoreReturns503(t *testing.T) {
	api := newAPI(t, &clients.Set{}) // no WithCustomerOnboardStore
	r := withAuth(onboardCustomerReq(map[string]any{
		"handle":       "vcard-prod",
		"display_name": "vCard",
	}))
	w := httptest.NewRecorder()
	api.OnboardCustomer(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d", w.Code)
	}
}

func TestMemoryCustomerOnboardStore_IdempotentReserve(t *testing.T) {
	s := NewMemoryCustomerOnboardStore()
	id1, err := s.Reserve("vcard-prod", "user-1", aWorkspace)
	if err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	id2, err := s.Reserve("vcard-prod", "user-1", aWorkspace)
	if err != nil {
		t.Fatalf("idempotent reserve: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("ids should match: %s vs %s", id1, id2)
	}
}

func TestMemoryCustomerOnboardStore_LookupByHandle(t *testing.T) {
	s := NewMemoryCustomerOnboardStore()
	id, _ := s.Reserve("vcard-prod", "user-1", aWorkspace)
	got, ok := s.LookupByHandle("vcard-prod")
	if !ok || got != id {
		t.Fatalf("lookup mismatch: ok=%v got=%s id=%s", ok, got, id)
	}
	if _, ok := s.LookupByHandle("nonexistent"); ok {
		t.Fatal("lookup should miss")
	}
}
