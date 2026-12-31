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

// Only an administrator changes whether a Mac is trusted, and the change carries
// who did it from his login, not from what he sent.
func TestBuildTrust(t *testing.T) {
	const admin, mac = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	type seen struct {
		method, path, auth string
		body               map[string]any
	}
	var got []seen
	providers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := seen{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &s.body)
		got = append(got, s)
		w.WriteHeader(http.StatusConflict) // passed on as it is
	}))
	defer providers.Close()

	path := "/api/v1/admin/providers/" + mac + "/build-trust"
	const mark = `{"trusted":true,"reason":"agreed"}`
	const at = "2026-12-30T08:00:00.123456Z"
	for _, c := range []struct {
		name, method, path, body string
		roles                    []string
		want, calls              int
	}{
		{"a user", http.MethodPut, path, mark, nil, http.StatusForbidden, 0},
		{"a provider", http.MethodPut, path, mark, []string{"PROVIDER"}, http.StatusForbidden, 0},
		{"no reason", http.MethodPut, path, `{"trusted":true}`, []string{"ADMIN"}, http.StatusBadRequest, 0},
		{"no value", http.MethodPut, path, `{"reason":"x"}`, []string{"ADMIN"}, http.StatusBadRequest, 0},
		{"says who he is", http.MethodPut, path, `{"trusted":true,"reason":"x","by":"somebody else"}`, []string{"ADMIN"}, http.StatusBadRequest, 0},
		{"no id", http.MethodPut, "/api/v1/admin/providers/x/build-trust", mark, []string{"ADMIN"}, http.StatusBadRequest, 0},
		{"an administrator", http.MethodPut, path, mark, []string{"ADMIN"}, http.StatusConflict, 1},
		{"with what he has looked at", http.MethodPut, path, `{"trusted":true,"reason":"agreed","looked_at":"` + at + `"}`, []string{"ADMIN"}, http.StatusConflict, 1},
		{"an administrator reads", http.MethodGet, path, "", []string{"ADMIN"}, http.StatusConflict, 1},
	} {
		got = nil
		jwt := anyJWT{}
		jwt.claims = auth.Claims{Roles: c.roles}
		jwt.claims.Subject = admin
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{
			IdentityRaw:  actsKept(t),
			ProvidersRaw: clients.IdentityRawForwarder{BaseURL: providers.URL, ServiceToken: "s3cret", HTTPClient: providers.Client()},
		}})(r)
		code := send(r, c.method, c.path, "a login", c.body)
		// The log reads how it stands before the act: that is no change.
		got = slices.DeleteFunc(got, func(s seen) bool { return s.method != c.method })
		if code != c.want || len(got) != c.calls {
			t.Errorf("%s: %d with %d calls, want %d with %d", c.name, code, len(got), c.want, c.calls)
			continue
		}
		if c.calls == 0 {
			continue
		}
		if g := got[0]; g.method != c.method || g.path != "/internal/v1/providers/"+mac+"/build-trust" || g.auth != "Bearer s3cret" {
			t.Errorf("%s: providers-svc got %+v", c.name, g)
		}
		if looked, says := got[0].body["looked_at"]; says != strings.Contains(c.body, at) || says && looked != at {
			t.Errorf("%s: providers-svc hears that he has looked at %v", c.name, looked)
		}
		if c.method == http.MethodPut && (got[0].body["trusted"] != true || got[0].body["by"] != admin || got[0].body["reason"] != "agreed") {
			t.Errorf("%s: providers-svc got %+v", c.name, got[0].body)
		}
	}
}
