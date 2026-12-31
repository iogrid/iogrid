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

// An act that changes something stands in the log with how it was before and how it is after, and with the
// name of the administrator from his login. One that is refused has changed nothing.
func TestAnActHasBeforeAndAfter(t *testing.T) {
	const admin, mac = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	var held, away, refuse bool
	available := "5"
	var seen []string
	service := func(name string) clients.IdentityRawForwarder {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			look := r.Method == http.MethodGet
			if !look {
				seen = append(seen, strings.TrimSpace(name+" "+r.Method+" "+r.URL.Path+" "+string(body)))
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/gone"):
				_, _ = io.WriteString(w, `{"gone":false}`)
			case strings.HasPrefix(r.URL.Path, "/internal/v1/acts"):
				keepAct(w, r)
			case look && away:
				w.WriteHeader(http.StatusServiceUnavailable)
			case look && strings.HasSuffix(r.URL.Path, "/build-trust"):
				answer := map[string]any{"trusted": true, "owner_user_id": "somebody"}
				if held {
					answer["held"] = true
				}
				_ = json.NewEncoder(w).Encode(answer)
			case look:
				_ = json.NewEncoder(w).Encode(map[string]any{"available": available, "frozen": false})
			case refuse:
				w.WriteHeader(http.StatusNotFound)
			default:
				held, available = strings.Contains(string(body), `"stopped":true`), "8"
				_, _ = io.WriteString(w, `{}`)
			}
		}))
		t.Cleanup(srv.Close)
		return clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()}
	}
	jwt := anyJWT{}
	jwt.claims.Subject = admin
	set := &clients.Set{ProvidersRaw: service("providers"), IdentityRaw: service("identity"), BillingRaw: service("billing")}
	call := func(when, role, method, path, body string, want int, lines ...string) {
		t.Helper()
		seen = nil
		jwt.claims.Roles = []string{role}
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Clients: set})(r)
		if code := send(r, method, "/api/v1/admin"+path, "a login", body); code != want || !slices.Equal(seen, lines) {
			t.Errorf("%s: %d, want %d\n got %s\nwant %s", when, code, want, strings.Join(seen, "\n     "), strings.Join(lines, "\n     "))
		}
	}
	const stop = "/providers/" + mac + "/stop"
	begun := func(said, before string) string {
		if before != "" {
			before = `"before":` + before + ","
		}
		return `identity POST /internal/v1/acts {"act":"PUT ` + stop + `",` + before + `"by":"` + admin + `","said":` + said + `}`
	}
	ended := func(rest string) string { return `identity POST /internal/v1/acts/7/end {` + rest + `}` }
	sent := func(stopped string) string {
		return `providers PUT /internal/v1/providers/` + mac + `/stop {"by":"` + admin + `","reason":"It is slow.","stopped":` + stopped + `}`
	}
	const on, off = `{"stopped":true,"reason":"It is slow."}`, `{"stopped":false,"reason":"It is slow."}`
	const saidOn, saidOff = `{"reason":"(not kept)","stopped":true}`, `{"reason":"(not kept)","stopped":false}`

	call("a provider", "PROVIDER", "PUT", stop, on, 403)
	call("says who he is", "ADMIN", "PUT", stop, `{"stopped":true,"reason":"x","by":"somebody else"}`, 400,
		begun(`{"by":"(not kept)","reason":"(not kept)","stopped":true}`, `{"held":false}`), ended(`"status":400`))
	call("no reason", "ADMIN", "PUT", stop, `{"stopped":true}`, 400, begun(`{"stopped":true}`, `{"held":false}`), ended(`"status":400`))
	call("no value", "ADMIN", "PUT", stop, `{"reason":"x"}`, 400, begun(`{"reason":"(not kept)"}`, `{"held":false}`), ended(`"status":400`))

	call("stopped", "ADMIN", "PUT", stop, on, 200, begun(saidOn, `{"held":false}`), sent("true"), ended(`"after":{"held":true},"status":200`))
	call("it works again", "ADMIN", "PUT", stop, off, 200, begun(saidOff, `{"held":true}`), sent("false"), ended(`"after":{"held":false},"status":200`))
	refuse = true
	call("refused", "ADMIN", "PUT", stop, on, 404, begun(saidOn, `{"held":false}`), sent("true"), ended(`"status":404`))
	refuse = false

	const grant = `{"id":"g1","workspace_id":"` + mac + `","amount":"3","reason":"a gift"}`
	granted := func(before string) string {
		return `identity POST /internal/v1/acts {"act":"POST /credit/grants",` + before + `"by":"` + admin + `","said":{"amount":"3","id":"g1","reason":"(not kept)","workspace_id":"` + mac + `"}}`
	}
	sentGrant := "billing POST /v1/credit/grants " + strings.TrimSuffix(grant, "}") + `,"by":"` + admin + `"}`
	call("a balance", "ADMIN", "POST", "/credit/grants", grant, 200, granted(`"before":{"available":"8"},`), sentGrant, ended(`"after":{"available":"8"},"status":200`))
	// Whoever does not say how it stands stops nobody: the act stands there without it.
	away = true
	call("nobody says", "ADMIN", "POST", "/credit/grants", grant, 200, granted(""), sentGrant, ended(`"status":200`))
}
