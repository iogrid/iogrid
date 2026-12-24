package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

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
	used := false
	r := chi.NewRouter()
	Mount(Deps{
		Config: &config.Config{}, Clients: &clients.Set{}, Verifier: adminJWT(), BillingSvcBaseURL: "http://billing",
		Transport: roundTripper(func(*http.Request) (*http.Response, error) { used = true; return nil, http.ErrHandlerTimeout }),
	})(r)
	t.Setenv("VPN_SVC_URL", "http://vpn")
	r = chi.NewRouter()
	Mount(Deps{
		Config: &config.Config{}, Clients: &clients.Set{}, Verifier: adminJWT(),
		Transport: roundTripper(func(*http.Request) (*http.Response, error) { used = true; return nil, http.ErrHandlerTimeout }),
	})(r)
	if code := send(r, "GET", "/api/v1/customer/vpn/sessions", "login", ""); code != http.StatusBadGateway || !used {
		t.Errorf("%d, and the transport was used: %v", code, used)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func adminJWT() anyJWT {
	v := anyJWT{}
	v.claims.Subject, v.claims.Roles = "11111111-1111-4111-8111-111111111111", []string{"ADMIN", "CUSTOMER"}
	return v
}
