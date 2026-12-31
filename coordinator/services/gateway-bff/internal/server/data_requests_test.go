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

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// What an administrator does about a request of somebody to see or to erase their data. The register is of identity-svc,
// so what is looked at here is who is asked for what, what is refused before that, and what the log gets.
func TestDataRequests(t *testing.T) {
	const (
		admin, zoe = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
		see, erase = "33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"
		ended      = "55555555-5555-4555-8555-555555555555"
		of         = "/people/" + zoe + "/requests"
		knownBy    = `{"user_id":"` + zoe + `","workspace_ids":["66666666-6666-4666-8666-666666666666"],"mails":["zoe@example.org"]}`
	)
	var seen, acts []string
	var open, away, state string
	service := func(name string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			path := strings.TrimPrefix(r.URL.Path, "/internal/v1")
			one := func(id, wants, state, end string) {
				_, _ = io.WriteString(w, `{"id":"`+id+`","user":"`+zoe+`","mail":"zoe@example.org","wants":"`+wants+`","state":"`+state+`","ended_at":`+end+`,"files":0,"person":`+knownBy+`}`)
			}
			switch {
			case strings.HasPrefix(path, "/acts"):
				acts = append(acts, string(body))
				keepAct(w, r)
				return
			case strings.HasSuffix(path, "/gone"):
				_, _ = io.WriteString(w, `{"gone":false}`)
				return
			case r.Method == http.MethodGet && path == "/requests/"+see:
				one(see, "see", "open", "null")
				return
			case r.Method == http.MethodGet && path == "/requests/"+erase:
				one(erase, "erase", state, "null")
				return
			case r.Method == http.MethodGet && path == "/requests/"+ended:
				one(ended, "see", "answered", `"2026-12-30T08:00:00Z"`)
				return
			}
			seen = append(seen, strings.TrimSpace(name+" "+r.Method+" "+path+" "+string(body)))
			switch {
			case name == away:
				w.WriteHeader(http.StatusBadGateway)
			case path == "/people/kept":
				if string(body) != knownBy {
					t.Errorf("%s is asked about %s", name, body)
				}
				_, _ = io.WriteString(w, `{"tables":[{"name":"of_`+name+`","what":"What it is","rows":[{"a":1}],"of":1}],"not":["`+name+` does not show this."]}`)
			case path == "/v1/accounts/open":
				_, _ = io.WriteString(w, open)
			case strings.HasSuffix(path, "/leaving") && r.Method == http.MethodGet:
				_, _ = io.WriteString(w, `{"leaving":null,"workspaces":[]}`)
			case strings.HasSuffix(path, "/leaving"):
				state = "set"
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"ends_at":"2027-01-07T08:00:00Z","mailed":true}`)
			case strings.HasSuffix(path, "/keep") && state != "set":
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"code":"not_set","message":"it is not set"}`)
			case strings.HasSuffix(path, "/keep"):
				state = "open"
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(path, "/requests") && r.Method == http.MethodPost:
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"id":"`+see+`"}`)
			case strings.HasSuffix(path, "/end"), strings.HasSuffix(path, "/file"):
				w.WriteHeader(http.StatusNoContent)
			default:
				_, _ = io.WriteString(w, `{"open":0,"requests":[]}`)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	to := func(name string) clients.IdentityRawForwarder {
		srv := service(name)
		return clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()}
	}
	set := &clients.Set{ProvidersRaw: to("providers"), IdentityRaw: to("identity"), BillingRaw: to("billing"),
		WorkloadsRaw: to("workloads"), BuildsRaw: to("builds"), ProgramsRaw: to("programs")}
	t.Setenv("VPN_SVC_URL", service("vpn").URL)
	telemetry := service("telemetry").URL
	jwt := anyJWT{}
	jwt.claims.Subject = admin
	buildsOff := false
	call := func(when, role, method, path, body string, want int, has string, lines ...string) string {
		t.Helper()
		seen, acts = nil, nil
		jwt.claims.Roles = []string{role}
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret", BuildsOff: buildsOff}, Verifier: jwt, Clients: set, TelemetrySvcURL: telemetry})(r)
		req := httptest.NewRequest(method, "/api/v1/admin"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer x")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || !strings.Contains(w.Body.String(), has) || !slices.Equal(seen, lines) {
			t.Errorf("%s: %d %s, want %d with %s\n got %s\nwant %s", when, w.Code, w.Body, want, has, strings.Join(seen, "\n     "), strings.Join(lines, "\n     "))
		}
		return w.Body.String()
	}
	logged := func(when string, has ...string) {
		t.Helper()
		all := strings.Join(acts, "\n")
		for _, part := range has {
			if !strings.Contains(all, part) {
				t.Errorf("%s: the log has no %s:\n%s", when, part, all)
			}
		}
		if strings.Contains(all, "wrote to us") || strings.Contains(all, "zoe@") {
			t.Errorf("%s: the log has words of the person:\n%s", when, all)
		}
	}

	const came = `{"kind":"see","arrived":"2026-12-29","reason":"She wrote to us."}`
	call("a provider", "PROVIDER", "POST", of, came, 403, "")
	call("the register", "ADMIN", "GET", "/requests", "", 200, `"requests"`, "identity GET /requests")
	call("no person", "ADMIN", "GET", "/people/x/requests", "", 400, "")
	call("of one person", "ADMIN", "GET", of, "", 200, `"open":0`, "identity GET "+of)
	logged("a look at a person", `GET `+of, admin)
	call("says who he is", "ADMIN", "POST", of, `{"kind":"see","arrived":"2026-12-29","reason":"x","by":"another"}`, 400, "", "identity GET "+of)
	call("it came", "ADMIN", "POST", of, came, 201, see, "identity GET "+of,
		`identity POST `+of+` {"arrived":"2026-12-29","by":"`+admin+`","note":"She wrote to us.","wants":"see"}`, "identity GET "+of)
	logged("it came", `"before":{"open":0}`, `"after":{"open":0}`, `"kind":"see"`, `"arrived":"2026-12-29"`)

	ask := func(names ...string) (lines []string) {
		for _, name := range names {
			lines = append(lines, name+" POST /people/kept "+knownBy)
		}
		return lines
	}
	made := `identity POST /requests/` + see + `/file {"by":"` + admin + `"}`
	said := call("the file", "ADMIN", "POST", of+"/"+see+"/file", `{}`, 200, `"rows":[{"a":1}]`,
		append(ask("identity", "billing", "workloads", "providers", "builds", "vpn", "telemetry"), made)...)
	var file struct {
		Person string
		Parts  []struct{ From, Name string }
		Not    []string
	}
	if err := json.Unmarshal([]byte(said), &file); err != nil || file.Person != zoe || len(file.Parts) != 7 || len(file.Not) != 9 ||
		file.Parts[1].From != "billing-svc" || file.Parts[1].Name != "of_billing" {
		t.Errorf("the file: %v %+v", err, file)
	}
	logged("the file", of+"/"+see+"/file", `"before":{"files":0}`)
	buildsOff = true
	call("without build-gateway", "ADMIN", "POST", of+"/"+see+"/file", `{}`, 200, "of_programs",
		append(ask("identity", "billing", "workloads", "providers", "vpn", "programs", "telemetry"), made)...)
	buildsOff = false
	away = "vpn"
	call("one does not answer", "ADMIN", "POST", of+"/"+see+"/file", `{}`, 503, "",
		ask("identity", "billing", "workloads", "providers", "builds", "vpn")...)
	away = ""
	call("another person", "ADMIN", "POST", "/people/"+admin+"/requests/"+see+"/file", `{}`, 404, "not_found")
	call("it has ended", "ADMIN", "POST", of+"/"+ended+"/file", `{}`, 409, "has_ended")

	call("its end", "ADMIN", "POST", of+"/"+see+"/end", `{"how":"answered","reason":"She wrote to us that she has it."}`, 204, "",
		`identity POST /requests/`+see+`/end {"by":"`+admin+`","how":"answered","note":"She wrote to us that she has it."}`)
	logged("its end", `"how":"answered"`, `"state":"open"`)

	look := []string{"identity GET /users/" + zoe + "/leaving", `billing POST /v1/accounts/open {"user_id":"` + zoe + `","workspace_ids":[]}`}
	state, open = "open", `{"orders":0,"balance":"40","earned":"2"}`
	call("not asked for", "ADMIN", "POST", of+"/"+see+"/erase", `{"gives_up":"0"}`, 409, "not_asked")
	call("no number", "ADMIN", "POST", of+"/"+erase+"/erase", `{"gives_up":"all"}`, 400, "")
	call("a balance", "ADMIN", "POST", of+"/"+erase+"/erase", `{"gives_up":"41"}`, 409, `"balance":"42"`, look...)
	open = `{"orders":1,"balance":"0","earned":"0"}`
	call("something runs", "ADMIN", "POST", of+"/"+erase+"/erase", `{}`, 409, `"orders"`, look...)
	open = `{"orders":0,"balance":"40","earned":"2"}`
	call("the balance is given up", "ADMIN", "POST", of+"/"+erase+"/erase", `{"gives_up":"42"}`, 201, `"ends_at":"2027-01-07T08:00:00Z","mailed":true`,
		append(look, "identity POST /users/"+zoe+`/leaving {"by":"`+admin+`","gives_up":42}`)...)
	logged("the balance is given up", `"before":{"state":"open"}`, `"after":{"state":"set"}`, `"gives_up":"42"`)
	call("twice", "ADMIN", "POST", of+"/"+erase+"/erase", `{}`, 409, "is_set")
	keep := `identity POST /requests/` + erase + `/keep {"by":"` + admin + `"}`
	call("a provider keeps it", "PROVIDER", "POST", of+"/"+erase+"/keep", `{}`, 403, "")
	call("it is taken back", "ADMIN", "POST", of+"/"+erase+"/keep", `{}`, 204, "", keep)
	logged("it is taken back", "POST "+of+"/"+erase+"/keep", admin, `"before":{"state":"set"}`, `"after":{"state":"open"}`)
	call("nothing to take back", "ADMIN", "POST", of+"/"+erase+"/keep", `{}`, 409, "not_set", keep)
	call("of another person", "ADMIN", "POST", "/people/"+admin+"/requests/"+erase+"/keep", `{}`, 404, "not_found")
}
