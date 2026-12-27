package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// Whoever deletes their account takes the devices of both ways with them, also when a service is away for a moment.
func TestWhoeverLeavesTakesTheirVPN(t *testing.T) {
	var lock sync.Mutex
	var calls []string
	service := func(name string) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lock.Lock()
			defer lock.Unlock()
			if r.Header.Get("Authorization") != "Bearer s3cret" {
				t.Errorf("%s: without the service token", name)
			}
			call := name + " " + r.Method + " " + r.URL.Path
			first := !slices.Contains(calls, call)
			calls = append(calls, call)
			if first {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(s.Close)
		return s
	}
	ours, direct := service("program-gateway"), service("vpn-svc")
	through := "program-gateway DELETE /internal/v1/owners/" + fakeUserID + "/vpn"
	straight := "vpn-svc DELETE /internal/v1/vpn/accounts/" + fakeUserID

	for name, c := range map[string]struct {
		ours, direct string
		refused      error
		status       int
		want         []string
	}{
		"both ways":         {ours.URL, direct.URL, nil, http.StatusOK, []string{through, through, straight, straight}},
		"only the direct":   {"", direct.URL, nil, http.StatusOK, []string{straight, straight}},
		"neither is there":  {"", "", nil, http.StatusOK, nil},
		"the account stays": {ours.URL, direct.URL, connect.NewError(connect.CodePermissionDenied, errors.New("step_up_required")), http.StatusForbidden, nil},
	} {
		t.Run(name, func(t *testing.T) {
			calls = nil
			api := newAPI(t, &clients.Set{
				Identity: &mockIdentity{deleteAccount: func(context.Context, *identityv1.DeleteAccountRequest) (*identityv1.DeleteAccountResponse, error) {
					if len(calls) != 0 {
						t.Error("the devices went before the account")
					}
					return &identityv1.DeleteAccountResponse{}, c.refused
				}},
				ProgramsRaw: clients.IdentityRawForwarder{BaseURL: c.ours, ServiceToken: "s3cret", HTTPClient: http.DefaultClient},
			})
			api.VPNSvcBaseURL = c.direct
			// Whoever asked is gone before the answer.
			ctx, gone := context.WithCancel(t.Context())
			gone()
			w := httptest.NewRecorder()
			api.DeleteMyAccount(w, withAuth(httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/v1/me", strings.NewReader("{}"))))
			if w.Code != c.status || !slices.Equal(calls, c.want) {
				t.Errorf("%d %s\n%s", w.Code, w.Body, strings.Join(calls, "\n"))
			}
		})
	}
}
