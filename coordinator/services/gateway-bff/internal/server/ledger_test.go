package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		c := call{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")}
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
		{"an id that is a path", "POST", "/credit/holds/%2e%2e/refund", `{"reason":"x"}`, administrator, 400, "", nil},

		{"grant", "POST", "/credit/grants", grant, administrator, 409, "/v1/credit/grants",
			map[string]any{"id": id, "workspace_id": id, "amount": "5", "reason": "trial", "by": admin}},
		{"refund", "POST", "/credit/holds/" + build + "/refund", `{"reason":"x"}`, administrator, 409, "/v1/credit/holds/" + build + "/refund",
			map[string]any{"reason": "x", "by": admin}},
		{"thaw", "POST", "/credit/accounts/" + id + "/freeze", `{"frozen":false,"reason":"x"}`, administrator, 409, "/v1/credit/accounts/" + id + "/freeze",
			map[string]any{"frozen": false, "reason": "x", "by": admin}},
		{"close an alarm", "POST", "/alarms/7/close", `{}`, administrator, 409, "/v1/alarms/7/close", map[string]any{"by": admin}},
		{"balances", "GET", "/credit", "", administrator, 409, "/v1/credit", nil},
		{"alarms", "GET", "/alarms", "", administrator, 409, "/v1/alarms", nil},
	} {
		got = nil
		jwt := anyJWT{}
		jwt.claims = auth.Claims{Roles: c.roles}
		jwt.claims.Subject = admin
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{
			BillingRaw: clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()},
		}})(r)
		code := send(r, c.method, "/api/v1/admin"+c.path, "a login", c.body)
		var want []call
		if c.to != "" {
			want = []call{{c.method, c.to, "Bearer s3cret", c.says}}
		}
		if code != c.want || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %d, billing-svc got %+v; want %d and %+v", c.name, code, got, c.want, want)
		}
	}
}
