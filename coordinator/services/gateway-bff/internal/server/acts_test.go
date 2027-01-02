package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// keepAct answers like the log of acts in identity-svc.
func keepAct(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/end") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusCreated)
	_, _ = io.WriteString(w, `{"id":7}`)
}

// actsKept is an identity-svc that takes every act.
func actsKept(t *testing.T) clients.IdentityRawForwarder {
	srv := httptest.NewServer(http.HandlerFunc(keepAct))
	t.Cleanup(srv.Close)
	return clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()}
}

// What an administrator does is written down before it happens, or it does not happen.
func TestActs(t *testing.T) {
	const person = "44444444-4444-4444-4444-444444444444"
	const other = "55555555-5555-5555-5555-555555555555"
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	var seen []string
	full, says := false, http.StatusOK
	service := func(name string) clients.IdentityRawForwarder {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			line := strings.TrimSpace(name + " " + r.Method + " " + r.URL.RequestURI() + " " + string(body))
			switch {
			case strings.HasSuffix(r.URL.Path, "/gone"):
				_, _ = io.WriteString(w, `{"gone":false}`)
				return
			case strings.HasPrefix(r.URL.Path, "/internal/v1/acts") && r.Method == http.MethodPost && full:
				w.WriteHeader(http.StatusInternalServerError)
				return
			case strings.HasPrefix(r.URL.Path, "/internal/v1/acts") && r.Method == http.MethodPost:
				keepAct(w, r)
			default:
				w.WriteHeader(says)
				_, _ = io.WriteString(w, `{}`)
			}
			seen = append(seen, line)
		}))
		t.Cleanup(srv.Close)
		return clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()}
	}
	t.Setenv("VPN_SVC_URL", service("vpn").BaseURL)
	r := chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: noJWT{}, Clients: &clients.Set{
		ProvidersRaw: service("providers"), IdentityRaw: service("identity"), BillingRaw: service("billing"), WorkloadsRaw: service("workloads"),
		ProgramsRaw: service("programs"),
	}})(r)
	call := func(role, method, path, body string, want int, lines ...string) {
		t.Helper()
		seen = nil
		req := httptest.NewRequest(method, "/api/v1/admin"+path, strings.NewReader(body))
		if role != "" {
			req.Header.Set("Authorization", "Bearer s3cret")
			req.Header.Set(auth.ServiceUserIDHeader, person)
			req.Header.Set(auth.ServiceUserRolesHeader, role)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || !slices.Equal(seen, lines) {
			t.Errorf("%s %s: %d %s, want %d\n got %s\nwant %s", method, path, w.Code, w.Body, want, strings.Join(seen, "\n     "), strings.Join(lines, "\n     "))
		}
	}
	act := func(act string, said map[string]any) string {
		raw, _ := json.Marshal(map[string]any{"by": person, "act": act, "said": said})
		return "identity POST /internal/v1/acts " + string(raw)
	}
	end := func(status int) string {
		return fmt.Sprintf(`identity POST /internal/v1/acts/7/end {"status":%d}`, status)
	}
	none := map[string]any{}

	// An act: the log, the act, how it ended.
	grant := `{"id":"g1","workspace_id":"` + other + `","amount":"5","reason":"a gift"}`
	said := map[string]any{"id": "g1", "workspace_id": other, "amount": "5", "reason": "(not kept)"}
	sent := "billing POST /v1/credit/grants " + strings.TrimSuffix(grant, "}") + `,"by":"` + person + `"}`
	stands := "billing GET /v1/credit/accounts/" + other + "/balance"
	call("ADMIN", "POST", "/credit/grants", grant, 200, stands, act("POST /credit/grants", said), sent, end(200))
	says = http.StatusConflict
	call("ADMIN", "POST", "/credit/grants", grant, 409, stands, act("POST /credit/grants", said), sent, end(409))
	says = http.StatusOK

	// Nobody else gets as far as the log.
	call("", "POST", "/credit/grants", grant, 401)
	call("CUSTOMER", "POST", "/credit/grants", grant, 403)

	// No address of a person gets into it.
	call("ADMIN", "POST", "/people/find", `{"mail":"ann@example.org"}`, 200,
		act("POST /people/find", map[string]any{"mail": "(not kept)"}),
		`identity POST /internal/v1/people/find {"mail":"ann@example.org","by":"`+person+`"}`, end(200))

	// Nor does a sentence, or what stands in the place of an id.
	call("ADMIN", "POST", "/credit/grants", `{"id":"for ann@example.org","amount":"5"}`, 400)
	call("ADMIN", "POST", "/credit/grants", `{"workspace_id":"{`+other+`}","amount":"5"}`, 400)
	call("ADMIN", "POST", "/credit/holds/ann@example.org/refund", `{}`, 400)

	// An id has one name in the log, however it is written, so a look at another person is another look.
	for _, id := range []string{"66666666-6666-4666-8666-666666666666", "77777777-7777-4777-8777-777777777777"} {
		call("ADMIN", "GET", "/providers/%7B"+id+"%7D/build-trust", "", 200, act("GET /providers/"+id+"/build-trust", none),
			"providers GET /internal/v1/providers/"+id+"/build-trust", end(200))
		call("ADMIN", "GET", "/providers/"+id+"/build-trust", "", 200, "providers GET /internal/v1/providers/"+id+"/build-trust")
	}

	// The log and whoever does it read the same, or it is refused.
	for _, two := range []string{`{"amount":"1","Amount":"1000"}`, `{"AMOUNT":"1000"}`, `{"amount":"1"} {"amount":"1000"}`, `{"amount":"1"}x`, `{"amount":"1000","amount":null}`, `{"amount":"1","amount":"1000"}`, `{"amount":null}`, `{"amount":{"a":1}}`, `{"amount":"1"`, `null`, `["amount"]`, `{"tran\u017faction":"x"}`} {
		call("ADMIN", "POST", "/credit/grants", two, 400)
	}
	call("ADMIN", "POST", "/no/such/call", `{}`, 404)

	// The list of all computers is asked with POST, and is a look.
	list := `providers POST /iogrid.providers.v1.ProviderRegistrationService/ListProviders {"page":{"pageSize":200}}`
	call("ADMIN", "POST", "/providers/list", `{"page":{"pageSize":200}}`, 200, act("POST /providers/list", none), list, end(200))
	call("ADMIN", "POST", "/providers/list", `{"page":{"pageSize":200}}`, 200, list)
	call("CUSTOMER", "POST", "/providers/list", `{}`, 403)
	call("", "POST", "/providers/list", `{}`, 401)

	// A look at sums is not in it. One at a person is, once: the page asks again and again.
	call("ADMIN", "GET", "/alarms", "", 200, "billing GET /v1/alarms")
	for path, asks := range map[string]string{"/network": "vpn GET /v1/vpn/operator/network", "/credit": "billing GET /v1/credit",
		"/credit/money": "billing GET /v1/credit/money", "/credit/receipts": "billing GET /v1/credit/receipts", "/programs": "providers GET /internal/v1/programs"} {
		call("ADMIN", "GET", path, "", 200, act("GET "+path, none), asks, end(200))
		call("ADMIN", "GET", path, "", 200, asks)
	}
	call("ADMIN", "GET", "/network/traffic?days=7", "", 200, "vpn GET /v1/vpn/operator/traffic?days=7")
	history := "billing GET /v1/credit/accounts/" + other + "/balance"
	call("ADMIN", "GET", "/credit/accounts/"+other+"/balance", "", 200, act("GET /credit/accounts/"+other+"/balance", none), history, end(200))
	call("ADMIN", "GET", "/credit/accounts/"+other+"/balance", "", 200, history)
	where := "vpn GET /v1/vpn/operator/connections?customer=" + other
	call("ADMIN", "GET", "/network/connections?customer="+other, "", 200, act("GET /network/connections customer="+other, none), where, end(200))
	call("ADMIN", "GET", "/network/connections?open=yes", "", 200, act("GET /network/connections", none), "vpn GET /v1/vpn/operator/connections?open=yes", end(200))
	call("ADMIN", "GET", "/acts?before=9", "", 200, act("GET /acts", none), "identity GET /internal/v1/acts?before=9", end(200))
	call("ADMIN", "GET", "/people/accounts", "", 200, act("GET /people/accounts", none), "identity GET /internal/v1/people/accounts", end(200))
	call("CUSTOMER", "GET", "/people/accounts", "", 403)
	call("ADMIN", "GET", "/work/offers", "", 200, act("GET /work/offers", none), "workloads GET /internal/v1/operator/offers", end(200))
	call("ADMIN", "GET", "/work/days?days=7", "", 200, "workloads GET /internal/v1/operator/days?days=7")
	call("ADMIN", "GET", "/network/health", "", 200, "vpn GET /v1/vpn/operator/health")
	// An address can be the home of somebody.
	call("ADMIN", "GET", "/network/used-up", "", 200, act("GET /network/used-up", none), "vpn GET /v1/vpn/operator/used-up", end(200))
	call("CUSTOMER", "GET", "/network/used-up", "", 403)
	stop := `{"network":"203.0.113.7","stopped":true,"for":"week","why":"many_new"}`
	call("ADMIN", "PUT", "/network/stops", stop, 200, act("PUT /network/stops", map[string]any{"network": "(not kept)", "stopped": true, "for": "week", "why": "many_new"}),
		"vpn PUT /v1/vpn/operator/network-stops "+stop, end(200))
	call("CUSTOMER", "PUT", "/network/stops", stop, 403)
	call("ADMIN", "GET", "/work/health", "", 200, "workloads GET /internal/v1/operator/health")
	call("ADMIN", "GET", "/ai/health", "", 200, "programs GET /internal/v1/ai/health")
	call("CUSTOMER", "GET", "/ai/health", "", 403)
	call("ADMIN", "GET", "/work/orders?machine="+other, "", 200, act("GET /work/orders machine="+other, none), "workloads GET /internal/v1/operator/orders?machine="+other, end(200))
	call("CUSTOMER", "GET", "/work/orders", "", 403)
	call("CUSTOMER", "GET", "/network", "", 403)
	call("CUSTOMER", "GET", "/acts", "", 403)

	// The log cannot be written: nothing happens, and nobody is looked at.
	full = true
	call("ADMIN", "POST", "/credit/grants", grant, 503, stands)
	call("ADMIN", "GET", "/credit/accounts/"+person+"/balance", "", 503)
	call("ADMIN", "GET", "/alarms", "", 200, "billing GET /v1/alarms")
}
