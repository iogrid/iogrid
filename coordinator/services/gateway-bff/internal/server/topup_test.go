package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/handlers"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const buyer, team = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"

// member answers as identity-svc does about one workspace.
type member struct {
	handlers.WorkspaceClient
	role identityv1.Role
	err  error
}

func (m member) GetWorkspace(_ context.Context, in *identityv1.GetWorkspaceRequest) (*identityv1.GetWorkspaceResponse, error) {
	if m.err != nil {
		return nil, m.err
	}
	if in.GetId().GetValue() != team {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("not a member"))
	}
	return &identityv1.GetWorkspaceResponse{CallerRole: m.role}, nil
}

type heard struct {
	line, body string
	header     http.Header
}

// till is a gateway-bff before a billing-svc that answers with a status and notes what it hears.
func till(t *testing.T, m member, status int) (http.Handler, *[]heard) {
	t.Helper()
	got := &[]heard{}
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		*got = append(*got, heard{r.Method + " " + r.URL.RequestURI(), string(raw), r.Header})
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(status)
		if status != http.StatusNoContent {
			_, _ = io.WriteString(w, `{"sells":true}`)
		}
	}))
	t.Cleanup(billing.Close)
	jwt := anyJWT{}
	jwt.claims.Subject = buyer
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(LargerBodies))
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: m, Clients: &clients.Set{
		BillingRaw: clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()},
	}})(r)
	return r, got
}

// Who comes back from Ping without a login asks with the two ids of the address, and with both.
func TestAPaymentWithoutALogin(t *testing.T) {
	const id = "33333333-3333-4333-8333-333333333333"
	const path = "/api/v1/payments/" + id + "?workspace_id="
	h, got := till(t, member{}, 200)
	if code := send(h, "GET", path+team, "", ""); code != 200 || len(*got) != 1 || (*got)[0].line != "GET /v1/credit/accounts/"+team+"/topups/"+id {
		t.Errorf("%d, and billing-svc heard %+v", code, *got)
	}
	*got = nil
	for _, wrong := range []string{path, path + "mine", "/api/v1/payments/mine?workspace_id=" + team} {
		if code := send(h, "GET", wrong, "", ""); code != 400 || len(*got) != 0 {
			t.Errorf("%s: %d, and billing-svc heard %+v", wrong, code, *got)
		}
	}
	h, _ = till(t, member{}, 404)
	if code := send(h, "GET", path+team, "", ""); code != 404 {
		t.Errorf("an order that is none: %d", code)
	}
}

// Only an owner or admin of a workspace buys for it, and billing-svc hears from the login who it was.
func TestWhoMayBuyCredit(t *testing.T) {
	const id = "33333333-3333-4333-8333-333333333333"
	const order = `{"id":"` + id + `","workspace_id":"` + team + `","units":3}`
	other := strings.ReplaceAll(order, team, id)
	const list = "/api/v1/customer/billing/topups?workspace_id="
	for _, c := range []struct {
		name     string
		m        member
		get, buy int // the status; the balance answers as get
	}{
		{"owner", member{role: identityv1.Role_ROLE_OWNER}, 200, 200},
		{"admin", member{role: identityv1.Role_ROLE_ADMIN}, 200, 200},
		{"who reads the bills", member{role: identityv1.Role_ROLE_BILLING_ONLY}, 200, 403},
		{"who reads", member{role: identityv1.Role_ROLE_READ_ONLY}, 200, 403},
		{"no role that we know", member{}, 200, 403},
		{"identity-svc is away", member{err: connect.NewError(connect.CodeUnavailable, errors.New("away"))}, 503, 503},
	} {
		h, got := till(t, c.m, 200)
		balance := "GET /v1/credit/accounts/" + team + "/balance"
		if c.buy == 200 {
			balance += "?wallets=true" // whose wallet something went to is not for every member
		}
		if code := send(h, "GET", "/api/v1/customer/billing/balance?workspace_id="+team, "a login", ""); code != c.get ||
			(code == 200) != (len(*got) == 1 && (*got)[0].line == balance) {
			t.Errorf("%s: the balance is %d, and billing-svc heard %+v", c.name, code, *got)
		}
		*got = nil
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", list+team, nil)
		r.Header.Set("Authorization", "Bearer a login")
		h.ServeHTTP(w, r)
		bought := send(h, "POST", "/api/v1/customer/billing/topups", "a login", order)
		if w.Code != c.get || bought != c.buy {
			t.Errorf("%s: %d and %d, want %d and %d", c.name, w.Code, bought, c.get, c.buy)
		}
		if c.buy != 200 {
			if len(*got) != 0 {
				t.Errorf("%s: billing-svc heard %+v", c.name, *got)
			}
			if c.get == 200 && w.Body.String() != "{\"broken\":false,\"sells\":false,\"topups\":[]}\n" {
				t.Errorf("%s: %s", c.name, w.Body)
			}
			continue
		}
		if len(*got) != 2 || (*got)[0].line != "GET /v1/credit/accounts/"+team+"/topups" || (*got)[1].line != "POST /v1/credit/topups" ||
			(*got)[1].body != `{"by":"`+buyer+`","id":"`+id+`","units":3,"workspace_id":"`+team+`"}` {
			t.Errorf("%s: billing-svc heard %+v", c.name, *got)
		}
	}

	const cancel = "/api/v1/customer/billing/topups/" + id + "/cancel"
	for name, c := range map[string]struct {
		role       identityv1.Role
		path, body string
		want       int
	}{
		"the owner gives up an order":  {identityv1.Role_ROLE_OWNER, cancel, `{"workspace_id":"` + team + `"}`, 200},
		"so does an admin":             {identityv1.Role_ROLE_ADMIN, cancel, `{"workspace_id":"` + team + `"}`, 200},
		"who reads the bills does not": {identityv1.Role_ROLE_BILLING_ONLY, cancel, `{"workspace_id":"` + team + `"}`, 403},
		"for another workspace":        {identityv1.Role_ROLE_OWNER, cancel, `{"workspace_id":"` + id + `"}`, 403},
		"for no workspace":             {identityv1.Role_ROLE_OWNER, cancel, `{}`, 400},
		"an order that is none":        {identityv1.Role_ROLE_OWNER, strings.Replace(cancel, id, "x", 1), `{"workspace_id":"` + team + `"}`, 400},
	} {
		h, got := till(t, member{role: c.role}, 200)
		code := send(h, "POST", c.path, "a login", c.body)
		if c.want == 200 && (code != 200 || len(*got) != 1 || (*got)[0].line != "POST /v1/credit/topups/"+id+"/cancel" || (*got)[0].body != c.body) {
			t.Errorf("%s: %d, and billing-svc heard %+v", name, code, *got)
		}
		if c.want != 200 && (code != 400 && code != 403 || c.want == 403 && code != 403 || len(*got) != 0) {
			t.Errorf("%s: %d, want %d, and billing-svc heard %+v", name, code, c.want, *got)
		}
		if code := send(h, "POST", c.path, "", c.body); code != 401 {
			t.Errorf("%s, not signed in: %d", name, code)
		}
	}

	h, got := till(t, member{role: identityv1.Role_ROLE_OWNER}, 200)
	if code := send(h, "GET", list+team+"&returned="+id, "a login", ""); code != 200 || len(*got) != 1 ||
		(*got)[0].line != "GET /v1/credit/accounts/"+team+"/topups?returned="+id {
		t.Errorf("the buyer is back: %d, and billing-svc heard %+v", code, *got)
	}
	*got = nil
	if code := send(h, "GET", list+team+"&returned=x%26y", "a login", ""); code != 400 || len(*got) != 0 {
		t.Errorf("back with what is no id: %d, and billing-svc heard %+v", code, *got)
	}
	for name, c := range map[string][3]string{ // method, path, body
		"another workspace":        {"POST", "", other},
		"to read another":          {"GET", "?workspace_id=" + id, ""},
		"he says who he is":        {"POST", "", strings.Replace(order, "{", `{"by":"`+id+`",`, 1)},
		"no workspace":             {"GET", "", ""},
		"a workspace that is none": {"GET", "?workspace_id=../../grants", ""},
		"nothing":                  {"POST", "", ""},
	} {
		if code := send(h, c[0], "/api/v1/customer/billing/topups"+c[1], "a login", c[2]); code != 400 && code != 403 {
			t.Errorf("%s: %d", name, code)
		}
		if c[0] == "GET" {
			if code := send(h, c[0], "/api/v1/customer/billing/balance"+c[1], "a login", c[2]); code != 400 && code != 403 {
				t.Errorf("the balance, %s: %d", name, code)
			}
		}
	}
	if len(*got) != 0 {
		t.Errorf("billing-svc heard %+v", *got)
	}
}

// Who may buy tokens may also pay a month of the VPN, and who it was comes from the login.
func TestWhoMayPayAMonthOfTheVPN(t *testing.T) {
	const path, other = "/api/v1/customer/billing/vpn-months", "33333333-3333-4333-8333-333333333333"
	paid := strings.Repeat("ab", 32)
	order := `{"workspace_id":"` + team + `","paid":"` + paid + `","most":"60000000000"}`
	for name, c := range map[string]struct {
		role identityv1.Role
		body string
		want int
	}{
		"the owner":              {identityv1.Role_ROLE_OWNER, order, 200},
		"an admin":               {identityv1.Role_ROLE_ADMIN, order, 200},
		"who reads the bills":    {identityv1.Role_ROLE_BILLING_ONLY, order, 403},
		"who reads":              {identityv1.Role_ROLE_READ_ONLY, order, 403},
		"for another workspace":  {identityv1.Role_ROLE_OWNER, strings.Replace(order, team, other, 1), 403},
		"for no workspace":       {identityv1.Role_ROLE_OWNER, `{"paid":"` + paid + `","most":"1"}`, 400},
		"he says who he is":      {identityv1.Role_ROLE_OWNER, strings.Replace(order, "{", `{"by":"`+other+`",`, 1), 400},
		"without the price seen": {identityv1.Role_ROLE_OWNER, `{"workspace_id":"` + team + `","paid":"` + paid + `","most":60}`, 400},
	} {
		h, got := till(t, member{role: c.role}, 200)
		code := send(h, "POST", path, "a login", c.body)
		if c.want == 200 && (code != 200 || len(*got) != 1 || (*got)[0].line != "POST /v1/credit/vpn-months" ||
			(*got)[0].body != `{"by":"`+buyer+`","most":"60000000000","paid":"`+paid+`","workspace_id":"`+team+`"}`) {
			t.Errorf("%s: %d, and billing-svc heard %+v", name, code, *got)
		}
		if c.want != 200 && (code != 400 && code != 403 || c.want == 403 && code != 403 || len(*got) != 0) {
			t.Errorf("%s: %d, want %d, and billing-svc heard %+v", name, code, c.want, *got)
		}
		if code := send(h, "POST", path, "", c.body); code != 401 {
			t.Errorf("%s, not signed in: %d", name, code)
		}
	}
}

// Whoever may pay a month may ask whether it is paid. billing-svc hears neither who asks nor for which workspace.
func TestWhoMayAskWhetherAMonthIsPaid(t *testing.T) {
	const path = "/api/v1/customer/billing/vpn-months/paid"
	paid := strings.Repeat("ab", 32)
	question := `{"workspace_id":"` + team + `","paid":"` + paid + `"}`
	for role, want := range map[identityv1.Role]int{
		identityv1.Role_ROLE_OWNER: 200, identityv1.Role_ROLE_ADMIN: 200, identityv1.Role_ROLE_BILLING_ONLY: 403, identityv1.Role_ROLE_READ_ONLY: 403,
	} {
		h, got := till(t, member{role: role}, 200)
		if code := send(h, "POST", path, "a login", question); code != want {
			t.Errorf("%s: %d, want %d", role, code, want)
		}
		if want == 200 && (len(*got) != 1 || (*got)[0].line != "POST /v1/credit/vpn-months/paid" || (*got)[0].body != `{"paid":"`+paid+`"}`) ||
			want != 200 && len(*got) != 0 {
			t.Errorf("%s: billing-svc heard %+v", role, *got)
		}
		if code := send(h, "POST", path, "", question); code != 401 {
			t.Errorf("%s, not signed in: %d", role, code)
		}
	}
}

// What Ping signed arrives at billing-svc byte for byte, with the headers of the signature and no others.
func TestTheMessagesOfPing(t *testing.T) {
	const path = "/api/v1/webhooks/ping"
	body := "{ \"type\" : \"payment.paid\",\r\n\t\"x\":\"\\u00e4\u00e4\x00\"}\n"
	for _, status := range []int{204, 401, 404, 503} {
		h, got := till(t, member{}, status)
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header["Webhook-Id"] = []string{"evt_1"}
		r.Header["Webhook-Timestamp"] = []string{"1700000000"}
		r.Header["Webhook-Signature"] = []string{"v1,a v1,b", "v1,c"}
		r.Header.Set("Authorization", "Bearer of somebody")
		r.Header.Set("X-Iogrid-User-Id", buyer)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Retry-After") != "7" || len(*got) != 1 {
			t.Fatalf("%d %v, billing-svc heard %+v", w.Code, w.Header(), *got)
		}
		in := (*got)[0]
		if in.line != "POST /v1/credit/ping/events" || in.body != body || in.header.Get("Authorization") != "Bearer s3cret" || in.header.Get("X-Iogrid-User-Id") != "" {
			t.Errorf("billing-svc heard %+v", in)
		}
		for _, name := range []string{"Webhook-Id", "Webhook-Timestamp", "Webhook-Signature"} {
			if !reflect.DeepEqual(in.header[name], r.Header[name]) {
				t.Errorf("%s: %q", name, in.header[name])
			}
		}
	}

	h, got := till(t, member{}, 204)
	if code := send(h, "POST", path, "", strings.Repeat("x", 1<<20+1)); code != http.StatusRequestEntityTooLarge || len(*got) != 0 {
		t.Errorf("a message that is too long: %d, and billing-svc heard %d", code, len(*got))
	}

	// billing-svc is away, or not connected: Ping has to send it again.
	for _, to := range []clients.IdentityRawForwarder{{}, {BaseURL: "http://127.0.0.1:1", ServiceToken: "s3cret", HTTPClient: http.DefaultClient}} {
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: noJWT{}, Clients: &clients.Set{BillingRaw: to}})(r)
		if code := send(r, "POST", path, "", "{}"); code != http.StatusServiceUnavailable {
			t.Errorf("without billing-svc: %d", code)
		}
	}
}
