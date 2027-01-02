package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1/identityv1connect"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/handlers"
)

// notOfAWorkspace names the routes that change something and that a member who only looks may call all
// the same, under the reason why. Every other one has to refuse such a member.
var notOfAWorkspace = map[string]string{
	"it is about the person alone": `
		DELETE /api/v1/me
		DELETE /api/v1/me/identifiers/{id}
		POST /api/v1/me/leaving
		DELETE /api/v1/me/leaving
		DELETE /api/v1/me/wishes/{what}
		PUT /api/v1/me/preferred-landing-role
		POST /api/v1/account/sign-out
		DELETE /api/v1/account/sessions/{id}
		POST /api/v1/account/wallets
		POST /api/v1/account/wallets/challenge
		DELETE /api/v1/account/wallets/{address}
		POST /api/v1/account/notifications
		POST /api/v1/vpn/devices
		DELETE /api/v1/vpn/devices/{id}
		POST /api/v1/offramp/start`,
	"it is about their own computers and what these have earned": `
		POST /api/v1/provide/schedule
		PUT /api/v1/provide/earnings/choice
		POST /api/v1/provide/earnings/wallet
		POST /api/v1/provide/earnings/wallet/ask
		POST /api/v1/provide/earnings/wallet/undo
		POST /api/v1/provide/earnings/wallet/disconnect
		POST /api/v1/provide/earnings/wallet/connect
		POST /api/v1/provide/earnings/wallet/connect/{id}
		DELETE /api/v1/provide/earnings/wallet/connect/{id}
		PUT /api/v1/provide/payout-method
		PUT /api/v1/provide/primary-provider
		POST /api/v1/provide/terms
		POST /api/v1/provide/machines/{id}/build-check
		POST /api/v1/provide/machines/{id}/switch-off
		POST /api/v1/provide/machines/{id}/program
		POST /api/v1/provide/machines/{id}/pause
		POST /api/v1/provide/machines/{id}/other-computer
		DELETE /api/v1/provide/machines/{id}
		DELETE /api/v1/vpn/shares/{id}
		POST /api/v1/provide/pairing-tokens`,
	"it is a device of their own, which goes out through a computer of their own": `
		POST /api/v1/vpn/home/devices
		DELETE /api/v1/vpn/home/devices/{id}
		POST /api/v1/vpn/own/codes
		DELETE /api/v1/vpn/own/devices/{id}`,
	"it makes a workspace that belongs to them": `
		POST /api/v1/onboard/customer
		POST /api/v1/workspaces`,
	"it only shows what a program asks for, and the answer is another call": `
		POST /api/v1/customer/connect/look`,
	"it is their own answer to an invitation": `
		POST /api/v1/invitations/{invitation}
		DELETE /api/v1/invitations/{invitation}`,
	"anybody may, also without a sign-in": `
		POST /api/v1/account/sign-in/google
		POST /api/v1/account/sign-in/google/complete
		POST /api/v1/account/sign-in/magic
		POST /api/v1/account/sign-in/magic/complete
		POST /api/v1/ask
		POST /api/v1/tell-me
		POST /api/v1/wallet-proofs
		POST /api/v1/webhooks/offramp/{providerName}
		POST /api/v1/webhooks/ping`,
	"only a service of ours may, with its token": `
		POST /api/v1/me/identifiers
		POST /api/v1/transparency/publish`,
	byIdentity: `
		PATCH /api/v1/workspaces/{id}
		DELETE /api/v1/workspaces/{id}
		POST /api/v1/workspaces/{id}/members
		PATCH /api/v1/workspaces/{id}/members/{userID}
		DELETE /api/v1/workspaces/{id}/members/{userID}
		POST /api/v1/workspaces/{id}/invitations
		DELETE /api/v1/workspaces/{id}/invitations/{invitation}`,
}

const byIdentity = "identity-svc looks at the role itself, see its TestWhoOnlyLooksChangesNoTeam"

// A member who only looks, or only sees the bills, changes nothing in a workspace and spends nothing of
// it. Every route that can change something is asked as such a member, with the example that stands in the
// list of the published routes. A route that comes later is found here by itself: it refuses, or somebody
// has said why it need not.
func TestWhoOnlyLooksChangesNothing(t *testing.T) {
	examples := map[string]string{} // "POST /path" -> "/path?query body"
	text, err := os.ReadFile("../../../../tests/startup/testdata/published.txt")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(text)) {
		part := strings.SplitN(strings.TrimSpace(line), " ", 5)
		if len(part) < 4 || part[0] != "gateway-bff" {
			continue
		}
		path, _, _ := strings.Cut(part[2], "?")
		examples[part[1]+" "+path] = part[2] + " " + strings.Join(part[4:], "")
	}
	reasons := map[string]string{}
	for why, routes := range notOfAWorkspace {
		for route := range strings.Lines(strings.TrimSpace(routes)) {
			reasons[strings.TrimSpace(route)] = why
		}
	}

	w := newLookOnly(t)
	found := 0
	if err := chi.Walk(w.routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = method + " " + strings.TrimSuffix(route, "/")
		if method == http.MethodGet {
			return nil
		}
		found++
		example, ok := examples[route]
		if !ok {
			t.Errorf("%s has no example in tests/startup/testdata/published.txt", route)
			return nil
		}
		why, free := reasons[route]
		delete(reasons, route)
		owner, ownerCalls := w.ask(identityv1.Role_ROLE_OWNER, method, example)
		for _, role := range []identityv1.Role{identityv1.Role_ROLE_READ_ONLY, identityv1.Role_ROLE_BILLING_ONLY} {
			status, calls := w.ask(role, method, example)
			refused := status == http.StatusForbidden && len(calls) == 0
			switch {
			case strings.HasPrefix(route, method+" /api/v1/admin/"):
				if !refused || owner != http.StatusForbidden || len(ownerCalls) != 0 {
					t.Errorf("%s is for operators, and it answers %s %d after %q, and an owner %d after %q", route, role, status, calls, owner, ownerCalls)
				}
			case !free && !refused:
				t.Errorf("%s may %s: %d, after %q. Refuse that, or say in notOfAWorkspace why not", role, route, status, calls)
			case !free && len(ownerCalls) == 0:
				t.Errorf("%s refuses the owner too, with %d: this example says nothing about the role", route, owner)
			case free && refused && len(ownerCalls) > 0:
				t.Errorf("%s refuses %s, so notOfAWorkspace need not name it (%s)", route, role, why)
			case why == byIdentity && (len(calls) == 0 || slices.ContainsFunc(calls, func(c string) bool { return !strings.HasPrefix(c, "identity ") })):
				t.Errorf("%s as %s asks more than identity-svc: %q", route, role, calls)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(reasons) > 0 || found < 80 {
		t.Errorf("%d routes that change something; notOfAWorkspace names some that are not there: %v", found, reasons)
	}
}

// lookOnly is a gateway-bff with every service behind it. It writes down what these are asked, but for the
// role of the caller and whether the account is still here.
type lookOnly struct {
	identityv1connect.UnimplementedWorkspaceServiceHandler
	t      *testing.T
	routes *chi.Mux
	calls  []string
	role   identityv1.Role
}

func newLookOnly(t *testing.T) *lookOnly {
	w := &lookOnly{t: t}
	says := func(name string, next http.Handler) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, ".WorkspaceService/GetWorkspace"):
				next.ServeHTTP(rw, r)
				return
			case strings.HasSuffix(r.URL.Path, "/gone"):
				_, _ = io.WriteString(rw, `{"gone":false}`)
				return
			}
			w.calls = append(w.calls, name+" "+r.Method+" "+r.URL.Path)
			if kind := r.Header.Get("Content-Type"); strings.HasPrefix(kind, "application/proto") {
				rw.Header().Set("Content-Type", kind) // an empty message
				return
			}
			rw.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(rw, `{}`)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	_, workspaces := identityv1connect.NewWorkspaceServiceHandler(w)
	identity, others := says("identity", workspaces), says("others", nil)
	set := clients.New(clients.Config{IdentityURL: identity.URL, ProvidersURL: others.URL, WorkloadsURL: others.URL,
		AntiabuseURL: others.URL, BillingURL: others.URL, BuildsURL: others.URL, ServiceToken: "s3cret"}, others.Client())
	person := anyJWT{}
	person.claims.Subject = "11111111-1111-4111-8111-111111111111"
	person.claims.StepUp = true // nothing is refused because the sign-in is an old one
	w.routes = chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Clients: set, Verifier: person, Workspaces: set.Workspaces,
		OffRamp:     handlers.NewOffRampProxy(others.URL, others.Client()),
		APIKeyStore: handlers.NewBillingAPIKeyStore(billingv1connect.NewApiKeyServiceClient(others.Client(), others.URL))})(w.routes)
	return w
}

func (w *lookOnly) ask(role identityv1.Role, method, example string) (int, []string) {
	target, body, _ := strings.Cut(example, " ")
	path, query, _ := strings.Cut(target, "?")
	path = strings.NewReplacer("/programs/{id}", "/programs/0123456789abcdef0123456789abcdef", "/builds/{id}", "/builds/0123456789abcdef0123456789abcdef", "{id}", "11111111-1111-4111-8111-111111111111", "{userID}", "22222222-2222-4222-8222-222222222222", "{invitation}", "33333333-3333-4333-8333-333333333333",
		"{request}", "44444444-4444-4444-8444-444444444444", "{machine}", "55555555-5555-4555-8555-555555555555", "{workspace}", "66666666-6666-4666-8666-666666666666", "{customer}", "77777777-7777-4777-8777-777777777777", "{link}", "a1", "{visit}", "a1", "{app}", "a1",
		"{address}", "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU", "{providerName}", "moonpay", "{what}", "box").Replace(path)
	if strings.Contains(path, "{") {
		w.t.Fatalf("%s: say here what stands for the part in brackets", path)
	}
	w.role, w.calls = role, nil
	r := httptest.NewRequest(method, path+"?"+query, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer a login")
	rec := httptest.NewRecorder()
	w.routes.ServeHTTP(rec, r)
	return rec.Code, w.calls
}

func (w *lookOnly) GetWorkspace(context.Context, *connect.Request[identityv1.GetWorkspaceRequest]) (*connect.Response[identityv1.GetWorkspaceResponse], error) {
	return connect.NewResponse(&identityv1.GetWorkspaceResponse{CallerRole: w.role}), nil
}

// Nobody needs more than twenty keys for devices in an hour.
func TestKeysForDevicesAreLimited(t *testing.T) {
	w := newLookOnly(t)
	for i := range 21 {
		code, _ := w.ask(identityv1.Role_ROLE_OWNER, http.MethodPost, `/api/v1/vpn/devices {"name":"n"}`)
		if (code == http.StatusTooManyRequests) != (i == 20) {
			t.Fatalf("number %d: %d", i+1, code)
		}
	}
}
