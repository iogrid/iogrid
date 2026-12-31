package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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
	const again = "33333333-3333-4333-8333-333333333333"
	var calls []string
	providersSays, workloadsSays := http.StatusNoContent, http.StatusNoContent
	stub := func(name string, says *int) clients.IdentityRawForwarder {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				By        string   `json:"by"`
				Terms     string   `json:"terms_version"`
				Platforms []string `json:"platforms"`
				Version   string   `json:"version"`
				Always    bool     `json:"always"`
				On        *bool    `json:"on"`
				Yes       *bool    `json:"yes"`
				SameAs    string   `json:"same_as"`
			}
			_ = json.Unmarshal(raw, &body)
			words := append([]string{name, r.Method, strings.TrimPrefix(r.URL.Path, "/internal/v1/providers/"+mac), body.By, body.Terms, body.Version, body.SameAs}, body.Platforms...)
			if body.Always {
				words = append(words, "always")
			}
			if body.On != nil {
				words = append(words, strconv.FormatBool(*body.On))
			}
			if body.Yes != nil {
				words = append(words, strconv.FormatBool(*body.Yes))
			}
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
	agrees := "providers POST /internal/v1/owners/" + owner + "/terms 2026-12-28"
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
		{"a yes to the terms", "POST", "/api/v1/provide/terms", "x", `{"version":"2026-12-28","yes":true}`, 204, 204, 204, []string{agrees + " true"}},
		{"a no", "POST", "/api/v1/provide/terms", "x", `{"version":"2026-12-28","yes":false}`, 204, 204, 204, []string{agrees + " false"}},
		{"neither", "POST", "/api/v1/provide/terms", "x", `{"version":"2026-12-28"}`, 400, 204, 400, []string{agrees}},
		{"a yes for somebody else", "POST", "/api/v1/provide/terms", "x", `{"version":"2026-12-28","yes":true,"by":"x"}`, 204, 204, 400, nil},
		{"nobody agrees", "POST", "/api/v1/provide/terms", "", `{"version":"2026-12-28","yes":true}`, 204, 204, 401, nil},
		{"it cannot be kept", "POST", "/api/v1/provide/terms", "x", `{"version":"2026-12-28","yes":true}`, 503, 204, 503, []string{agrees + " true"}},
		{"he switches off", "POST", path + "/switch-off", "x", `{"platforms":["ios","android"]}`, 204, 204, 204, []string{off}},
		{"nobody switches off", "POST", path + "/switch-off", "", `{"platforms":["ios","android"]}`, 204, 204, 401, nil},
		{"he switches off one that is not his", "POST", path + "/switch-off", "x", `{"platforms":["ios","android"]}`, 204, 404, 404, []string{off}},
		{"he switches on", "POST", path + "/switch-on", "x", `{"platforms":["ios"]}`, 204, 204, 404, nil},
		{"he wants the new version", "POST", path + "/program", "x", `{"version":"0.1.8"}`, 204, 204, 204, []string{"providers POST /program " + owner + " 0.1.8"}},
		{"he wants each one", "POST", path + "/program", "x", `{"always":true}`, 204, 204, 204, []string{"providers POST /program " + owner + " always"}},
		{"he wants it for one that is not his", "POST", path + "/program", "x", `{"always":true}`, 404, 204, 404, []string{"providers POST /program " + owner + " always"}},
		{"he orders it for all", "POST", path + "/program", "x", `{"version":"0.1.8","share":100}`, 204, 204, 400, nil},
		{"nobody wants it", "POST", path + "/program", "", `{"always":true}`, 204, 204, 401, nil},
		{"he pauses it", "POST", path + "/pause", "x", `{"on":true}`, 204, 204, 204, []string{"providers POST /pause " + owner + " true"}},
		{"it goes on", "POST", path + "/pause", "x", `{"on":false}`, 204, 204, 204, []string{"providers POST /pause " + owner + " false"}},
		{"he pauses one that is not his", "POST", path + "/pause", "x", `{"on":true}`, 404, 204, 404, []string{"providers POST /pause " + owner + " true"}},
		{"nobody pauses it", "POST", path + "/pause", "", `{"on":true}`, 204, 204, 401, nil},
		{"on or off?", "POST", path + "/pause", "x", `{}`, 204, 204, 400, nil},
		{"he pauses it for somebody", "POST", path + "/pause", "x", `{"on":true,"by":"x"}`, 204, 204, 400, nil},
		{"he removes it", "DELETE", path, "x", "", 204, 204, 204, []string{removes, "workloads POST /release"}},
		{"nobody removes it", "DELETE", path, "", "", 204, 204, 401, nil},
		{"it is another one, set up again", "DELETE", path + "?same_as=" + again, "x", "", 204, 204, 204, []string{removes + " " + again, "workloads POST /release"}},
		{"it is one that is no id", "DELETE", path + "?same_as=x", "x", "", 204, 204, 400, nil},
		{"it is nobody", "DELETE", path + "?same_as=", "x", "", 204, 204, 400, nil},
		{"it has been heard since", "DELETE", path + "?same_as=" + again, "x", "", 409, 204, 409, []string{removes + " " + again}},
		{"they are two", "POST", path + "/other-computer", "x", "", 204, 204, 204, []string{"providers POST /other-computer " + owner}},
		{"nobody says they are two", "POST", path + "/other-computer", "", "", 204, 204, 401, nil},
		{"they are two, and not his", "POST", path + "/other-computer", "x", "", 404, 204, 404, []string{"providers POST /other-computer " + owner}},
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

// Which version runs where is for administrators alone, and what one orders carries his name.
// An administrator takes a machine out for its owner, whoever that is.
func TestAnAdministratorRemovesAMachine(t *testing.T) {
	const mac, owner = "0b1f6a52-3c1e-4d7f-9a68-2f5c1d3e4a5b", "7a0b1c2d-3e4f-4a5b-8c6d-7e8f9a0b1c2d"
	const path = "/api/v1/admin/providers/" + mac + "/removal"
	for _, c := range []struct {
		name, path, role string
		known, removal   int
		want             int
		calls            string
	}{
		// The first look, and one after an act that worked, are for the log.
		{"it is gone", path, "ADMIN", 200, 204, 204, "GET build-trust, GET build-trust, POST removal by " + owner + ", POST release, GET build-trust"},
		{"nobody has such a machine", path, "ADMIN", 404, 204, 404, "GET build-trust, GET build-trust"},
		{"it cannot be removed now", path, "ADMIN", 200, 503, 503, "GET build-trust, GET build-trust, POST removal by " + owner},
		{"a customer", path, "CUSTOMER", 200, 204, 403, ""},
		{"no number", "/api/v1/admin/providers/x/removal", "ADMIN", 200, 204, 400, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls []string
			acts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer s3cret" {
					t.Errorf("%s without the service token", r.URL.Path)
				}
				what, mine := strings.CutPrefix(r.URL.Path, "/internal/v1/providers/"+mac+"/")
				if !mine {
					if r.URL.Path == "/internal/v1/acts" {
						acts++
						w.WriteHeader(http.StatusCreated)
						_, _ = w.Write([]byte(`{"id":7}`))
					} else {
						w.WriteHeader(http.StatusNoContent)
					}
					return
				}
				var in struct{ By string }
				_ = json.NewDecoder(r.Body).Decode(&in)
				call := r.Method + " " + what
				if in.By != "" {
					call += " by " + in.By
				}
				calls = append(calls, call)
				switch what {
				case "build-trust":
					w.WriteHeader(c.known)
					_, _ = w.Write([]byte(`{"owner_user_id":"` + owner + `"}`))
				case "removal":
					w.WriteHeader(c.removal)
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer srv.Close()
			to := clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()}
			jwt := anyJWT{}
			jwt.claims = auth.Claims{Roles: []string{c.role}}
			jwt.claims.Subject = "11111111-1111-4111-8111-111111111111"
			r := chi.NewRouter()
			Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{ProvidersRaw: to, WorkloadsRaw: to, IdentityRaw: to}})(r)
			req := httptest.NewRequest(http.MethodPost, c.path, nil)
			req.Header.Set("Authorization", "Bearer x")
			got := httptest.NewRecorder()
			r.ServeHTTP(got, req)
			if got.Code != c.want || strings.Join(calls, ", ") != c.calls {
				t.Errorf("%d after [%s], want %d after [%s]", got.Code, strings.Join(calls, ", "), c.want, c.calls)
			}
			if (acts == 1) != (len(calls) > 0) {
				t.Errorf("written down %d times", acts)
			}
		})
	}
}

func TestAdminPrograms(t *testing.T) {
	const admin = "11111111-1111-4111-8111-111111111111"
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(r.Method + " " + r.URL.Path + " " + string(raw))
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusConflict)
		}
		_, _ = w.Write([]byte(`{"error":"why"}`))
	}))
	defer srv.Close()
	jwt := anyJWT{}
	jwt.claims.Subject = admin
	serve := func(role, method, path, body string) int {
		jwt.claims.Roles = []string{role}
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: &clients.Set{
			IdentityRaw:  actsKept(t),
			ProvidersRaw: clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()},
		}})(r)
		got = ""
		return send(r, method, path, "x", body)
	}
	for _, c := range []struct {
		role, method, path, body string
		want                     int
		sent                     string
	}{
		{"ADMIN", "GET", "/api/v1/admin/programs", "", 200, "GET /internal/v1/programs"},
		{"ADMIN", "POST", "/api/v1/admin/programs/orders", `{"version":"0.1.8","by":"somebody else"}`, 409,
			`POST /internal/v1/programs/orders {"by":"` + admin + `","version":"0.1.8"}`},
		{"ADMIN", "POST", "/api/v1/admin/programs/orders", `null`, 400, ""},
		{"CUSTOMER", "GET", "/api/v1/admin/programs", "", 403, ""},
		{"CUSTOMER", "POST", "/api/v1/admin/programs/orders", `{"version":"0.1.8"}`, 403, ""},
	} {
		if code := serve(c.role, c.method, c.path, c.body); code != c.want || got != c.sent {
			t.Errorf("%s %s %s %s: %d with %q, want %d with %q", c.role, c.method, c.path, c.body, code, got, c.want, c.sent)
		}
	}
}
