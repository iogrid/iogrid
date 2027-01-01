package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/handlers"
)

const teamsWorkspace, teamsOwner = "66666666-6666-4666-8666-666666666666", "11111111-1111-4111-8111-111111111111"

// oneTeam is a workspace in which everybody works who asks.
type oneTeam struct{ handlers.WorkspaceClient }

func (oneTeam) ListWorkspaces(context.Context, *identityv1.ListWorkspacesRequest) (*identityv1.ListWorkspacesResponse, error) {
	return &identityv1.ListWorkspacesResponse{Workspaces: []*identityv1.Workspace{{Id: &commonv1.UUID{Value: teamsWorkspace}, OwnerUserId: &commonv1.UUID{Value: teamsOwner}}}}, nil
}

// An administrator stops the VPN of a customer and lifts it, and the customer reads why on the page of the VPN.
func TestStopTheVPNOfACustomer(t *testing.T) {
	const admin, customer = teamsOwner, "77777777-7777-4777-8777-777777777777"
	stopped, away := "", false
	var seen, acts []string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Path, "/internal/v1/acts") {
			acts = append(acts, string(body))
			keepAct(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/gone") {
			_, _ = io.WriteString(w, `{"gone":false}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			t.Error("without the service token")
		}
		seen = append(seen, strings.TrimSpace(r.Method+" "+r.URL.String()+" "+string(body)))
		at := strings.TrimPrefix(r.URL.Path, "/v1/vpn/operator/stops/")
		switch {
		case away:
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.Method == http.MethodPut:
			stopped = at
			_, _ = io.WriteString(w, `{"stopped":true,"before":false}`)
		case at == stopped:
			_, _ = io.WriteString(w, `{"stopped":true,"reason":"It sent spam.","stopped_at":"2027-01-01T00:00:00Z"}`)
		default:
			_, _ = io.WriteString(w, `{"stopped":false}`)
		}
	}))
	defer service.Close()
	t.Setenv("VPN_SVC_URL", service.URL)
	to := clients.IdentityRawForwarder{BaseURL: service.URL, ServiceToken: "s3cret", HTTPClient: service.Client()}
	jwt := anyJWT{}
	call := func(who, role, method, path, body string) *httptest.ResponseRecorder {
		seen, acts = nil, nil
		jwt.claims.Subject, jwt.claims.Roles = who, []string{role}
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: oneTeam{},
			Clients: &clients.Set{BillingRaw: to, IdentityRaw: to}})(r)
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer x")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const path, at = "/api/v1/admin/vpn/customers/" + customer + "/stop", "/v1/vpn/operator/stops/" + customer
	const stop = `{"stopped":true,"reason":"It sent spam."}`
	for _, c := range []struct {
		when, role, method, path, body string
		want                           int
		has                            string
		asks                           []string
	}{
		{"not an administrator", "CUSTOMER", "PUT", path, stop, 403, "", nil},
		{"not an administrator looks", "CUSTOMER", "GET", path, "", 403, "", nil},
		{"nobody", "ADMIN", "PUT", "/api/v1/admin/vpn/customers/x/stop", stop, 400, "", nil},
		{"no reason", "ADMIN", "PUT", path, `{"stopped":true,"reason":" "}`, 400, "", []string{"GET " + at}},
		{"stop or lift", "ADMIN", "PUT", path, `{"reason":"It sent spam."}`, 400, "", []string{"GET " + at}},
		{"how it stands", "ADMIN", "GET", path, "", 200, `"stopped":false`, []string{"GET " + at}},
		// The log has how it stood and how it stands.
		{"it is stopped", "ADMIN", "PUT", path, stop, 200, `"before":false`, []string{"GET " + at, "PUT " + at + ` {"by":"` + admin + `","reason":"It sent spam.","stopped":true}`, "GET " + at}},
	} {
		if w := call(admin, c.role, c.method, c.path, c.body); w.Code != c.want || !strings.Contains(w.Body.String(), c.has) || !slices.Equal(seen, c.asks) {
			t.Errorf("%s: %d %s, asked %q", c.when, w.Code, w.Body, seen)
		}
	}
	if log := strings.Join(acts, "\n"); !strings.Contains(log, `"act":"PUT /vpn/customers/`+customer+`/stop"`) || !strings.Contains(log, `"before":{"stopped":false}`) ||
		!strings.Contains(log, `"after":{"stopped":true}`) || strings.Contains(log, "spam") {
		t.Errorf("the log: %s", log)
	}

	const home, reason = "/api/v1/vpn/home", `"stopped":{"reason":"It sent spam.","stopped_at":"2027-01-01T00:00:00Z"}`
	if w := call(customer, "CUSTOMER", "GET", home, ""); w.Code != 200 || !strings.Contains(w.Body.String(), reason) {
		t.Errorf("the page of the customer: %d %s", w.Code, w.Body)
	}
	if w := call(admin, "CUSTOMER", "GET", home, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"stopped":null`) {
		t.Errorf("the page of somebody else: %d %s", w.Code, w.Body)
	}
	stopped = teamsWorkspace
	if w := call(admin, "CUSTOMER", "GET", home, ""); w.Code != 200 || !strings.Contains(w.Body.String(), reason) {
		t.Errorf("the page of the owner of a stopped workspace: %d %s", w.Code, w.Body)
	}
	if w := call(customer, "CUSTOMER", "GET", home, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"stopped":null`) {
		t.Errorf("the page of somebody else who works there: %d %s", w.Code, w.Body)
	}
	away = true
	if w := call(admin, "CUSTOMER", "GET", home, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"stopped":null`) {
		t.Errorf("the page while vpn-svc is away: %d %s", w.Code, w.Body)
	}
}
