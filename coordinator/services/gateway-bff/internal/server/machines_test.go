package server

import (
	"encoding/json"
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

// What an owner does with his machine carries who he is from his login. That the machine is his,
// providers-svc checks; here is what becomes of each of its answers.
func TestOwnMachine(t *testing.T) {
	const owner, mac = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	var calls []string
	providersSays, workloadsSays := http.StatusNoContent, http.StatusNoContent
	stub := func(name string, says *int) clients.IdentityRawForwarder {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				By        string   `json:"by"`
				Terms     string   `json:"terms_version"`
				Platforms []string `json:"platforms"`
			}
			_ = json.Unmarshal(raw, &body)
			words := append([]string{name, r.Method, strings.TrimPrefix(r.URL.Path, "/internal/v1/providers/"+mac), body.By, body.Terms}, body.Platforms...)
			calls = append(calls, strings.Join(slices.DeleteFunc(words, func(s string) bool { return s == "" }), " "))
			if r.Header.Get("Authorization") != "Bearer s3cret" {
				t.Errorf("%s: without the service token", name)
			}
			w.WriteHeader(*says)
			if *says >= 400 {
				_, _ = w.Write([]byte(`{"error":"why"}`))
			}
		}))
		t.Cleanup(srv.Close)
		return clients.IdentityRawForwarder{BaseURL: srv.URL + "/", ServiceToken: "s3cret", HTTPClient: srv.Client()}
	}
	jwt := anyJWT{}
	jwt.claims = auth.Claims{Roles: []string{"CUSTOMER"}}
	jwt.claims.Subject = owner
	r := chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{
		ProvidersRaw: stub("providers", &providersSays), WorkloadsRaw: stub("workloads", &workloadsSays),
	}})(r)

	const path = "/api/v1/provide/machines/" + mac
	asks, removes := "providers POST /build-check "+owner+" 2026-12-26", "providers POST /removal "+owner
	off := "workloads POST /switch-off " + owner + " ios android"
	for _, c := range []struct {
		name, method, path, login, body string
		providers, workloads, want      int
		calls                           []string
	}{
		{"he asks", "POST", path + "/build-check", "x", `{"terms":"2026-12-26"}`, 204, 204, 204, []string{asks}},
		{"nobody asks", "POST", path + "/build-check", "", `{"terms":"2026-12-26"}`, 204, 204, 401, nil},
		{"he says who he is", "POST", path + "/build-check", "x", `{"terms":"2026-12-26","by":"somebody else"}`, 204, 204, 400, nil},
		{"without a body", "POST", path + "/build-check", "x", ``, 204, 204, 400, nil},
		{"it is not his", "POST", path + "/build-check", "x", `{"terms":"2026-12-26"}`, 404, 204, 404, []string{asks}},
		{"it takes no builds", "POST", path + "/build-check", "x", `{"terms":"2026-12-26"}`, 409, 204, 409, []string{asks}},
		{"he switches off", "POST", path + "/switch-off", "x", `{"platforms":["ios","android"]}`, 204, 204, 204, []string{off}},
		{"nobody switches off", "POST", path + "/switch-off", "", `{"platforms":["ios","android"]}`, 204, 204, 401, nil},
		{"he switches off one that is not his", "POST", path + "/switch-off", "x", `{"platforms":["ios","android"]}`, 204, 404, 404, []string{off}},
		{"he switches on", "POST", path + "/switch-on", "x", `{"platforms":["ios"]}`, 204, 204, 404, nil},
		{"he removes it", "DELETE", path, "x", "", 204, 204, 204, []string{removes, "workloads POST /release"}},
		{"nobody removes it", "DELETE", path, "", "", 204, 204, 401, nil},
		{"no id", "DELETE", "/api/v1/provide/machines/x", "x", "", 204, 204, 400, nil},
		{"he removes one that is not his", "DELETE", path, "x", "", 404, 204, 404, []string{removes}},
		{"providers-svc is in trouble", "DELETE", path, "x", "", 503, 204, 503, []string{removes}},
		// The machine is gone all the same, and its next poll ends what runs there.
		{"workloads-svc is in trouble", "DELETE", path, "x", "", 204, 503, 204, []string{removes, "workloads POST /release"}},
	} {
		calls, providersSays, workloadsSays = nil, c.providers, c.workloads
		if code := send(r, c.method, c.path, c.login, c.body); code != c.want || !slices.Equal(calls, c.calls) {
			t.Errorf("%s: %d with %q, want %d with %q", c.name, code, calls, c.want, c.calls)
		}
	}
}
