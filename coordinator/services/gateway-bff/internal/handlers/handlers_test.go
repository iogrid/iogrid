package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"

	abusev1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/antiabuse/v1"
	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
)

// --- shared mocks --------------------------------------------------------

type mockIdentity struct {
	getUser          func(context.Context, *identityv1.GetUserRequest) (*identityv1.GetUserResponse, error)
	updateUser       func(context.Context, *identityv1.UpdateUserRequest) (*identityv1.UpdateUserResponse, error)
	removeIdentifier func(context.Context, *identityv1.RemoveIdentifierRequest) (*identityv1.RemoveIdentifierResponse, error)
}

func (m *mockIdentity) GetUser(ctx context.Context, req *identityv1.GetUserRequest) (*identityv1.GetUserResponse, error) {
	return m.getUser(ctx, req)
}
func (m *mockIdentity) UpdateUser(ctx context.Context, req *identityv1.UpdateUserRequest) (*identityv1.UpdateUserResponse, error) {
	return m.updateUser(ctx, req)
}
func (m *mockIdentity) RemoveIdentifier(ctx context.Context, req *identityv1.RemoveIdentifierRequest) (*identityv1.RemoveIdentifierResponse, error) {
	if m.removeIdentifier == nil {
		return &identityv1.RemoveIdentifierResponse{}, nil
	}
	return m.removeIdentifier(ctx, req)
}
func (m *mockIdentity) EnsureIdentifier(ctx context.Context, req *identityv1.EnsureIdentifierRequest) (*identityv1.EnsureIdentifierResponse, error) {
	return &identityv1.EnsureIdentifierResponse{
		Identifier: &identityv1.Identifier{
			UserId:        req.GetUserId(),
			Kind:          req.GetKind(),
			VerifiedEmail: req.GetVerifiedEmail(),
			Subject:       req.GetSubject(),
		},
		Created: true,
	}, nil
}

type mockAuth struct {
	startGoogle         func(context.Context, *identityv1.StartGoogleSignInRequest) (*identityv1.StartGoogleSignInResponse, error)
	completeGoogle      func(context.Context, *identityv1.CompleteGoogleSignInRequest) (*identityv1.CompleteGoogleSignInResponse, error)
	requestMagic        func(context.Context, *identityv1.RequestMagicLinkRequest) (*identityv1.RequestMagicLinkResponse, error)
	completeMagic       func(context.Context, *identityv1.CompleteMagicLinkRequest) (*identityv1.CompleteMagicLinkResponse, error)
	refresh             func(context.Context, *identityv1.RefreshTokenRequest) (*identityv1.RefreshTokenResponse, error)
	signOut             func(context.Context, *identityv1.SignOutRequest) (*identityv1.SignOutResponse, error)
	listSessions        func(context.Context, *identityv1.ListSessionsRequest) (*identityv1.ListSessionsResponse, error)
	revokeSession       func(context.Context, *identityv1.RevokeSessionRequest) (*identityv1.RevokeSessionResponse, error)
	startSiwsBinding    func(context.Context, *identityv1.StartSiwsBindingRequest) (*identityv1.StartSiwsBindingResponse, error)
	completeSiwsBinding func(context.Context, *identityv1.CompleteSiwsBindingRequest) (*identityv1.CompleteSiwsBindingResponse, error)
	listBoundWallets    func(context.Context, *identityv1.ListBoundWalletsRequest) (*identityv1.ListBoundWalletsResponse, error)
	unbindWallet        func(context.Context, *identityv1.UnbindWalletRequest) (*identityv1.UnbindWalletResponse, error)
}

func (m *mockAuth) StartGoogleSignIn(ctx context.Context, req *identityv1.StartGoogleSignInRequest) (*identityv1.StartGoogleSignInResponse, error) {
	return m.startGoogle(ctx, req)
}
func (m *mockAuth) CompleteGoogleSignIn(ctx context.Context, req *identityv1.CompleteGoogleSignInRequest) (*identityv1.CompleteGoogleSignInResponse, error) {
	return m.completeGoogle(ctx, req)
}
func (m *mockAuth) RequestMagicLink(ctx context.Context, req *identityv1.RequestMagicLinkRequest) (*identityv1.RequestMagicLinkResponse, error) {
	return m.requestMagic(ctx, req)
}
func (m *mockAuth) CompleteMagicLink(ctx context.Context, req *identityv1.CompleteMagicLinkRequest) (*identityv1.CompleteMagicLinkResponse, error) {
	return m.completeMagic(ctx, req)
}
func (m *mockAuth) RefreshToken(ctx context.Context, req *identityv1.RefreshTokenRequest) (*identityv1.RefreshTokenResponse, error) {
	return m.refresh(ctx, req)
}
func (m *mockAuth) SignOut(ctx context.Context, req *identityv1.SignOutRequest) (*identityv1.SignOutResponse, error) {
	return m.signOut(ctx, req)
}
func (m *mockAuth) ListSessions(ctx context.Context, req *identityv1.ListSessionsRequest) (*identityv1.ListSessionsResponse, error) {
	return m.listSessions(ctx, req)
}
func (m *mockAuth) RevokeSession(ctx context.Context, req *identityv1.RevokeSessionRequest) (*identityv1.RevokeSessionResponse, error) {
	if m.revokeSession == nil {
		return &identityv1.RevokeSessionResponse{}, nil
	}
	return m.revokeSession(ctx, req)
}
func (m *mockAuth) StartSiwsBinding(ctx context.Context, req *identityv1.StartSiwsBindingRequest) (*identityv1.StartSiwsBindingResponse, error) {
	if m.startSiwsBinding == nil {
		return &identityv1.StartSiwsBindingResponse{}, nil
	}
	return m.startSiwsBinding(ctx, req)
}
func (m *mockAuth) CompleteSiwsBinding(ctx context.Context, req *identityv1.CompleteSiwsBindingRequest) (*identityv1.CompleteSiwsBindingResponse, error) {
	if m.completeSiwsBinding == nil {
		return &identityv1.CompleteSiwsBindingResponse{}, nil
	}
	return m.completeSiwsBinding(ctx, req)
}
func (m *mockAuth) ListBoundWallets(ctx context.Context, req *identityv1.ListBoundWalletsRequest) (*identityv1.ListBoundWalletsResponse, error) {
	if m.listBoundWallets == nil {
		return &identityv1.ListBoundWalletsResponse{}, nil
	}
	return m.listBoundWallets(ctx, req)
}
func (m *mockAuth) UnbindWallet(ctx context.Context, req *identityv1.UnbindWalletRequest) (*identityv1.UnbindWalletResponse, error) {
	if m.unbindWallet == nil {
		return &identityv1.UnbindWalletResponse{}, nil
	}
	return m.unbindWallet(ctx, req)
}

type mockDashboard struct {
	listEvents      func(context.Context, *providersv1.ListAuditEventsRequest) (*providersv1.ListAuditEventsResponse, error)
	streamEvents    func(context.Context, *providersv1.StreamAuditEventsRequest) (clients.AuditEventStream, error)
	earningsSummary func(context.Context, *providersv1.GetEarningsSummaryRequest) (*providersv1.GetEarningsSummaryResponse, error)
}

func (m *mockDashboard) ListAuditEvents(ctx context.Context, req *providersv1.ListAuditEventsRequest) (*providersv1.ListAuditEventsResponse, error) {
	return m.listEvents(ctx, req)
}
func (m *mockDashboard) StreamAuditEvents(ctx context.Context, req *providersv1.StreamAuditEventsRequest) (clients.AuditEventStream, error) {
	return m.streamEvents(ctx, req)
}
func (m *mockDashboard) GetEarningsSummary(ctx context.Context, req *providersv1.GetEarningsSummaryRequest) (*providersv1.GetEarningsSummaryResponse, error) {
	return m.earningsSummary(ctx, req)
}

type mockScheduling struct {
	getConfig    func(context.Context, *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error)
	updateConfig func(context.Context, *providersv1.UpdateSchedulingConfigRequest) (*providersv1.UpdateSchedulingConfigResponse, error)
	getState     func(context.Context, *providersv1.GetCurrentStateRequest) (*providersv1.GetCurrentStateResponse, error)
}

func (m *mockScheduling) GetSchedulingConfig(ctx context.Context, req *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error) {
	return m.getConfig(ctx, req)
}
func (m *mockScheduling) UpdateSchedulingConfig(ctx context.Context, req *providersv1.UpdateSchedulingConfigRequest) (*providersv1.UpdateSchedulingConfigResponse, error) {
	return m.updateConfig(ctx, req)
}
func (m *mockScheduling) GetCurrentState(ctx context.Context, req *providersv1.GetCurrentStateRequest) (*providersv1.GetCurrentStateResponse, error) {
	return m.getState(ctx, req)
}

// mockRegistration backs the ProviderRegistrationService read-side that
// /provide/* uses to gate by ownership.
type mockRegistration struct {
	listProviders      func(context.Context, *providersv1.ListProvidersRequest) (*providersv1.ListProvidersResponse, error)
	setPrimaryProvider func(context.Context, *providersv1.SetPrimaryProviderRequest) (*providersv1.SetPrimaryProviderResponse, error)
	issuePairingToken  func(context.Context, *providersv1.IssuePairingTokenRequest) (*providersv1.IssuePairingTokenResponse, error)
	getPairing         func(context.Context, *providersv1.GetPairingRequest) (*providersv1.GetPairingResponse, error)
}

func (m *mockRegistration) GetPairing(ctx context.Context, req *providersv1.GetPairingRequest) (*providersv1.GetPairingResponse, error) {
	return m.getPairing(ctx, req)
}

func (m *mockRegistration) IssuePairingToken(ctx context.Context, req *providersv1.IssuePairingTokenRequest) (*providersv1.IssuePairingTokenResponse, error) {
	return m.issuePairingToken(ctx, req)
}

func (m *mockRegistration) ListProviders(ctx context.Context, req *providersv1.ListProvidersRequest) (*providersv1.ListProvidersResponse, error) {
	if m.listProviders == nil {
		return &providersv1.ListProvidersResponse{}, nil
	}
	return m.listProviders(ctx, req)
}

func (m *mockRegistration) SetPrimaryProvider(ctx context.Context, req *providersv1.SetPrimaryProviderRequest) (*providersv1.SetPrimaryProviderResponse, error) {
	if m.setPrimaryProvider == nil {
		return &providersv1.SetPrimaryProviderResponse{}, nil
	}
	return m.setPrimaryProvider(ctx, req)
}

// staticRegistration returns a Registration mock that always reports the
// given list of providers as owned by the caller. Helper used by the
// /provide/* fan-out tests so each one doesn't re-declare the same
// boilerplate.
func staticRegistration(providers ...*providersv1.Provider) *mockRegistration {
	return &mockRegistration{
		listProviders: func(_ context.Context, _ *providersv1.ListProvidersRequest) (*providersv1.ListProvidersResponse, error) {
			return &providersv1.ListProvidersResponse{Providers: providers}, nil
		},
	}
}

type mockWorkloads struct {
	submit     func(context.Context, *workloadsv1.SubmitWorkloadRequest) (*workloadsv1.SubmitWorkloadResponse, error)
	get        func(context.Context, *workloadsv1.GetWorkloadRequest) (*workloadsv1.GetWorkloadResponse, error)
	list       func(context.Context, *workloadsv1.ListWorkloadsRequest) (*workloadsv1.ListWorkloadsResponse, error)
	cancel     func(context.Context, *workloadsv1.CancelWorkloadRequest) (*workloadsv1.CancelWorkloadResponse, error)
	streamEv   func(context.Context, *workloadsv1.StreamWorkloadEventsRequest) (clients.WorkloadEventStream, error)
}

func (m *mockWorkloads) SubmitWorkload(ctx context.Context, req *workloadsv1.SubmitWorkloadRequest) (*workloadsv1.SubmitWorkloadResponse, error) {
	return m.submit(ctx, req)
}
func (m *mockWorkloads) GetWorkload(ctx context.Context, req *workloadsv1.GetWorkloadRequest) (*workloadsv1.GetWorkloadResponse, error) {
	return m.get(ctx, req)
}
func (m *mockWorkloads) ListWorkloads(ctx context.Context, req *workloadsv1.ListWorkloadsRequest) (*workloadsv1.ListWorkloadsResponse, error) {
	return m.list(ctx, req)
}
func (m *mockWorkloads) CancelWorkload(ctx context.Context, req *workloadsv1.CancelWorkloadRequest) (*workloadsv1.CancelWorkloadResponse, error) {
	return m.cancel(ctx, req)
}
func (m *mockWorkloads) StreamWorkloadEvents(ctx context.Context, req *workloadsv1.StreamWorkloadEventsRequest) (clients.WorkloadEventStream, error) {
	return m.streamEv(ctx, req)
}

type mockAntiabuse struct {
	listFilters func(context.Context, *abusev1.ListFiltersRequest) (*abusev1.ListFiltersResponse, error)
}

func (m *mockAntiabuse) ListFilters(ctx context.Context, req *abusev1.ListFiltersRequest) (*abusev1.ListFiltersResponse, error) {
	return m.listFilters(ctx, req)
}

type mockBilling struct {
	getSub          func(context.Context, *billingv1.GetSubscriptionRequest) (*billingv1.GetSubscriptionResponse, error)
	listUsage       func(context.Context, *billingv1.ListUsageRequest) (*billingv1.ListUsageResponse, error)
	createCheckout  func(context.Context, *billingv1.CreateCheckoutSessionRequest) (*billingv1.CreateCheckoutSessionResponse, error)
}

func (m *mockBilling) GetSubscription(ctx context.Context, req *billingv1.GetSubscriptionRequest) (*billingv1.GetSubscriptionResponse, error) {
	return m.getSub(ctx, req)
}
func (m *mockBilling) ListUsage(ctx context.Context, req *billingv1.ListUsageRequest) (*billingv1.ListUsageResponse, error) {
	return m.listUsage(ctx, req)
}
func (m *mockBilling) CreateCheckoutSession(ctx context.Context, req *billingv1.CreateCheckoutSessionRequest) (*billingv1.CreateCheckoutSessionResponse, error) {
	return m.createCheckout(ctx, req)
}

// --- shared fixtures -----------------------------------------------------

const fakeUserID = "11111111-2222-3333-4444-555555555555"

// withAuth returns r with a synthetic Claims wired into the context so
// the per-route auth gates pass.
func withAuth(r *http.Request, roles ...string) *http.Request {
	c := &auth.Claims{Roles: roles}
	c.Subject = fakeUserID
	ctx := context.WithValue(r.Context(), claimsKey{}, c)
	_ = ctx // for documentation; real implementation goes through auth.FromContext
	// Use the auth package's internal context helper via the public
	// Middleware contract: just attach a Bearer header that the test's
	// Verifier accepts. Cleaner: bypass middleware by hand-attaching.
	return r.WithContext(withClaimsForTest(r.Context(), c))
}

// withClaimsForTest is a test-only shim so we don't depend on the
// (unexported) withClaims symbol from the auth package.
func withClaimsForTest(ctx context.Context, c *auth.Claims) context.Context {
	return auth.NewContextForTesting(ctx, c)
}

// claimsKey only exists to satisfy the unused-variable check in
// withAuth; the real plumbing routes through NewContextForTesting.
type claimsKey struct{}

func newAPI(t *testing.T, set *clients.Set) *API {
	t.Helper()
	api := New(set, NewMemoryAPIKeyStore(), nil)
	// #688: workspace-scoped handlers run the membership guard; unit
	// tests that aren't ABOUT the guard get a permissive stub (the
	// guard's own tests live in workspace_guard_test.go).
	api.Workspaces = allowAllWorkspaces{}
	return api
}

func mustReadJSON(t *testing.T, body io.Reader, out any) {
	t.Helper()
	b, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, string(b))
	}
}

// --- account / me --------------------------------------------------------

func TestGetMe_RequiresAuth(t *testing.T) {
	api := newAPI(t, &clients.Set{})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	w := httptest.NewRecorder()
	api.GetMe(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", w.Code)
	}
}

func TestGetMe_ForwardsToIdentity(t *testing.T) {
	called := false
	set := &clients.Set{
		Identity: &mockIdentity{
			getUser: func(_ context.Context, req *identityv1.GetUserRequest) (*identityv1.GetUserResponse, error) {
				called = true
				if req.Id == nil || req.Id.Value != fakeUserID {
					t.Fatalf("unexpected id %#v", req.Id)
				}
				return &identityv1.GetUserResponse{
					User: &identityv1.User{
						Id:           &commonv1.UUID{Value: fakeUserID},
						PrimaryEmail: "test@iogrid.org",
					},
					Identifiers: []*identityv1.Identifier{
						{
							Id:            &commonv1.UUID{Value: "bbbbbbbb-0000-4000-8000-00000000000b"},
							UserId:        &commonv1.UUID{Value: fakeUserID},
							Kind:          identityv1.IdentifierKind_IDENTIFIER_KIND_MAGIC_LINK,
							VerifiedEmail: "test@iogrid.org",
						},
					},
				}, nil
			},
		},
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	w := httptest.NewRecorder()
	api.GetMe(w, r)

	if !called {
		t.Fatal("identity.GetUser not called")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}

	// #801 regression guard: /api/v1/me MUST be canonical proto3-JSON
	// (protojson) — camelCase field names + enum-as-string — so the web's
	// /account/identifiers panel deserializes the row instead of collapsing
	// to its empty "No identifiers bound" state. The pre-#801 stdlib
	// encoding/json path emitted snake_case + the enum as a numeric tag
	// (`"kind":2`, `"verified_email":…`); assert that shape is GONE.
	raw := w.Body.String()
	if !strings.Contains(raw, `"verifiedEmail":"test@iogrid.org"`) {
		t.Fatalf("expected camelCase verifiedEmail in proto3-JSON, got: %s", raw)
	}
	if !strings.Contains(raw, `"kind":"IDENTIFIER_KIND_MAGIC_LINK"`) {
		t.Fatalf("expected enum-as-string kind in proto3-JSON, got: %s", raw)
	}
	if strings.Contains(raw, `"verified_email"`) || strings.Contains(raw, `"kind":2`) {
		t.Fatalf("found stdlib snake_case/enum-as-int shape — regression of #801: %s", raw)
	}

	// Parse with protojson (the correct decoder for the canonical wire),
	// mirroring how the web's protobuf-es shape reads it.
	var resp identityv1.GetUserResponse
	if err := protojson.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("protojson unmarshal: %v: %s", err, raw)
	}
	if resp.User == nil || resp.User.PrimaryEmail != "test@iogrid.org" {
		t.Fatalf("unexpected user %#v", resp.User)
	}
	if len(resp.Identifiers) != 1 ||
		resp.Identifiers[0].GetKind() != identityv1.IdentifierKind_IDENTIFIER_KIND_MAGIC_LINK ||
		resp.Identifiers[0].GetVerifiedEmail() != "test@iogrid.org" {
		t.Fatalf("identifier not round-tripped: %#v", resp.Identifiers)
	}
}

// --- DELETE /me/identifiers/{id} -----------------------------------------

func TestRemoveMyIdentifier_RequiresAuth(t *testing.T) {
	api := newAPI(t, &clients.Set{})
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/me/identifiers/abc", nil)
	w := httptest.NewRecorder()
	api.RemoveMyIdentifier(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", w.Code)
	}
}

func TestRemoveMyIdentifier_ForwardsToIdentity(t *testing.T) {
	called := false
	identifierID := "99999999-aaaa-bbbb-cccc-dddddddddddd"
	set := &clients.Set{
		Identity: &mockIdentity{
			getUser: func(_ context.Context, _ *identityv1.GetUserRequest) (*identityv1.GetUserResponse, error) {
				return &identityv1.GetUserResponse{}, nil
			},
			updateUser: func(_ context.Context, _ *identityv1.UpdateUserRequest) (*identityv1.UpdateUserResponse, error) {
				return &identityv1.UpdateUserResponse{}, nil
			},
			removeIdentifier: func(_ context.Context, req *identityv1.RemoveIdentifierRequest) (*identityv1.RemoveIdentifierResponse, error) {
				called = true
				if req.UserId == nil || req.UserId.Value != fakeUserID {
					t.Fatalf("unexpected user_id %#v", req.UserId)
				}
				if req.IdentifierId == nil || req.IdentifierId.Value != identifierID {
					t.Fatalf("unexpected identifier_id %#v", req.IdentifierId)
				}
				return &identityv1.RemoveIdentifierResponse{}, nil
			},
		},
	}
	api := newAPI(t, set)
	// Route through chi so the {id} URL param resolves the same way the
	// production router does.
	router := chi.NewRouter()
	router.Delete("/api/v1/me/identifiers/{id}", api.RemoveMyIdentifier)
	r := withAuth(httptest.NewRequest(http.MethodDelete, "/api/v1/me/identifiers/"+identifierID, nil))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if !called {
		t.Fatal("identity.RemoveIdentifier not called")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
}

// --- DELETE /me ----------------------------------------------------------

func TestDeleteMyAccount_RequiresAuth(t *testing.T) {
	api := newAPI(t, &clients.Set{})
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/me", nil)
	w := httptest.NewRecorder()
	api.DeleteMyAccount(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", w.Code)
	}
}

// It deletes nothing: no service is there that it could ask.
func TestDeleteMyAccount_PointsToTheNewWay(t *testing.T) {
	w := httptest.NewRecorder()
	newAPI(t, &clients.Set{}).DeleteMyAccount(w, withAuth(httptest.NewRequest(http.MethodDelete, "/api/v1/me", strings.NewReader(`{"step_up_token":"x"}`))))
	if w.Code != http.StatusGone || !strings.Contains(w.Body.String(), "/api/v1/me/leaving") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestStartGoogleSignIn(t *testing.T) {
	set := &clients.Set{
		Auth: &mockAuth{
			startGoogle: func(_ context.Context, req *identityv1.StartGoogleSignInRequest) (*identityv1.StartGoogleSignInResponse, error) {
				if req.ReturnTo != "https://app.iogrid.org/post" || req.CodeChallenge != "abc" {
					t.Fatalf("unexpected request %#v", req)
				}
				return &identityv1.StartGoogleSignInResponse{AuthorizeUrl: "https://accounts.google.com/o/oauth2/v2/auth?state=xyz", State: "xyz"}, nil
			},
		},
	}
	api := newAPI(t, set)
	body, _ := json.Marshal(map[string]string{"return_to": "https://app.iogrid.org/post", "code_challenge": "abc"})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/account/sign-in/google", bytes.NewReader(body))
	w := httptest.NewRecorder()
	api.StartGoogleSignIn(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "accounts.google.com") {
		t.Fatalf("missing authorize_url: %s", w.Body.String())
	}
}

func TestRequestMagicLink_EmptyEmail400(t *testing.T) {
	api := newAPI(t, &clients.Set{Auth: &mockAuth{}})
	body, _ := json.Marshal(map[string]string{"email": ""})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/account/sign-in/magic", bytes.NewReader(body))
	w := httptest.NewRecorder()
	api.RequestMagicLink(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", w.Code)
	}
}

// --- provide -------------------------------------------------------------

func TestGetProviderDashboard_FansOut(t *testing.T) {
	dashCalls := 0
	earningsCalled := false
	stateCalled := false
	pid := uuid.NewString()
	owned := &providersv1.Provider{
		Id:          &commonv1.UUID{Value: pid},
		OwnerUserId: &commonv1.UUID{Value: fakeUserID},
		Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
	}
	var seenSchedPID, seenEarnPID, seenAuditPID string
	set := &clients.Set{
		ProvidersDashboard: &mockDashboard{
			earningsSummary: func(_ context.Context, req *providersv1.GetEarningsSummaryRequest) (*providersv1.GetEarningsSummaryResponse, error) {
				earningsCalled = true
				seenEarnPID = req.GetProviderId().GetValue()
				return &providersv1.GetEarningsSummaryResponse{Summary: &providersv1.EarningsSummary{}}, nil
			},
			listEvents: func(_ context.Context, req *providersv1.ListAuditEventsRequest) (*providersv1.ListAuditEventsResponse, error) {
				dashCalls++
				seenAuditPID = req.GetProviderId().GetValue()
				return &providersv1.ListAuditEventsResponse{
					Events: []*providersv1.AuditEvent{
						{Id: &commonv1.UUID{Value: uuid.NewString()}},
					},
				}, nil
			},
		},
		ProvidersScheduling: &mockScheduling{
			getState: func(_ context.Context, req *providersv1.GetCurrentStateRequest) (*providersv1.GetCurrentStateResponse, error) {
				stateCalled = true
				seenSchedPID = req.GetProviderId().GetValue()
				return &providersv1.GetCurrentStateResponse{State: providersv1.SchedulerState_SCHEDULER_STATE_ACTIVE}, nil
			},
		},
		ProvidersRegistration: staticRegistration(owned),
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/dashboard", nil))
	w := httptest.NewRecorder()
	api.GetProviderDashboard(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	if !earningsCalled || !stateCalled || dashCalls != 1 {
		t.Fatalf("fan-out incomplete earnings=%v state=%v events=%d", earningsCalled, stateCalled, dashCalls)
	}
	// Every fan-out leg MUST receive the actual paired provider_id (not
	// the caller's user_id). This is the regression contract for #305.
	if seenSchedPID != pid || seenEarnPID != pid || seenAuditPID != pid {
		t.Fatalf("provider_id not threaded correctly: sched=%s earn=%s audit=%s want=%s", seenSchedPID, seenEarnPID, seenAuditPID, pid)
	}
	if seenSchedPID == fakeUserID {
		t.Fatal("provider_id was leaked as the caller's user_id (#305 regression)")
	}
}

// TestGetProviderDashboard_ProtoJSONWireShape verifies the dashboard
// envelope splices its protobuf sub-objects as proto3-JSON (camelCase,
// Money as {currency, micros}) so the web protobuf-es client reads real
// values. With the old stdlib encoding the earnings Money arrived as
// snake_case {micros, currency} under "total_earned" and the cards showed
// "0 $GRID" for credited providers (#633).
func TestGetProviderDashboard_ProtoJSONWireShape(t *testing.T) {
	pid := uuid.NewString()
	owned := &providersv1.Provider{
		Id:          &commonv1.UUID{Value: pid},
		OwnerUserId: &commonv1.UUID{Value: fakeUserID},
		Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
		HostInfo:    &providersv1.HostInfo{Model: "Mac16,10"},
	}
	set := &clients.Set{
		ProvidersDashboard: &mockDashboard{
			earningsSummary: func(_ context.Context, _ *providersv1.GetEarningsSummaryRequest) (*providersv1.GetEarningsSummaryResponse, error) {
				return &providersv1.GetEarningsSummaryResponse{Summary: &providersv1.EarningsSummary{
					ProviderId:  &commonv1.UUID{Value: pid},
					TotalEarned: &commonv1.Money{Currency: "GRID", Micros: 4_200_000},
				}}, nil
			},
			listEvents: func(_ context.Context, _ *providersv1.ListAuditEventsRequest) (*providersv1.ListAuditEventsResponse, error) {
				return &providersv1.ListAuditEventsResponse{Events: []*providersv1.AuditEvent{
					{Id: &commonv1.UUID{Value: uuid.NewString()}},
				}}, nil
			},
		},
		ProvidersScheduling: &mockScheduling{
			getState: func(_ context.Context, _ *providersv1.GetCurrentStateRequest) (*providersv1.GetCurrentStateResponse, error) {
				return &providersv1.GetCurrentStateResponse{State: providersv1.SchedulerState_SCHEDULER_STATE_ACTIVE}, nil
			},
		},
		ProvidersRegistration: staticRegistration(owned),
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/dashboard", nil))
	w := httptest.NewRecorder()
	api.GetProviderDashboard(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.Bytes()

	var env struct {
		Earnings    json.RawMessage `json:"earnings"`
		HasProvider bool            `json:"has_provider"`
		Providers   []struct {
			HostInfo struct {
				Model string `json:"model"`
			} `json:"hostInfo"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("unmarshal dashboard: %v: %s", err, body)
	}
	if !env.HasProvider {
		t.Fatalf("has_provider=false, want true: %s", body)
	}
	// The website draws the computer by it.
	if len(env.Providers) != 1 || env.Providers[0].HostInfo.Model != "Mac16,10" {
		t.Fatalf("the owner does not get the model of the computer: %s", body)
	}
	// Dig into earnings.summary.totalEarned — every level must be camelCase
	// proto3-JSON.
	var earn struct {
		Summary struct {
			TotalEarned map[string]json.RawMessage `json:"totalEarned"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(env.Earnings, &earn); err != nil {
		t.Fatalf("unmarshal earnings: %v: %s", err, env.Earnings)
	}
	if earn.Summary.TotalEarned == nil {
		t.Fatalf("earnings.summary.totalEarned missing (snake_case regression #633): %s", env.Earnings)
	}
	if _, ok := earn.Summary.TotalEarned["micros"]; !ok {
		t.Fatalf("Money.micros missing: %s", env.Earnings)
	}
	if _, ok := earn.Summary.TotalEarned["currency"]; !ok {
		t.Fatalf("Money.currency missing: %s", env.Earnings)
	}
	// Decode like the web does and assert the value survived.
	var resp providersv1.GetEarningsSummaryResponse
	if err := protojson.Unmarshal(env.Earnings, &resp); err != nil {
		t.Fatalf("protojson earnings: %v: %s", err, env.Earnings)
	}
	if got := resp.GetSummary().GetTotalEarned().GetMicros(); got != 4_200_000 {
		t.Fatalf("totalEarned.micros = %d, want 4200000: %s", got, env.Earnings)
	}
}

// The owner reads what his Macs say about builds. Without workloads-svc he reads all the rest.
func TestGetProviderDashboard_WhatTheMacsSay(t *testing.T) {
	pid := uuid.NewString()
	for name, c := range map[string]struct {
		status       int
		answer, want string
	}{
		"one prepares itself": {200, `{"macs":[{"provider_id":"` + pid + `","cannot_build":"preparing: it makes an image"}]}`,
			`{"` + pid + `":{"cannot_build":"preparing: it makes an image"}}`},
		"none has asked for work": {200, `{"macs":[]}`, `{}`},
		"no answer":               {503, `{}`, `null`},
		"not JSON":                {200, `x`, `null`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/internal/v1/macs" || r.URL.Query().Get("owner") != fakeUserID || r.Header.Get("Authorization") != "Bearer s3cret" {
				t.Errorf("workloads-svc is asked %s with %q", r.URL, r.Header.Get("Authorization"))
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.answer))
		}))
		api := newAPI(t, &clients.Set{
			WorkloadsRaw: clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()},
			ProvidersDashboard: &mockDashboard{
				earningsSummary: func(context.Context, *providersv1.GetEarningsSummaryRequest) (*providersv1.GetEarningsSummaryResponse, error) {
					return &providersv1.GetEarningsSummaryResponse{}, nil
				},
				listEvents: func(context.Context, *providersv1.ListAuditEventsRequest) (*providersv1.ListAuditEventsResponse, error) {
					return &providersv1.ListAuditEventsResponse{}, nil
				},
			},
			ProvidersScheduling: &mockScheduling{
				getState: func(context.Context, *providersv1.GetCurrentStateRequest) (*providersv1.GetCurrentStateResponse, error) {
					return &providersv1.GetCurrentStateResponse{}, nil
				},
			},
			ProvidersRegistration: staticRegistration(&providersv1.Provider{
				Id: &commonv1.UUID{Value: pid}, BuildCheck: &providersv1.BuildCheck{Checked: true},
			}),
		})
		w := httptest.NewRecorder()
		api.GetProviderDashboard(w, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/dashboard", nil)))
		srv.Close()
		var env struct {
			Macs      json.RawMessage `json:"macs"`
			Providers []struct {
				BuildCheck struct {
					Checked bool `json:"checked"`
				} `json:"buildCheck"`
			} `json:"providers"`
		}
		mustReadJSON(t, w.Body, &env)
		if w.Code != http.StatusOK || string(env.Macs) != c.want || len(env.Providers) != 1 || !env.Providers[0].BuildCheck.Checked {
			t.Errorf("%s: %d, macs %s, providers %+v, want %s", name, w.Code, env.Macs, env.Providers, c.want)
		}
	}
}

// The website asks an owner for a yes to the terms only when it knows what was answered before.
func TestGetProviderDashboard_WhatTheOwnerHasAgreedTo(t *testing.T) {
	for name, c := range map[string]struct {
		status       int
		answer, want string
	}{
		"agreed":      {200, `{"accepted":"2026-12-26","answered":"2026-12-28"}`, `{"accepted":"2026-12-26","answered":"2026-12-28"}`},
		"never asked": {200, `{"accepted":"","answered":""}`, `{"accepted":"","answered":""}`},
		"an old one":  {404, `404 page not found`, `null`},
		"in trouble":  {503, `{}`, `null`},
		"not JSON":    {200, `x`, `null`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/internal/v1/programs" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if r.URL.Path != "/internal/v1/owners/"+fakeUserID+"/terms" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer s3cret" {
				t.Errorf("providers-svc is asked %s %s with %q", r.Method, r.URL, r.Header.Get("Authorization"))
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.answer))
		}))
		api := newAPI(t, &clients.Set{
			ProvidersRaw: clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()},
			ProvidersDashboard: &mockDashboard{
				earningsSummary: func(context.Context, *providersv1.GetEarningsSummaryRequest) (*providersv1.GetEarningsSummaryResponse, error) {
					return &providersv1.GetEarningsSummaryResponse{}, nil
				},
				listEvents: func(context.Context, *providersv1.ListAuditEventsRequest) (*providersv1.ListAuditEventsResponse, error) {
					return &providersv1.ListAuditEventsResponse{}, nil
				},
			},
			ProvidersScheduling: &mockScheduling{
				getState: func(context.Context, *providersv1.GetCurrentStateRequest) (*providersv1.GetCurrentStateResponse, error) {
					return &providersv1.GetCurrentStateResponse{}, nil
				},
			},
			ProvidersRegistration: staticRegistration(&providersv1.Provider{Id: &commonv1.UUID{Value: uuid.NewString()}}),
		})
		w := httptest.NewRecorder()
		api.GetProviderDashboard(w, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/dashboard", nil)))
		srv.Close()
		var env struct {
			Terms json.RawMessage `json:"terms"`
		}
		mustReadJSON(t, w.Body, &env)
		if w.Code != http.StatusOK || string(env.Terms) != c.want {
			t.Errorf("%s: %d, terms %s, want %s", name, w.Code, env.Terms, c.want)
		}
	}
}

// The owner reads what runs on his Macs, and nothing about who ordered it. Without build-gateway,
// or with an older one, he reads all the rest.
func TestGetProviderDashboard_WhatRuns(t *testing.T) {
	one, two := uuid.NewString(), uuid.NewString()
	const phone = `{"build_id":"b1","provider_id":"p1","phone":true,"minutes":3,"charged":"1500000000","own":false`
	const program = `{"build_id":"b2","provider_id":"p2","phone":false,"program":true,"minutes":3,"charged":"6000000","own":false`
	for name, c := range map[string]struct {
		status       int
		answer, want string
	}{
		"a phone":     {200, `{"running":[` + phone + `,"workspace_id":"w1","app":"Secret"}]}`, `[` + phone + `}]`},
		"a program":   {200, `{"running":[` + program + `,"image":"secret"}]}`, `[` + program + `}]`},
		"nothing":     {200, `{"running":[]}`, `[]`},
		"an old one":  {404, `404 page not found`, `null`},
		"in trouble":  {503, `{}`, `null`},
		"not JSON":    {200, `x`, `null`},
		"other words": {200, `{}`, `null`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			macs := r.URL.Query()["provider"]
			if r.URL.Path != "/internal/v1/owners/"+fakeUserID+"/running" || len(macs) != 2 || !slices.Contains(macs, one) || !slices.Contains(macs, two) ||
				r.Header.Get("Authorization") != "Bearer s3cret" {
				t.Errorf("build-gateway is asked %s with %q", r.URL, r.Header.Get("Authorization"))
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.answer))
		}))
		api := newAPI(t, &clients.Set{
			BuildsRaw: clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()},
			ProvidersDashboard: &mockDashboard{
				earningsSummary: func(context.Context, *providersv1.GetEarningsSummaryRequest) (*providersv1.GetEarningsSummaryResponse, error) {
					return &providersv1.GetEarningsSummaryResponse{}, nil
				},
				listEvents: func(context.Context, *providersv1.ListAuditEventsRequest) (*providersv1.ListAuditEventsResponse, error) {
					return &providersv1.ListAuditEventsResponse{}, nil
				},
			},
			ProvidersScheduling: &mockScheduling{
				getState: func(context.Context, *providersv1.GetCurrentStateRequest) (*providersv1.GetCurrentStateResponse, error) {
					return &providersv1.GetCurrentStateResponse{}, nil
				},
			},
			ProvidersRegistration: staticRegistration(
				&providersv1.Provider{Id: &commonv1.UUID{Value: one}}, &providersv1.Provider{Id: &commonv1.UUID{Value: two}}),
		})
		w := httptest.NewRecorder()
		api.GetProviderDashboard(w, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/dashboard", nil)))
		srv.Close()
		var env struct {
			Running   json.RawMessage   `json:"running"`
			Providers []json.RawMessage `json:"providers"`
		}
		mustReadJSON(t, w.Body, &env)
		if w.Code != http.StatusOK || string(env.Running) != c.want || len(env.Providers) != 2 {
			t.Errorf("%s: %d, running %s, %d machines, want %s", name, w.Code, env.Running, len(env.Providers), c.want)
		}
	}
}

// TestGetProviderSchedule_NoProvider_ReturnsNullConfig is the direct
// regression test for #305: a user with zero paired providers must NOT
// see a synthesised SchedulingConfig keyed by their user_id. They must
// see {"config": null, "has_provider": false} so the frontend can render
// the "Install the daemon" empty state.
func TestGetProviderSchedule_NoProvider_ReturnsNullConfig(t *testing.T) {
	schedCalled := false
	set := &clients.Set{
		ProvidersScheduling: &mockScheduling{
			getConfig: func(_ context.Context, _ *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error) {
				schedCalled = true
				return &providersv1.GetSchedulingConfigResponse{}, nil
			},
		},
		ProvidersRegistration: staticRegistration(), // ← zero providers owned
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/schedule", nil))
	w := httptest.NewRecorder()
	api.GetProviderSchedule(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	if schedCalled {
		t.Fatal("GetSchedulingConfig must NOT be called when caller owns no provider (#305)")
	}
	var got providerSchedule
	mustReadJSON(t, w.Body, &got)
	if s := string(got.Config); s != "null" {
		t.Fatalf("config should serialise as JSON null when no provider paired, got %q", s)
	}
	if got.HasProvider {
		t.Fatal("has_provider should be false when caller owns nothing")
	}
}

// TestGetProviderSchedule_OwnedProvider_ReturnsRealProviderID asserts the
// happy path: when the caller owns a paired provider, the schedule
// upstream is called with THAT provider's id (not the caller's user_id).
func TestGetProviderSchedule_OwnedProvider_ReturnsRealProviderID(t *testing.T) {
	pid := uuid.NewString()
	var seenPID string
	set := &clients.Set{
		ProvidersScheduling: &mockScheduling{
			getConfig: func(_ context.Context, req *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error) {
				seenPID = req.GetProviderId().GetValue()
				return &providersv1.GetSchedulingConfigResponse{
					Config: &providersv1.SchedulingConfig{
						ProviderId: &commonv1.UUID{Value: pid},
					},
				}, nil
			},
		},
		ProvidersRegistration: staticRegistration(&providersv1.Provider{
			Id:          &commonv1.UUID{Value: pid},
			OwnerUserId: &commonv1.UUID{Value: fakeUserID},
			Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
		}),
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/schedule", nil))
	w := httptest.NewRecorder()
	api.GetProviderSchedule(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	if seenPID != pid {
		t.Fatalf("providers-svc got provider_id=%s, want %s", seenPID, pid)
	}
	if seenPID == fakeUserID {
		t.Fatal("provider_id was leaked as caller's user_id (#305 regression)")
	}
	var got providerSchedule
	mustReadJSON(t, w.Body, &got)
	if !got.HasProvider {
		t.Fatal("has_provider should be true when caller owns a provider")
	}
	// Config is now protojson-encoded raw JSON (#630); decode it back into
	// the proto message to assert on fields. This also exercises that the
	// emitted JSON is valid proto3-JSON (camelCase, parseable by protojson).
	gotCfg := &providersv1.SchedulingConfig{}
	if err := protojson.Unmarshal(got.Config, gotCfg); err != nil {
		t.Fatalf("config not valid proto3-JSON: %v (body=%s)", err, string(got.Config))
	}
	if gotCfg.GetProviderId().GetValue() != pid {
		t.Fatalf("returned config.provider_id=%s, want %s", gotCfg.GetProviderId().GetValue(), pid)
	}
}

// TestGetProviderSchedule_QueryParam_NotOwned_403 ensures a caller can't
// pivot to read someone else's SchedulingConfig by passing ?provider_id=
// in the URL.
func TestGetProviderSchedule_QueryParam_NotOwned_403(t *testing.T) {
	otherPID := uuid.NewString() // owned by a different user
	myPID := uuid.NewString()
	set := &clients.Set{
		ProvidersScheduling: &mockScheduling{
			getConfig: func(_ context.Context, _ *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error) {
				t.Fatal("upstream must not be called when caller does not own the requested provider_id")
				return nil, nil
			},
		},
		ProvidersRegistration: staticRegistration(&providersv1.Provider{
			Id:          &commonv1.UUID{Value: myPID},
			OwnerUserId: &commonv1.UUID{Value: fakeUserID},
			Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
		}),
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/schedule?provider_id="+otherPID, nil))
	w := httptest.NewRecorder()
	api.GetProviderSchedule(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestUpdateProviderSchedule_RoundTrip(t *testing.T) {
	called, pid := false, uuid.NewString()
	set := &clients.Set{
		ProvidersRegistration: staticRegistration(&providersv1.Provider{Id: &commonv1.UUID{Value: pid}}),
		ProvidersScheduling: &mockScheduling{
			updateConfig: func(_ context.Context, req *providersv1.UpdateSchedulingConfigRequest) (*providersv1.UpdateSchedulingConfigResponse, error) {
				called = true
				if req.Config == nil || req.Config.Caps == nil || req.Config.Caps.BandwidthCapGbPerMonth != 100 {
					t.Fatalf("unexpected config %#v", req.Config)
				}
				return &providersv1.UpdateSchedulingConfigResponse{Config: req.Config}, nil
			},
		},
	}
	api := newAPI(t, set)
	body, _ := json.Marshal(map[string]any{
		"config": map[string]any{
			"provider_id": map[string]string{"value": pid},
			"caps":        map[string]int{"bandwidth_cap_gb_per_month": 100},
		},
	})
	r := withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/provide/schedule", bytes.NewReader(body)))
	w := httptest.NewRecorder()
	api.UpdateProviderSchedule(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	if !called {
		t.Fatal("UpdateSchedulingConfig not called")
	}
}

// TestUpdateProviderSchedule_CamelCasePayload is the #630 regression guard:
// the web protobuf-es client posts proto3-JSON camelCase ("bandwidthCapGbPerMonth"),
// which the old stdlib DisallowUnknownFields decode rejected with
// `json: unknown field "bandwidthCapGbPerMonth"`. protojson must accept it.
func TestUpdateProviderSchedule_CamelCasePayload(t *testing.T) {
	called, pid := false, uuid.NewString()
	set := &clients.Set{
		ProvidersRegistration: staticRegistration(&providersv1.Provider{Id: &commonv1.UUID{Value: pid}}),
		ProvidersScheduling: &mockScheduling{
			updateConfig: func(_ context.Context, req *providersv1.UpdateSchedulingConfigRequest) (*providersv1.UpdateSchedulingConfigResponse, error) {
				called = true
				if req.Config == nil || req.Config.Caps == nil || req.Config.Caps.BandwidthCapGbPerMonth != 100 {
					t.Fatalf("unexpected config %#v", req.Config)
				}
				return &providersv1.UpdateSchedulingConfigResponse{Config: req.Config}, nil
			},
		},
	}
	api := newAPI(t, set)
	body, _ := json.Marshal(map[string]any{
		"config": map[string]any{
			"providerId": map[string]string{"value": pid},
			"caps":       map[string]int{"bandwidthCapGbPerMonth": 100},
		},
	})
	r := withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/provide/schedule", bytes.NewReader(body)))
	w := httptest.NewRecorder()
	api.UpdateProviderSchedule(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	if !called {
		t.Fatal("UpdateSchedulingConfig not called")
	}
}

// --- customer ------------------------------------------------------------

func TestCreateAndListAPIKeys(t *testing.T) {
	api := newWorld(t).api
	api.Workspaces = allowAllWorkspaces{}
	wsID := uuid.NewString()
	body, _ := json.Marshal(map[string]string{"workspace_id": wsID, "label": "ci"})
	r := withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/customer/api-keys", bytes.NewReader(body)))
	w := httptest.NewRecorder()
	api.CreateAPIKey(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d body=%s", w.Code, w.Body.String())
	}
	var k APIKey
	mustReadJSON(t, w.Body, &k)
	if k.Plaintext == "" || !strings.HasPrefix(k.Plaintext, "iog_") {
		t.Fatalf("plaintext missing or malformed: %q", k.Plaintext)
	}

	// list
	r2 := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/customer/api-keys?workspace_id="+wsID, nil))
	w2 := httptest.NewRecorder()
	api.ListAPIKeys(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("list want 200, got %d", w2.Code)
	}
	var got struct {
		Keys []APIKey `json:"keys"`
	}
	mustReadJSON(t, w2.Body, &got)
	if len(got.Keys) != 1 || got.Keys[0].Plaintext != "" {
		t.Fatalf("list result wrong: %+v", got.Keys)
	}
}

// A key that orders builds, and what it may cost in a day. The texts are what the website sends and reads.
func TestCreateAPIKey_ForBuilds(t *testing.T) {
	api := newWorld(t).api
	api.Workspaces = allowAllWorkspaces{}
	ws := uuid.NewString()
	for name, c := range map[string]struct {
		more   string
		status int
		said   string // of the answer
	}{
		"for builds":           {`,"scope":"builds"`, http.StatusCreated, `"scope":"builds"`},
		"with a limit":         {`,"scope":"builds","daily_limit":"30000000000"`, http.StatusCreated, `"daily_limit":"30000000000"`},
		"a limit for the rest": {`,"daily_limit":"1"`, http.StatusBadRequest, "daily_limit"},
		"a limit below zero":   {`,"scope":"builds","daily_limit":"-1"`, http.StatusBadRequest, "daily_limit"},
		"a limit of nothing":   {`,"scope":"builds","daily_limit":"0"`, http.StatusBadRequest, "Without it the key has no limit"},
		"for programs":         {`,"scope":"programs"`, http.StatusBadRequest, "scope"},
	} {
		w := httptest.NewRecorder()
		api.CreateAPIKey(w, withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/customer/api-keys", strings.NewReader(`{"workspace_id":"`+ws+`","label":"ci"`+c.more+`}`))))
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.said) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestDeleteAPIKey_NotFound(t *testing.T) {
	api := newAPI(t, &clients.Set{})
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", uuid.NewString())
	r := withAuth(httptest.NewRequest(http.MethodDelete, "/api/v1/customer/api-keys/x?workspace_id="+uuid.NewString(), nil))
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	api.DeleteAPIKey(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", w.Code)
	}
}

func TestSubmitWorkload_StampsID(t *testing.T) {
	captured := ""
	set := &clients.Set{
		Workloads: &mockWorkloads{
			submit: func(_ context.Context, req *workloadsv1.SubmitWorkloadRequest) (*workloadsv1.SubmitWorkloadResponse, error) {
				if req.Workload == nil {
					t.Fatal("workload nil")
				}
				captured = req.Workload.Id.Value
				return &workloadsv1.SubmitWorkloadResponse{Workload: req.Workload}, nil
			},
		},
	}
	api := newAPI(t, set)
	body, _ := json.Marshal(map[string]any{
		"workload": map[string]any{
			"workspace_id": map[string]string{"value": uuid.NewString()},
			"type":         1, // WORKLOAD_TYPE_BANDWIDTH — proto enums are wire-numeric.
		},
	})
	r := withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/customer/workloads", bytes.NewReader(body)))
	w := httptest.NewRecorder()
	api.SubmitWorkload(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d body=%s", w.Code, w.Body.String())
	}
	if _, err := uuid.Parse(captured); err != nil {
		t.Fatalf("workload id not stamped or invalid: %q", captured)
	}
}

func TestCustomerUsage(t *testing.T) {
	set := &clients.Set{
		Billing: &mockBilling{
			listUsage: func(_ context.Context, req *billingv1.ListUsageRequest) (*billingv1.ListUsageResponse, error) {
				if req.WorkspaceId == nil || req.WorkspaceId.Value == "" {
					t.Fatal("missing workspace id")
				}
				return &billingv1.ListUsageResponse{
					Usage: []*billingv1.UsageRecord{{
						Type:     commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
						Quantity: 42,
						Cost:     &commonv1.Money{Currency: "GRID", Micros: 7000},
					}},
				}, nil
			},
		},
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/customer/usage?workspace_id="+uuid.NewString(), nil))
	w := httptest.NewRecorder()
	api.GetCustomerUsage(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	// #635 regression guard: the BFF must emit the web's UsageRow shape
	// (rows[] with workloadType/bytes/computeMillicpuSeconds/costMicros/
	// bucketStart), NOT the raw proto usage[]. The old test only checked
	// the 200 and would pass against the broken shape.
	var got struct {
		Rows []struct {
			WorkloadType           int    `json:"workloadType"`
			Bytes                  string `json:"bytes"`
			ComputeMillicpuSeconds string `json:"computeMillicpuSeconds"`
			CostMicros             string `json:"costMicros"`
		} `json:"rows"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
	}
	if got.Usage != nil {
		t.Fatalf("response must NOT carry the raw proto `usage` key (#635): %s", w.Body.String())
	}
	if len(got.Rows) != 1 {
		t.Fatalf("want 1 row, got %d (%s)", len(got.Rows), w.Body.String())
	}
	// BANDWIDTH quantity lands in bytes, compute stays 0.
	if got.Rows[0].Bytes != "42" || got.Rows[0].ComputeMillicpuSeconds != "0" {
		t.Fatalf("bandwidth split wrong: bytes=%q compute=%q", got.Rows[0].Bytes, got.Rows[0].ComputeMillicpuSeconds)
	}
	if got.Rows[0].CostMicros != "7000" {
		t.Fatalf("costMicros: got %q want 7000", got.Rows[0].CostMicros)
	}
}

// --- admin ---------------------------------------------------------------

func TestListAbuseQueue(t *testing.T) {
	set := &clients.Set{
		Antiabuse: &mockAntiabuse{
			listFilters: func(_ context.Context, _ *abusev1.ListFiltersRequest) (*abusev1.ListFiltersResponse, error) {
				return &abusev1.ListFiltersResponse{
					Rules:       []*abusev1.FilterRule{{Id: "1", Slug: "csam"}},
					RulesetHash: "deadbeef",
				}, nil
			},
		},
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/admin/abuse-queue", nil), "ADMIN")
	w := httptest.NewRecorder()
	api.ListAbuseQueue(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "deadbeef") {
		t.Fatalf("missing hash: %s", w.Body.String())
	}
}

// --- vpn -----------------------------------------------------------------

func TestVPNAccount_FreeTier(t *testing.T) {
	set := &clients.Set{
		Billing: &mockBilling{
			getSub: func(_ context.Context, _ *billingv1.GetSubscriptionRequest) (*billingv1.GetSubscriptionResponse, error) {
				return &billingv1.GetSubscriptionResponse{}, nil
			},
		},
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/vpn/account?workspace_id="+uuid.NewString(), nil))
	w := httptest.NewRecorder()
	api.GetVPNAccount(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "FREE") {
		t.Fatalf("expected FREE tier: %s", w.Body.String())
	}
}

func TestUpgradeVPN_InvokesStripe(t *testing.T) {
	set := &clients.Set{
		Billing: &mockBilling{
			createCheckout: func(_ context.Context, req *billingv1.CreateCheckoutSessionRequest) (*billingv1.CreateCheckoutSessionResponse, error) {
				if req.DesiredTier != billingv1.SubscriptionTier_SUBSCRIPTION_TIER_GROWTH {
					t.Fatalf("unexpected tier %v", req.DesiredTier)
				}
				return &billingv1.CreateCheckoutSessionResponse{CheckoutUrl: "https://checkout.stripe.com/c/sess_123"}, nil
			},
		},
	}
	api := newAPI(t, set)
	body, _ := json.Marshal(map[string]string{
		"workspace_id": uuid.NewString(),
		"tier":         "growth",
		"success_url":  "https://app.iogrid.org/ok",
		"cancel_url":   "https://app.iogrid.org/cancel",
	})
	r := withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/vpn/upgrade", bytes.NewReader(body)))
	w := httptest.NewRecorder()
	api.UpgradeVPN(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "checkout.stripe.com") {
		t.Fatalf("missing checkout url: %s", w.Body.String())
	}
	// Regression for #630 bug family: the web reads `res.checkoutUrl`
	// (proto3-JSON camelCase). The handler MUST serialise via protojson —
	// a stdlib encoding/json round-trip would emit the snake_case
	// `checkout_url`, leaving res.checkoutUrl undefined and navigating the
	// upgrade button to `undefined`.
	var got struct {
		CheckoutURL string `json:"checkoutUrl"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode body: %v (%s)", err, w.Body.String())
	}
	if got.CheckoutURL != "https://checkout.stripe.com/c/sess_123" {
		t.Fatalf("checkoutUrl not in proto3-JSON camelCase form: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "checkout_url") {
		t.Fatalf("response leaked snake_case checkout_url; web reads camelCase checkoutUrl: %s", w.Body.String())
	}
}

// --- /provide/audit/stream — KEEPALIVE filter (#323) ---------------------

// fakeAuditEventStream is a deterministic in-memory implementation of
// clients.AuditEventStream used by the SSE-proxy filter test. It walks
// a slice of *AuditEvent (or returns false when exhausted).
type fakeAuditEventStream struct {
	events []*providersv1.AuditEvent
	idx    int
	closed bool
}

func (s *fakeAuditEventStream) Receive() bool {
	if s.idx >= len(s.events) {
		return false
	}
	return true
}
func (s *fakeAuditEventStream) Msg() *providersv1.AuditEvent {
	ev := s.events[s.idx]
	s.idx++
	return ev
}
func (s *fakeAuditEventStream) Err() error   { return nil }
func (s *fakeAuditEventStream) Close() error { s.closed = true; return nil }

// TestStreamProviderAudit_FiltersKeepalive is the regression test for
// the BFF half of #323. KEEPALIVE frames flushed by providers-svc to
// unstick the Connect response headers MUST NOT be forwarded to the
// browser as SSE `event: audit_event` frames — the SSE handler ticks
// its own `:keep-alive` comment at the same cadence, so passing the
// proto KEEPALIVE through would render bogus rows in the transparency
// feed.
func TestStreamProviderAudit_FiltersKeepalive(t *testing.T) {
	pid := uuid.NewString()
	owned := &providersv1.Provider{
		Id:          &commonv1.UUID{Value: pid},
		OwnerUserId: &commonv1.UUID{Value: fakeUserID},
		Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
	}
	realEventID := uuid.NewString()
	stream := &fakeAuditEventStream{
		events: []*providersv1.AuditEvent{
			// 1) Initial KEEPALIVE that providers-svc emits to flush
			//    headers — MUST be dropped by the BFF.
			{
				ProviderId: &commonv1.UUID{Value: pid},
				Kind:       providersv1.EventKind_EVENT_KIND_KEEPALIVE,
			},
			// 2) A real workload-dispatched event — MUST pass through.
			{
				Id:         &commonv1.UUID{Value: realEventID},
				ProviderId: &commonv1.UUID{Value: pid},
				Kind:       providersv1.EventKind_EVENT_KIND_WORKLOAD_DISPATCHED,
			},
			// 3) Another KEEPALIVE — also dropped.
			{
				ProviderId: &commonv1.UUID{Value: pid},
				Kind:       providersv1.EventKind_EVENT_KIND_KEEPALIVE,
			},
		},
	}
	set := &clients.Set{
		ProvidersDashboard: &mockDashboard{
			streamEvents: func(_ context.Context, _ *providersv1.StreamAuditEventsRequest) (clients.AuditEventStream, error) {
				return stream, nil
			},
		},
		ProvidersRegistration: staticRegistration(owned),
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/audit/stream", nil))
	w := httptest.NewRecorder()
	api.StreamProviderAudit(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	// The real event MUST appear in the SSE body.
	if !strings.Contains(body, realEventID) {
		t.Fatalf("real audit event id %q missing from SSE body:\n%s", realEventID, body)
	}
	// EVENT_KIND_KEEPALIVE proto frames MUST NOT have been written as
	// SSE `event: audit_event` lines — but the canonical SSE
	// `:keep-alive` comment is fine. Scan for the proto enum string.
	if strings.Contains(body, "EVENT_KIND_KEEPALIVE") {
		t.Fatalf("KEEPALIVE proto frame leaked into SSE body:\n%s", body)
	}
	// Count audit_event lines — exactly one (the real event).
	if got := strings.Count(body, "event: audit_event"); got != 1 {
		t.Fatalf("expected exactly 1 audit_event SSE frame, got %d:\n%s", got, body)
	}
	if !stream.closed {
		t.Fatal("upstream stream not closed by handler")
	}
}

// --- error mapping -------------------------------------------------------

func TestUpstreamErrorMapping_NotFound(t *testing.T) {
	set := &clients.Set{
		Identity: &mockIdentity{
			getUser: func(context.Context, *identityv1.GetUserRequest) (*identityv1.GetUserResponse, error) {
				return nil, errors.New("simulated")
			},
		},
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	w := httptest.NewRecorder()
	api.GetMe(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("want 500 for non-connect error, got %d", w.Code)
	}
}

// --- #325 — primary-provider selection -----------------------------------

// TestResolveOwnedProviderID_PrimaryWinsOverActiveNonPrimary is the
// direct regression receipt for #325: with two paired daemons, the
// primary-flagged row MUST be returned even if a non-primary row is
// ACTIVE and the primary is OFFLINE. Pre-fix the BFF picked "first
// ACTIVE", so an owner's manual-test daemon (ACTIVE) shadowed their real
// Mac (primary, OFFLINE between heartbeats).
func TestResolveOwnedProviderID_PrimaryWinsOverActiveNonPrimary(t *testing.T) {
	primary := uuid.NewString()
	other := uuid.NewString()
	set := &clients.Set{
		ProvidersScheduling: &mockScheduling{
			getConfig: func(_ context.Context, req *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error) {
				if req.GetProviderId().GetValue() != primary {
					t.Fatalf("expected primary %s, got %s", primary, req.GetProviderId().GetValue())
				}
				return &providersv1.GetSchedulingConfigResponse{}, nil
			},
		},
		ProvidersRegistration: staticRegistration(
			// Non-primary, ACTIVE, smaller UUID ASC — the pre-#325
			// pick. The fix must NOT return this one.
			&providersv1.Provider{
				Id:          &commonv1.UUID{Value: other},
				OwnerUserId: &commonv1.UUID{Value: fakeUserID},
				Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
				IsPrimary:   false,
			},
			&providersv1.Provider{
				Id:          &commonv1.UUID{Value: primary},
				OwnerUserId: &commonv1.UUID{Value: fakeUserID},
				Status:      providersv1.ProviderStatus_PROVIDER_STATUS_OFFLINE,
				IsPrimary:   true,
			},
		),
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/schedule", nil))
	w := httptest.NewRecorder()
	api.GetProviderSchedule(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
}

// TestResolveOwnedProviderID_ExplicitProviderIDOverridesPrimary asserts
// the ?provider_id= query param still wins (when caller actually owns
// it). Picker UI relies on this: selecting a non-primary daemon from
// the dropdown re-fetches with ?provider_id=X.
func TestResolveOwnedProviderID_ExplicitProviderIDOverridesPrimary(t *testing.T) {
	primary := uuid.NewString()
	picked := uuid.NewString()
	set := &clients.Set{
		ProvidersScheduling: &mockScheduling{
			getConfig: func(_ context.Context, req *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error) {
				if req.GetProviderId().GetValue() != picked {
					t.Fatalf("expected picked %s (query param), got %s", picked, req.GetProviderId().GetValue())
				}
				return &providersv1.GetSchedulingConfigResponse{}, nil
			},
		},
		ProvidersRegistration: staticRegistration(
			&providersv1.Provider{
				Id:          &commonv1.UUID{Value: primary},
				OwnerUserId: &commonv1.UUID{Value: fakeUserID},
				Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
				IsPrimary:   true,
			},
			&providersv1.Provider{
				Id:          &commonv1.UUID{Value: picked},
				OwnerUserId: &commonv1.UUID{Value: fakeUserID},
				Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
				IsPrimary:   false,
			},
		),
	}
	api := newAPI(t, set)
	r := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/schedule?provider_id="+picked, nil))
	w := httptest.NewRecorder()
	api.GetProviderSchedule(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
}

// TestSortOwnedProviders_Determinism unit-tests the per-owner sort.
// Pure function — order in MUST be irrelevant to order out.
func TestSortOwnedProviders_Determinism(t *testing.T) {
	now := time.Now().UTC()
	primary := uuid.NewString()
	freshActive := uuid.NewString()
	staleActive := uuid.NewString()
	offline := uuid.NewString()
	in := []*providersv1.Provider{
		{Id: &commonv1.UUID{Value: staleActive}, Status: providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE, LastSeenAt: timestamppb.New(now.Add(-time.Hour))},
		{Id: &commonv1.UUID{Value: offline}, Status: providersv1.ProviderStatus_PROVIDER_STATUS_OFFLINE, LastSeenAt: timestamppb.New(now)},
		{Id: &commonv1.UUID{Value: primary}, Status: providersv1.ProviderStatus_PROVIDER_STATUS_OFFLINE, LastSeenAt: timestamppb.New(now.Add(-2 * time.Hour)), IsPrimary: true},
		{Id: &commonv1.UUID{Value: freshActive}, Status: providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE, LastSeenAt: timestamppb.New(now)},
	}
	out := sortOwnedProviders(in)
	if out[0].GetId().GetValue() != primary {
		t.Fatalf("primary must be first, got %s", out[0].GetId().GetValue())
	}
	if out[1].GetId().GetValue() != freshActive {
		t.Fatalf("fresh ACTIVE non-primary must be second, got %s", out[1].GetId().GetValue())
	}
	if out[2].GetId().GetValue() != staleActive {
		t.Fatalf("stale ACTIVE must come before OFFLINE, got %s", out[2].GetId().GetValue())
	}
	if out[3].GetId().GetValue() != offline {
		t.Fatalf("OFFLINE non-primary must be last, got %s", out[3].GetId().GetValue())
	}
}

// TestSetPrimaryProvider_RoundTrip exercises the PUT handler end-to-end:
// validates the body parses, the upstream RPC is called with the
// authenticated owner_user_id, and the response is forwarded.
func TestSetPrimaryProvider_RoundTrip(t *testing.T) {
	pid := uuid.NewString()
	var seenOwner, seenPID string
	set := &clients.Set{
		ProvidersRegistration: &mockRegistration{
			setPrimaryProvider: func(_ context.Context, req *providersv1.SetPrimaryProviderRequest) (*providersv1.SetPrimaryProviderResponse, error) {
				seenOwner = req.GetOwnerUserId().GetValue()
				seenPID = req.GetProviderId().GetValue()
				return &providersv1.SetPrimaryProviderResponse{
					Provider: &providersv1.Provider{
						Id:        &commonv1.UUID{Value: pid},
						IsPrimary: true,
					},
				}, nil
			},
		},
	}
	api := newAPI(t, set)
	body, _ := json.Marshal(map[string]string{"provider_id": pid})
	r := withAuth(httptest.NewRequest(http.MethodPut, "/api/v1/provide/primary-provider", bytes.NewReader(body)))
	w := httptest.NewRecorder()
	api.SetPrimaryProvider(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	if seenOwner != fakeUserID {
		t.Fatalf("upstream owner_user_id = %s, want caller %s", seenOwner, fakeUserID)
	}
	if seenPID != pid {
		t.Fatalf("upstream provider_id = %s, want %s", seenPID, pid)
	}
}

// TestSetPrimaryProvider_RequiresProviderID rejects requests with an
// empty body or no provider_id.
func TestSetPrimaryProvider_RequiresProviderID(t *testing.T) {
	set := &clients.Set{
		ProvidersRegistration: &mockRegistration{
			setPrimaryProvider: func(context.Context, *providersv1.SetPrimaryProviderRequest) (*providersv1.SetPrimaryProviderResponse, error) {
				t.Fatal("upstream must not be called when provider_id is missing")
				return nil, nil
			},
		},
	}
	api := newAPI(t, set)
	body, _ := json.Marshal(map[string]string{})
	r := withAuth(httptest.NewRequest(http.MethodPut, "/api/v1/provide/primary-provider", bytes.NewReader(body)))
	w := httptest.NewRecorder()
	api.SetPrimaryProvider(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d body=%s", w.Code, w.Body.String())
	}
}

// TestSetPrimaryProvider_RequiresAuth makes sure the route refuses
// unauthenticated callers — same gate as every other /provide/* path.
func TestSetPrimaryProvider_RequiresAuth(t *testing.T) {
	api := newAPI(t, &clients.Set{})
	body, _ := json.Marshal(map[string]string{"provider_id": uuid.NewString()})
	r := httptest.NewRequest(http.MethodPut, "/api/v1/provide/primary-provider", bytes.NewReader(body))
	w := httptest.NewRecorder()
	api.SetPrimaryProvider(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", w.Code)
	}
}
