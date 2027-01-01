package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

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
	v := NewConsumerRegisteringValidator(inner, srv.URL, nil)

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
	v := NewConsumerRegisteringValidator(inner, srv.URL, nil)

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
	v := NewConsumerRegisteringValidator(inner, srv.URL, nil)

	_, err := v.Validate(context.Background(), "1234567890123456")
	if err == nil || errors.Is(err, errInvalidKey) {
		t.Fatalf("expected that nobody knows the number, got %v", err)
	}
	if inner.calls != 1 {
		t.Fatalf("no re-validate after failed registration (calls=%d)", inner.calls)
	}
}

// A program cannot make as many numbers as it likes, and nobody who has one is kept out by it.
func TestConsumerRegistering_NoNetworkMakesNumbersByTheThousand(t *testing.T) {
	srv := registerStub(t, false)
	defer srv.Close()
	from := func(peer, forwarded string) context.Context {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = peer
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		return from(r)
	}
	v := NewConsumerRegisteringValidator(nil, srv.URL, nil)
	newOne := func(ctx context.Context) error {
		v.inner = &scriptedValidator{results: []error{errInvalidKey, nil}}
		_, err := v.Validate(ctx, aNumber)
		return err
	}
	const edge = "10.42.0.7:4711"
	for _, c := range []struct {
		name       string
		ctx        func(n int) context.Context
		most       int
		stillComes context.Context
	}{
		{"one address, whatever it writes in front", func(n int) context.Context { return from(edge, fmt.Sprintf("198.51.100.%d, 203.0.113.7", n%250)) }, newFromOneNetwork, from(edge, "203.0.113.8")},
		{"one network of IPv6", func(n int) context.Context { return from(edge, fmt.Sprintf("2001:db8:1:2::%x", n+1)) }, newFromOneNetwork, from(edge, "2001:db8:1:3::1")},
		{"nobody can tell", func(n int) context.Context { return from(fmt.Sprintf("10.42.0.%d:4711", n%250), "") }, newFromUnknown, from(edge, "203.0.113.9")},
	} {
		for n := range c.most {
			if err := newOne(c.ctx(n)); err != nil {
				t.Fatalf("%s: number %d: %v", c.name, n+1, err)
			}
		}
		if err := newOne(c.ctx(c.most)); !errors.Is(err, errTooManyNew) {
			t.Errorf("%s: one more after %d: %v", c.name, c.most, err)
		}
		if err := newOne(c.stillComes); err != nil {
			t.Errorf("%s: another network is kept out: %v", c.name, err)
		}
		v.inner = &scriptedValidator{results: []error{nil}}
		if _, err := v.Validate(c.ctx(0), aNumber); err != nil {
			t.Errorf("%s: a number that is known is kept out: %v", c.name, err)
		}
	}
	if !v.today.oneMore("203.0.113.7", time.Now().Add(24*time.Hour)) {
		t.Error("the next day nobody new comes in")
	}
}

// What a phone hears of it: a problem of ours and not that its free share is used up, and we count why.
func TestConsumerRegistering_TooManyNewIsNoUsedShare(t *testing.T) {
	st := &failingStore{Memory: store.NewMemory().(*store.Memory)}
	r := chi.NewRouter()
	if err := Mount(r, st, slog.New(slog.DiscardHandler), &scriptedValidator{results: []error{errTooManyNew}}, nil); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	for _, path := range []string{"/v1/vpn/sessions", "/v1/vpn/sessions/mobile"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"customer_id":"`+id+`","region":"auto","client_public_key":"`+aPhoneKey+`","api_key":"`+aNumber+`"}`)))
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"too_many_new"`) || !strings.Contains(w.Body.String(), "please try again tomorrow") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if !slices.Equal(st.refused, []string{"auto " + store.RefusedTooManyNew}) {
		t.Errorf("counted: %v", st.refused)
	}
}
