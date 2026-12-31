package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// Only an administrator reaches the ledger, and it hears from his login who he is.
func TestLedgerForOperators(t *testing.T) {
	const admin, id = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	const build = "0123456789abcdef0123456789abcdef"
	type call struct {
		method, path, auth string
		body               map[string]any
	}
	var got []call
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := call{method: r.Method, path: r.URL.RequestURI(), auth: r.Header.Get("Authorization")}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &c.body)
		got = append(got, c)
		w.WriteHeader(http.StatusConflict) // passed on as it is
	}))
	defer billing.Close()

	const grant = `{"id":"` + id + `","workspace_id":"` + id + `","amount":"5","reason":"trial"}`
	administrator := []string{"ADMIN"}
	for _, c := range []struct {
		name, method, path, body string
		roles                    []string
		want                     int
		to                       string // the path at billing-svc, "" when it must hear nothing
		says                     map[string]any
	}{
		{"a user grants", "POST", "/credit/grants", grant, nil, 403, "", nil},
		{"a customer reads", "GET", "/credit", "", []string{"CUSTOMER"}, 403, "", nil},
		{"a user closes an alarm", "POST", "/alarms/7/close", `{}`, nil, 403, "", nil},
		{"he says who he is", "POST", "/credit/grants", `{"by":"` + id + `","reason":"x"}`, administrator, 400, "", nil},
		{"in other letters", "POST", "/credit/grants", `{"BY":"` + id + `","reason":"x"}`, administrator, 400, "", nil},
		{"a field nobody knows", "POST", "/credit/grants", `{"balance":"5"}`, administrator, 400, "", nil},
		{"a user reads the money", "GET", "/credit/money", "", nil, 403, "", nil},
		{"a user books some", "POST", "/credit/money/7/book", `{"workspace_id":"` + id + `","reason":"x"}`, nil, 403, "", nil},
		{"a user takes credit back", "POST", "/credit/takebacks", grant, nil, 403, "", nil},
		{"a user reads the receipts", "GET", "/credit/receipts", "", nil, 403, "", nil},
		{"a user books one", "POST", "/credit/receipts/7/book", `{"workspace_id":"` + id + `","reason":"x"}`, nil, 403, "", nil},
		{"a user opens a history", "GET", "/credit/accounts/" + id + "/balance", "", nil, 403, "", nil},
		{"a history of no workspace", "GET", "/credit/accounts/7/balance", "", administrator, 400, "", nil},
		{"an id that is a path", "POST", "/credit/holds/%2e%2e/refund", `{"reason":"x"}`, administrator, 400, "", nil},

		{"grant", "POST", "/credit/grants", grant, administrator, 409, "/v1/credit/grants",
			map[string]any{"id": id, "workspace_id": id, "amount": "5", "reason": "trial", "by": admin}},
		{"refund", "POST", "/credit/holds/" + build + "/refund", `{"reason":"x"}`, administrator, 409, "/v1/credit/holds/" + build + "/refund",
			map[string]any{"reason": "x", "by": admin}},
		{"thaw", "POST", "/credit/accounts/" + id + "/freeze", `{"frozen":false,"reason":"x"}`, administrator, 409, "/v1/credit/accounts/" + id + "/freeze",
			map[string]any{"frozen": false, "reason": "x", "by": admin}},
		{"close an alarm", "POST", "/alarms/7/close", `{}`, administrator, 409, "/v1/alarms/7/close", map[string]any{"by": admin}},
		{"a history, and not the wallets in it", "GET", "/credit/accounts/" + id + "/balance?wallets=true", "", administrator, 409, "/v1/credit/accounts/" + id + "/balance", nil},
		{"money", "GET", "/credit/money", "", administrator, 409, "/v1/credit/money", nil},
		{"write money down", "POST", "/credit/money", `{"transaction":"t","sender":"s","amount":"5","looked":true,"reason":"x"}`, administrator, 409, "/v1/credit/money",
			map[string]any{"transaction": "t", "sender": "s", "amount": "5", "looked": true, "reason": "x", "by": admin}},
		{"book it", "POST", "/credit/money/7/book", `{"workspace_id":"` + id + `","reason":"x"}`, administrator, 409, "/v1/credit/money/7/book",
			map[string]any{"workspace_id": id, "reason": "x", "by": admin}},
		{"close it", "POST", "/credit/money/7/close", `{"sent_back":false,"reason":"x"}`, administrator, 409, "/v1/credit/money/7/close",
			map[string]any{"sent_back": false, "reason": "x", "by": admin}},
		{"take credit back", "POST", "/credit/takebacks", grant, administrator, 409, "/v1/credit/takebacks",
			map[string]any{"id": id, "workspace_id": id, "amount": "5", "reason": "trial", "by": admin}},
		{"receipts", "GET", "/credit/receipts", "", administrator, 409, "/v1/credit/receipts", nil},
		{"book a receipt", "POST", "/credit/receipts/7/book", `{"workspace_id":"` + id + `","reason":"x"}`, administrator, 409, "/v1/credit/receipts/7/book",
			map[string]any{"workspace_id": id, "reason": "x", "by": admin}},
		{"more receipts", "GET", "/credit/receipts?after=2.17%26by=x", "", administrator, 409, "/v1/credit/receipts?after=2.17%26by%3Dx", nil},
		{"close a receipt", "POST", "/credit/receipts/7/close", `{"sent_back":false,"transfers":12,"reason":"x"}`, administrator, 409, "/v1/credit/receipts/7/close",
			map[string]any{"sent_back": false, "transfers": 12.0, "reason": "x", "by": admin}},
		{"balances", "GET", "/credit", "", administrator, 409, "/v1/credit", nil},
		{"a user reads an owner", "GET", "/earnings/" + id, "", nil, 403, "", nil},
		{"a user starts his payouts again", "POST", "/earnings/" + id + "/stop", `{"stopped":false}`, nil, 403, "", nil},
		{"earnings of an owner", "GET", "/earnings/" + id, "", administrator, 409, "/v1/earnings/" + id, nil},
		{"his builds", "GET", "/earnings/" + id + "/builds?state=paid", "", administrator, 409, "/v1/earnings/" + id + "/builds?state=paid", nil},
		{"stop his payouts", "POST", "/earnings/" + id + "/stop", `{"stopped":true,"reason":"x"}`, administrator, 409,
			"/v1/earnings/" + id + "/stop", map[string]any{"stopped": true, "reason": "x", "by": admin}},
		{"alarms", "GET", "/alarms", "", administrator, 409, "/v1/alarms", nil},
	} {
		got = nil
		jwt := anyJWT{}
		jwt.claims = auth.Claims{Roles: c.roles}
		jwt.claims.Subject = admin
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{
			IdentityRaw: actsKept(t),
			BillingRaw:  clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()},
		}})(r)
		code := send(r, c.method, "/api/v1/admin"+c.path, "a login", c.body)
		if c.method != "GET" { // the log reads what stands before the act
			got = slices.DeleteFunc(got, func(c call) bool { return c.method == "GET" })
		}
		var want []call
		if c.to != "" {
			want = []call{{c.method, c.to, "Bearer s3cret", c.says}}
		}
		if code != c.want || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %d, billing-svc got %+v; want %d and %+v", c.name, code, got, c.want, want)
		}
	}
}

// Who opens the history of somebody else stands in the log, with whose it is and when, and nothing
// of what is in it. A call that is refused opens nothing.
func TestWhoOpensAHistoryIsWrittenDown(t *testing.T) {
	const admin, id = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"available":"123456789","lines":[]}`)
	}))
	defer billing.Close()
	for role, want := range map[string]int{"ADMIN": 1, "CUSTOMER": 0} {
		var log strings.Builder
		jwt := anyJWT{claims: auth.Claims{Roles: []string{role}, PrimaryEmail: "she@example.org"}}
		jwt.claims.Subject = admin
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Logger: slog.New(slog.NewTextHandler(&log, nil)), Clients: &clients.Set{
			IdentityRaw: actsKept(t),
			BillingRaw:  clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()},
		}})(r)
		send(r, "GET", "/api/v1/admin/credit/accounts/"+id+"/balance", "a login", "")
		text := log.String()
		if strings.Count(text, "by="+admin+" workspace_id="+id) != want || strings.Contains(text, "she@") || strings.Contains(text, "123456789") {
			t.Errorf("%s: the log says %q", role, text)
		}
	}
}

// An owner reads his own earnings: whom they are of comes from the login, whatever he asks for.
func TestAnOwnerReadsHisOwnEarnings(t *testing.T) {
	const owner, other = "44444444-4444-4444-4444-444444444444", "55555555-5555-5555-5555-555555555555"
	var got []string
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"payable":{"builds":2,"amount":"12.75"}}`)
	}))
	defer billing.Close()
	jwt := anyJWT{}
	jwt.claims.Subject = owner
	router := func(fwd clients.IdentityRawForwarder) http.Handler {
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{BillingRaw: fwd}})(r)
		return r
	}
	r := router(clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()})
	for _, c := range []struct {
		method, path, login string
		want                int
		to                  string
	}{
		{"GET", "/earnings", "a login", 200, "GET /v1/earnings/" + owner},
		{"GET", "/earnings/builds?state=paid&before=x", "a login", 200, "GET /v1/earnings/" + owner + "/builds?before=x&state=paid"},
		{"GET", "/earnings/builds?owner=" + other, "a login", 200, "GET /v1/earnings/" + owner + "/builds?owner=" + other},
		{"GET", "/earnings/" + other, "a login", 404, ""},
		{"POST", "/earnings/stop", "a login", 404, ""},
		{"GET", "/earnings", "", 401, ""},
		{"GET", "/earnings/builds", "", 401, ""},
	} {
		got = nil
		code := send(r, c.method, "/api/v1/provide"+c.path, c.login, "")
		var want []string
		if c.to != "" {
			want = []string{c.to + " Bearer s3cret"}
		}
		if code != c.want || !reflect.DeepEqual(got, want) {
			t.Errorf("%s %s: %d, billing-svc got %q; want %d and %q", c.method, c.path, code, got, c.want, want)
		}
	}
	if code := send(router(clients.IdentityRawForwarder{}), "GET", "/api/v1/provide/earnings", "a login", ""); code != 503 {
		t.Errorf("without billing-svc: %d", code)
	}
}
