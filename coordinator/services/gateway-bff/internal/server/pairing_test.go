package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

const pairingPath = "/api/v1/provide/pairing-tokens"

type fakeProviders struct {
	providersv1connect.UnimplementedProviderRegistrationServiceHandler
	owners chan string
	calls  atomic.Int32
	down   bool
}

func (f *fakeProviders) IssuePairingToken(_ context.Context, r *connect.Request[providersv1.IssuePairingTokenRequest]) (*connect.Response[providersv1.IssuePairingTokenResponse], error) {
	f.calls.Add(1)
	if f.down {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("down"))
	}
	f.owners <- r.Msg.GetOwnerUserId().GetValue()
	return connect.NewResponse(&providersv1.IssuePairingTokenResponse{PairingToken: "t"}), nil
}

// bffWithProviders is the whole router with the real client of providers-svc.
func bffWithProviders(t *testing.T, f *fakeProviders) http.Handler {
	t.Helper()
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	mux := http.NewServeMux()
	mux.Handle(providersv1connect.NewProviderRegistrationServiceHandler(f))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r := chi.NewRouter()
	Mount(Deps{
		Config:   &config.Config{ServiceToken: "s3cret"},
		Clients:  clients.New(clients.Config{ProvidersURL: srv.URL, ServiceToken: "s3cret", Retries: 2}, nil),
		Verifier: noJWT{},
	})(r)
	return r
}

func issueAs(h http.Handler, user string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, pairingPath, nil)
	r.Header.Set("Authorization", "Bearer s3cret")
	r.Header.Set(auth.ServiceUserIDHeader, user)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// One user who asks too often is refused; another one is not affected.
func TestPairingTokensAreLimitedPerUser(t *testing.T) {
	const alice, bob = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	f := &fakeProviders{owners: make(chan string, 20)}
	h := bffWithProviders(t, f)
	for i := 0; i < 10; i++ {
		if w := issueAs(h, alice); w.Code != http.StatusCreated {
			t.Fatalf("request %d: %d %s", i+1, w.Code, w.Body)
		}
		if got := <-f.owners; got != alice {
			t.Fatalf("token for %s", got)
		}
	}
	w := issueAs(h, alice)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("request 11: %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	if w := issueAs(h, bob); w.Code != http.StatusCreated || <-f.owners != bob {
		t.Errorf("another user: %d", w.Code)
	}
}

// A second attempt could leave a valid token behind that nobody sees.
func TestPairingTokenIsNotRetried(t *testing.T) {
	f := &fakeProviders{down: true}
	if w := issueAs(bffWithProviders(t, f), "11111111-1111-4111-8111-111111111111"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("providers-svc down: %d %s", w.Code, w.Body)
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
}
