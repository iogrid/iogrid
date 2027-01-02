package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// scriptedValidator scripts inner-Validate outcomes per call.
type scriptedValidator struct {
	calls   int
	results []error
}

func (f *scriptedValidator) Validate(ctx context.Context, apiKey string) (Key, error) {
	i := f.calls
	f.calls++
	if i >= len(f.results) {
		i = len(f.results) - 1
	}
	if e := f.results[i]; e != nil {
		return Key{}, e
	}
	return Key{Workspace: "ws-1", Customer: "cust-1", Tier: "SUBSCRIPTION_TIER_UNSPECIFIED"}, nil
}

// stubApiKeyService implements the real Connect handler so the decorator
// speaks the actual protocol in tests.
type stubApiKeyService struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	fail bool
}

func (s *stubApiKeyService) RegisterConsumerAccount(ctx context.Context, req *connect.Request[billingv1.RegisterConsumerAccountRequest]) (*connect.Response[billingv1.RegisterConsumerAccountResponse], error) {
	if s.fail {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("stub down"))
	}
	return connect.NewResponse(&billingv1.RegisterConsumerAccountResponse{
		CustomerId: &commonv1.UUID{Value: "00000000-0000-4000-8000-000000000001"},
		Tier:       billingv1.SubscriptionTier_SUBSCRIPTION_TIER_UNSPECIFIED,
		Created:    true,
	}), nil
}

func registerStub(t *testing.T, fail bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	path, h := billingv1connect.NewApiKeyServiceHandler(&stubApiKeyService{fail: fail})
	mux.Handle(path, h)
	return httptest.NewServer(mux)
}

// Miss → register → re-validate success: the heal-on-touch path.
func TestConsumerRegistering_HealsOnFirstUse(t *testing.T) {
	srv := registerStub(t, false)
	defer srv.Close()
	inner := &scriptedValidator{results: []error{errInvalidKey, nil}}
	v := NewConsumerRegisteringValidator(inner, srv.URL, nil, NewFromOneNetwork, NewInAnHour)

	key, err := v.Validate(context.Background(), "1234567890123456")
	if err != nil {
		t.Fatalf("expected heal, got %v", err)
	}
	if key.Workspace != "ws-1" || inner.calls != 2 {
		t.Fatalf("expected re-validate after register (calls=%d key=%+v)", inner.calls, key)
	}
}

// Non-consumer-shaped keys never trigger registration.
func TestConsumerRegistering_PassesThroughWorkspaceKeys(t *testing.T) {
	srv := registerStub(t, false)
	defer srv.Close()
	inner := &scriptedValidator{results: []error{errInvalidKey}}
	v := NewConsumerRegisteringValidator(inner, srv.URL, nil, NewFromOneNetwork, NewInAnHour)

	_, err := v.Validate(context.Background(), "iog_abc123def456")
	if err == nil {
		t.Fatalf("expected the original auth error to stand")
	}
	if inner.calls != 1 {
		t.Fatalf("registration must not fire for non-consumer keys (calls=%d)", inner.calls)
	}
}

// Registration failure → nobody gets in, and nobody is told that their number is wrong.
func TestConsumerRegistering_FailsClosedWhenRegisterUnavailable(t *testing.T) {
	srv := registerStub(t, true)
	defer srv.Close()
	inner := &scriptedValidator{results: []error{errInvalidKey}}
	v := NewConsumerRegisteringValidator(inner, srv.URL, nil, NewFromOneNetwork, NewInAnHour)

	_, err := v.Validate(context.Background(), "1234567890123456")
	if err == nil || errors.Is(err, errInvalidKey) {
		t.Fatalf("expected that nobody knows the number, got %v", err)
	}
	if inner.calls != 1 {
		t.Fatalf("no re-validate after failed registration (calls=%d)", inner.calls)
	}
}

// What a phone hears when its new number has to wait, at every door, and that we count why.
func TestConsumerRegistering_TooManyNewIsNoUsedShare(t *testing.T) {
	for why, want := range map[error]struct {
		status      int
		code, words string
	}{
		errTooManyNew:     {http.StatusServiceUnavailable, store.RefusedTooManyNew, "please try again in a few minutes"},
		errNetworkStopped: {http.StatusForbidden, store.RefusedNetwork, "a paid month works here"},
	} {
		refusedAtEveryDoor(t, why, want.status, want.code, want.words)
	}
}

func refusedAtEveryDoor(t *testing.T, why error, status int, code, words string) {
	t.Helper()
	st := &failingStore{Memory: store.NewMemory().(*store.Memory)}
	r := chi.NewRouter()
	v := &scriptedValidator{results: []error{why}}
	if err := Mount(r, st, slog.New(slog.DiscardHandler), v, nil, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	MountHomes(r, st, v, nil, Homes{}, slog.New(slog.DiscardHandler))
	id := uuid.NewString()
	for _, path := range []string{"/v1/vpn/sessions", "/v1/vpn/sessions/mobile", pathHomeSession} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"customer_id":"`+id+`","region":"auto","client_public_key":"`+aPhoneKey+`","api_key":"`+aNumber+`"}`)))
		if w.Code != status || !strings.Contains(w.Body.String(), `"code":"`+code+`"`) || !strings.Contains(w.Body.String(), words) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if !slices.Equal(st.refused, []string{"auto " + code, "auto " + code}) {
		t.Errorf("counted: %v", st.refused)
	}
}
