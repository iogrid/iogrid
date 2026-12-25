package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// The table of docs/adr/0004-paying-for-builds.md, section 8.
func TestWhoCallsIsCounted(t *testing.T) {
	const user = "11111111-1111-4111-8111-111111111111"
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.GatewayBFF)
	jwt := anyJWT{}
	jwt.claims.Subject = user
	r := chi.NewRouter()
	Mount(Deps{
		Config: &config.Config{ServiceToken: "s3cret"}, Clients: &clients.Set{Identity: &identifierRecorder{}}, Verifier: jwt,
		Callers: workload.NewReceiver(workload.GatewayBFF, slog.New(slog.DiscardHandler)),
	})(r)
	call := func(method, path, body string, header ...string) func() *http.Request {
		return func() *http.Request {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer s3cret")
			for i := 0; i+1 < len(header); i += 2 {
				req.Header.Set(header[i], header[i+1])
			}
			return req
		}
	}
	const report, identifier = `{"year":2026,"quarter":4}`, `{"kind":"IDENTIFIER_KIND_MAGIC_LINK","verified_email":"a@example.org"}`

	cluster.Door(t, workload.GatewayBFF, r, call("POST", "/api/v1/transparency/publish", report), "Authorization", workload.TransparencyReport)
	// "Authorization: wrong" is no longer the service token but, here, the login of a user.
	named := call("POST", "/api/v1/me/identifiers", identifier, auth.ServiceUserIDHeader, user)
	cluster.Door(t, workload.GatewayBFF, r, named, "Authorization", workload.Web, workload.Admin)

	// Only the admin site names an administrator.
	for _, role := range []string{"ADMIN", "USER,admin", "USER_ROLE_ADMIN"} {
		operator := call("POST", "/api/v1/me/identifiers", identifier, auth.ServiceUserIDHeader, user, auth.ServiceUserRolesHeader, role)
		cluster.Door(t, workload.GatewayBFF, r, operator, "Authorization", workload.Admin)
	}

	// A user with his own login, from outside, is nobody who has to show anything.
	for name, c := range map[string]func() *http.Request{
		"login":        call("GET", "/api/v1/provide/schedule", "", "Authorization", "Bearer login"),
		"no login":     call("GET", "/api/v1/provide/schedule", "", "Authorization", ""),
		"public":       call("GET", "/status/transparency/", "", "Authorization", ""),
		"from outside": call("POST", "/api/v1/me/identifiers", identifier, auth.ServiceUserIDHeader, user, svcauth.OutsideHeader, "1"),
	} {
		t.Run(name, func(t *testing.T) { cluster.NoDoor(t, workload.GatewayBFF, r, c) })
	}
}

// The clients of the handlers show who they are as well.
func TestHandlersUseTheTransport(t *testing.T) {
	var used []string
	t.Setenv("VPN_SVC_URL", "http://vpn")
	r := chi.NewRouter()
	Mount(Deps{
		Config: &config.Config{}, Clients: &clients.Set{Auth: oneWallet{}}, Verifier: adminJWT(), BillingSvcBaseURL: "http://billing",
		Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			used = append(used, r.URL.Host+r.URL.Path)
			return nil, http.ErrHandlerTimeout
		}),
	})(r)
	for _, path := range []string{"vpn/sessions", "billing/balance"} {
		if code := send(r, "GET", "/api/v1/customer/"+path, "login", ""); code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d", path, code)
		}
	}
	if len(used) != 2 || !strings.HasPrefix(used[0], "vpn/") || used[1] != "billing/v1/grid/balance" {
		t.Errorf("the transport was used for %q", used)
	}
}

// oneWallet is the identity-svc of a user with a wallet.
type oneWallet struct{ clients.AuthClient }

func (oneWallet) ListBoundWallets(context.Context, *identityv1.ListBoundWalletsRequest) (*identityv1.ListBoundWalletsResponse, error) {
	return &identityv1.ListBoundWalletsResponse{Bindings: []*identityv1.WalletBinding{{Address: "wallet"}}}, nil
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func adminJWT() anyJWT {
	v := anyJWT{}
	v.claims.Subject, v.claims.Roles = "11111111-1111-4111-8111-111111111111", []string{"ADMIN", "CUSTOMER"}
	return v
}
