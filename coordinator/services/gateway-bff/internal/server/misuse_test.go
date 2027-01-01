package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
)

// What an administrator does about a report of misuse: who is asked for what, what is refused before that, and what the
// log gets. The register itself is of identity-svc.
func TestMisuse(t *testing.T) {
	const (
		admin          = "11111111-1111-4111-8111-111111111111"
		report, ended  = "33333333-3333-4333-8333-333333333333", "55555555-5555-4555-8555-555555555555"
		mac, shared    = "77777777-7777-4777-8777-777777777777", "88888888-8888-4888-8888-888888888888"
		workspace      = "66666666-6666-4666-8666-666666666666"
		order, unknown = "44444444-4444-4444-8444-444444444444", "99999999-9999-4999-8999-999999999999"
		home           = "203.0.113.9"
	)
	happened := time.Now().UTC().Add(-26 * time.Hour).Truncate(time.Second)
	at := func(d time.Duration) string { return happened.Add(d).Format(time.RFC3339Nano) }
	var seen, acts []string
	var away, full string
	known := `null`
	held, about := false, `"address":"`+home+`","order":"`+order+`"`
	service := func(name string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			path := strings.TrimPrefix(r.URL.Path, "/internal/v1")
			switch {
			case strings.HasPrefix(path, "/acts"):
				acts = append(acts, string(body))
				keepAct(w, r)
				return
			case strings.HasSuffix(path, "/gone"):
				_, _ = io.WriteString(w, `{"gone":false}`)
				return
			case r.Method == http.MethodGet && path == "/misuse/"+report:
				_, _ = fmt.Fprintf(w, `{"id":%q,"happened_at":%q,%s,"mail":"zoe@example.org","says":"Zoe's words"}`, report, at(0), about)
				return
			case r.Method == http.MethodGet && path == "/misuse/"+ended:
				_, _ = fmt.Fprintf(w, `{"id":%q,"happened_at":%q,"ended_at":%q,"ended_how":"nothing"}`, ended, at(0), at(time.Hour))
				return
			case r.Method == http.MethodGet && strings.HasPrefix(path, "/v1/vpn/operator/stops/"):
				_, _ = fmt.Fprintf(w, `{"stopped":%t,"reason":"Zoe's reason"}`, held)
				return
			case strings.HasSuffix(path, "/build-trust"):
				_, _ = fmt.Fprintf(w, `{"held":%t}`, held)
				return
			case strings.HasSuffix(path, "/balance"):
				_, _ = io.WriteString(w, `{"available":"40"}`)
				return
			}
			if r.URL.RawQuery != "" {
				path += "?" + r.URL.RawQuery
			}
			seen = append(seen, strings.TrimSpace(name+" "+r.Method+" "+path+" "+string(body)))
			switch {
			case name == away:
				w.WriteHeader(http.StatusBadGateway)
			case path == "/addresses":
				_, _ = fmt.Fprintf(w, `{"computers":[{"provider_id":%q,"address":%q,"since":%q,"last_seen":%q,"removed":false},{"provider_id":%q,"address":%q,"until":%q,"last_seen":%q,"removed":true}]}`,
					mac, home, at(-30*time.Minute), at(9*time.Hour), shared, home, at(10*time.Minute), at(10*time.Minute))
			case strings.HasPrefix(path, "/v1/vpn/operator/connections"):
				_, _ = io.WriteString(w, `{"connections":[{"id":"c1"}],"more":`+fmt.Sprint(strings.Contains(path, full) && full != "")+`}`)
			case strings.HasPrefix(path, "/operator/orders"):
				if strings.Contains(path, "order=") {
					_, _ = io.WriteString(w, `{"orders":[{"id":"`+order+`"}],"more":false}`)
					return
				}
				_, _ = io.WriteString(w, `{"orders":[],"more":false,"connections_known_since":`+known+`}`)
			case strings.HasSuffix(path, unknown+"/stop"):
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"code":"not_found","message":"no such computer"}`)
			case strings.HasSuffix(path, "/stop"):
				held = true
				_, _ = io.WriteString(w, `{"stopped":true,"before":false}`)
			case path == "/misuse" && r.Method == http.MethodPost:
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"id":"`+report+`"}`)
			case r.Method == http.MethodGet:
				_, _ = io.WriteString(w, `{"reports":[]}`)
			case strings.HasPrefix(path, "/v1/vpn/operator/stops/"):
				held = true
				_, _ = io.WriteString(w, `{"stopped":true,"before":false}`)
			case strings.HasSuffix(path, "/freeze"):
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	to := func(name string) clients.IdentityRawForwarder {
		srv := service(name)
		return clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()}
	}
	set := &clients.Set{ProvidersRaw: to("providers"), IdentityRaw: to("identity"), BillingRaw: to("billing"), WorkloadsRaw: to("workloads")}
	t.Setenv("VPN_SVC_URL", service("vpn").URL)
	jwt := anyJWT{}
	jwt.claims.Subject = admin
	call := func(when, role, method, path, body string, want int, has string, lines ...string) string {
		t.Helper()
		seen, acts = nil, nil
		jwt.claims.Roles = []string{role}
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: set})(r)
		req := httptest.NewRequest(method, "/api/v1/admin/misuse"+path, strings.NewReader(body))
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
		for _, never := range []string{"zoe@", "Zoe", home} {
			if strings.Contains(all, never) {
				t.Errorf("%s: the log has %s:\n%s", when, never, all)
			}
		}
	}

	came := `{"arrived":"2026-12-31","happened":"` + at(0) + `","address":"` + home + `","port":443,"mail":"zoe@example.org","says":"Zoe was attacked."}`
	call("a provider", "PROVIDER", "GET", "", "", 403, "")
	call("the open ones", "ADMIN", "GET", "?open=yes", "", 200, `"reports"`, "identity GET /misuse?open=yes")
	call("it came", "ADMIN", "POST", "", came, 201, report, `identity POST /misuse {"address":"`+home+`","arrived":"2026-12-31","by":"`+admin+
		`","happened":"`+at(0)+`","mail":"zoe@example.org","order":null,"port":443,"says":"Zoe was attacked."}`)
	logged("it came", `"act":"POST /misuse"`, `"port":443`, `"address":"(not kept)"`, `"mail":"(not kept)"`, `"says":"(not kept)"`, `"happened":"`+at(0)+`"`)
	call("says who he is", "ADMIN", "POST", "", `{"arrived":"2026-12-31","by":"another"}`, 400, "")
	call("one", "ADMIN", "GET", "/"+report, "", 200, "Zoe's words")
	logged("one", "GET /misuse/"+report)
	call("no report", "ADMIN", "GET", "/x", "", 400, "")

	then := func(name, path, machine string, from, to time.Duration) string {
		return name + " GET " + path + "?" + url.Values{"machine": {machine}, "since": {at(from)}, "before": {at(to)}}.Encode()
	}
	named := "workloads GET /operator/orders?order=" + order
	addresses := `providers POST /addresses {"address":"` + home + `","from":"` + at(-time.Hour) + `","to":"` + at(time.Hour) + `"}`
	// Each computer only for the time in which it had the address.
	all := []string{named, addresses,
		then("vpn", "/v1/vpn/operator/connections", mac, -30*time.Minute, time.Hour), then("workloads", "/operator/orders", mac, -30*time.Minute, time.Hour),
		then("vpn", "/v1/vpn/operator/connections", shared, -time.Hour, 10*time.Minute), then("workloads", "/operator/orders", shared, -time.Hour, 10*time.Minute)}
	call("nothing is known of the proxy", "ADMIN", "GET", "/"+report+"/exit", "", 200, `"proxy_unsure":true`, all...)
	known = `"` + at(-59*time.Minute) + `"`
	call("part of it is not", "ADMIN", "GET", "/"+report+"/exit", "", 200, `"proxy_unsure":true`, all...)
	full, known = shared, `"`+at(-time.Hour)+`"`
	said := call("who it was", "ADMIN", "GET", "/"+report+"/exit", "", 200, `"order":{"id":"`+order+`"}`, all...)
	var exit struct {
		Forgotten, More bool
		Computers       []struct {
			ID                  string `json:"provider_id"`
			More, Removed       bool
			Connections, Orders []json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(said), &exit); err != nil || strings.Contains(said, "proxy_unsure") || exit.Forgotten || exit.More || len(exit.Computers) != 2 ||
		exit.Computers[0].ID != mac || len(exit.Computers[0].Connections) != 1 || exit.Computers[0].Orders == nil || exit.Computers[0].More ||
		!exit.Computers[1].More || !exit.Computers[1].Removed {
		t.Errorf("who it was: %v %s", err, said)
	}
	away = "vpn"
	call("one service does not answer", "ADMIN", "GET", "/"+report+"/exit", "", 503, "", all[:3]...)
	away, about = "", `"order":"`+order+`"`
	call("only an order", "ADMIN", "GET", "/"+report+"/exit", "", 200, `"computers":[]`, named)
	happened, about = happened.Add(-40*24*time.Hour), `"port":7`
	call("long ago", "ADMIN", "GET", "/"+report+"/exit", "", 200, `"forgotten":true`)

	stop := "/" + report + "/computers/" + mac + "/stop"
	call("no reason", "ADMIN", "POST", stop, `{"reason":" "}`, 400, "")
	call("a long reason", "ADMIN", "POST", stop, `{"reason":"`+strings.Repeat("a", 301)+`"}`, 400, "")
	call("the computer", "ADMIN", "POST", stop, `{"reason":"Zoe's reason"}`, 204, "",
		`providers PUT /providers/`+mac+`/stop {"by":"`+admin+`","reason":"Zoe's reason","stopped":true}`,
		`identity POST /misuse/`+report+`/steps {"by":"`+admin+`","machine":"`+mac+`","note":"Zoe's reason"}`)
	logged("the computer", "POST /misuse"+stop, `"before":{"held":false}`, `"after":{"held":true}`, `"reason":"(not kept)"`)
	call("no such computer", "ADMIN", "POST", "/"+report+"/computers/"+unknown+"/stop", `{"reason":"r"}`, 404, "not_found",
		`providers PUT /providers/`+unknown+`/stop {"by":"`+admin+`","reason":"r","stopped":true}`)
	call("the customer", "ADMIN", "POST", "/"+report+"/customers/"+workspace+"/stop", `{"reason":"r"}`, 204, "",
		`billing POST /v1/credit/accounts/`+workspace+`/freeze {"by":"`+admin+`","frozen":true,"reason":"r"}`,
		`identity POST /misuse/`+report+`/steps {"by":"`+admin+`","customer":"`+workspace+`","note":"r"}`)
	logged("the customer", `"before":{"frozen":false}`)
	held = false
	call("the VPN", "ADMIN", "POST", "/"+report+"/vpn/"+workspace+"/stop", `{"reason":"Zoe's reason"}`, 204, "",
		`vpn PUT /v1/vpn/operator/stops/`+workspace+` {"by":"`+admin+`","reason":"Zoe's reason","stopped":true}`,
		`identity POST /misuse/`+report+`/steps {"by":"`+admin+`","note":"Zoe's reason","vpn":"`+workspace+`"}`)
	logged("the VPN", `"before":{"stopped":false}`, `"after":{"stopped":true}`, `"reason":"(not kept)"`)
	call("the VPN of nobody", "ADMIN", "POST", "/"+report+"/vpn/x/stop", `{"reason":"r"}`, 400, "")
	call("the VPN, by a provider", "PROVIDER", "POST", "/"+report+"/vpn/"+workspace+"/stop", `{"reason":"r"}`, 403, "")
	away = "vpn"
	call("the VPN is not stopped, so there is no step", "ADMIN", "POST", "/"+report+"/vpn/"+workspace+"/stop", `{"reason":"r"}`, 503, "",
		`vpn PUT /v1/vpn/operator/stops/`+workspace+` {"by":"`+admin+`","reason":"r","stopped":true}`)
	away = "identity"
	call("the step is not written down", "ADMIN", "POST", stop, `{"reason":"r"}`, 503, "",
		`providers PUT /providers/`+mac+`/stop {"by":"`+admin+`","reason":"r","stopped":true}`,
		`identity POST /misuse/`+report+`/steps {"by":"`+admin+`","machine":"`+mac+`","note":"r"}`)
	away = ""
	call("it has ended", "ADMIN", "POST", "/"+ended+"/computers/"+mac+"/stop", `{"reason":"r"}`, 409, "has_ended")
	call("it has ended, the VPN", "ADMIN", "POST", "/"+ended+"/vpn/"+workspace+"/stop", `{"reason":"r"}`, 409, "has_ended")

	call("the end", "ADMIN", "POST", "/"+report+"/end", `{"how":"answered","reason":"Zoe has it."}`, 204, "",
		`identity POST /misuse/`+report+`/end {"by":"`+admin+`","how":"answered","note":"Zoe has it."}`)
	logged("the end", `"how":"answered"`, `"before":{"ended_how":"open"}`)
	call("who told us", "ADMIN", "POST", "/"+report+"/forget", `{}`, 204, "", `identity POST /misuse/`+report+`/forget {"by":"`+admin+`"}`)
}
