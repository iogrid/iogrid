//go:build integration

package startup

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestAProgramGetsItsKeyByAYes goes the whole way with the real programs (docs/adr/0023): a program that has no
// key asks build-gateway, a person of a team says yes at gateway-bff, billing-svc makes the key and identity-svc
// knows whose it is. It opens one thing, and goes with whoever has said yes.
func TestAProgramGetsItsKeyByAYes(t *testing.T) {
	t.Parallel()
	p := startPeople(t, "device", func(a *all) {
		a.runs["build-gateway"].env["BUILD_GATEWAY_PROGRAMS"] = "on"
		a.runs["build-gateway"].env["BUILD_GATEWAY_PROGRAMS_FOR"] = "everybody"
		a.runs["program-gateway"].env["PROGRAM_GATEWAY_LINE"] = "on"
	})
	p.joins(t)
	program := func(path, body string, want int) map[string]any {
		t.Helper()
		resp, err := http.Post("http://"+p.runs["build-gateway"].health+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var said map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&said); err != nil || resp.StatusCode != want {
			t.Fatalf("%s: %d %v, %v; want %d", path, resp.StatusCode, said, err, want)
		}
		return said
	}
	asks := func(scope string) (seen, comes string) {
		t.Helper()
		asked := program("/v1/device/code", `{"client_id":"agenity","client_name":"mark-of-a-program","scope":"`+scope+`"}`, 200)
		seen, _ = asked["user_code"].(string)
		mine, _ := asked["device_code"].(string)
		return seen, `{"grant_type":"urn:ietf:params:oauth:grant-type:device_code","client_id":"agenity","device_code":"` + mine + `"}`
	}
	// What billing-svc says to a door that lets a key in for this scope.
	opens := func(key, scope string) bool {
		t.Helper()
		_, answer := p.ask(t, call{service: "billing-svc", method: "POST", path: "/iogrid.billing.v1.ApiKeyService/ValidateApiKey", body: `{"apiKey":"` + key + `","scope":"` + scope + `"}`})
		var said struct {
			Valid       bool
			WorkspaceID struct{ Value string }
			UserID      struct{ Value string }
		}
		if err := json.NewDecoder(strings.NewReader(answer)).Decode(&said); err != nil { // the headers come after it
			t.Fatalf("%v: %s", err, answer)
		}
		if said.Valid && (said.WorkspaceID.Value != somebody || said.UserID.Value != other) {
			t.Errorf("the key is of %+v", said)
		}
		return said.Valid
	}
	const customer = "/api/v1/customer/connect"
	yes := func(code string) string {
		return `{"code":"` + code + `","yes":true,"workspace_id":"` + somebody + `"}`
	}

	code, comes := asks("ai")
	if said := program("/v1/device/token", comes, 400); said["error"] != "authorization_pending" {
		t.Fatalf("before the yes: %v", said)
	}
	var ask struct {
		Name, Scope, Code string
		Most              string `json:"grid_a_day"`
	}
	into(t, p.as(t, other, "POST", customer+"/look", `{"code":"`+strings.ToLower(code)+`"}`, 200), &ask)
	if ask.Name != "mark-of-a-program" || ask.Scope != "ai" || ask.Code != code {
		t.Fatalf("the person sees %+v", ask)
	}
	p.as(t, other, "POST", customer, yes(code), 204)
	time.Sleep(5 * time.Second) // as the first answer has asked for
	key, _ := program("/v1/device/token", comes, 200)["access_token"].(string)
	if !opens(key, "ai") || opens(key, "programs") || opens(key, "") {
		t.Fatal("the key is good for the AI, and for nothing else")
	}
	if said := program("/v1/device/token", comes, 400); said["error"] != "invalid_grant" {
		t.Fatalf("a second key: %v", said)
	}
	if list := p.as(t, somebody, "GET", "/api/v1/customer/api-keys?workspace_id="+somebody, "", 200); !strings.Contains(string(list), "mark-of-a-program") || strings.Contains(string(list), key) {
		t.Fatalf("the keys of the workspace: %s", list)
	}

	// The key for programs opens both doors for programs, that of build-gateway and that of program-gateway.
	code, comes = asks("programs")
	into(t, p.as(t, other, "POST", customer+"/look", `{"code":"`+code+`"}`, 200), &ask)
	if ask.Scope != "programs" || ask.Most != "500" {
		t.Fatalf("the person sees %+v", ask)
	}
	p.as(t, other, "POST", customer, yes(code), 204)
	forPrograms, _ := program("/v1/device/token", comes, 200)["access_token"].(string)
	if !opens(forPrograms, "programs") || opens(forPrograms, "ai") || opens(forPrograms, "") {
		t.Fatal("the key is good for programs, and for nothing else")
	}
	byHand := p.key(t, other) // for nothing in particular
	if !opens(byHand, "ai") || opens(byHand, "programs") {
		t.Error("nobody has said yes to programs for a key that names nothing")
	}
	var made struct{ Plaintext string }
	into(t, p.as(t, other, "POST", "/api/v1/customer/api-keys", `{"workspace_id":"`+somebody+`","label":"mark-of-a-repository","scope":"builds","daily_limit":"30000000000"}`, 201), &made)
	forBuilds := made.Plaintext
	if !opens(forBuilds, "builds") || opens(forBuilds, "ai") || opens(forBuilds, "programs") || opens(forBuilds, "") {
		t.Error("the key is good for builds, and for nothing else")
	}
	for _, c := range []struct {
		service, path        string
		ai, programs, builds int
	}{
		{"build-gateway", "/v1/programs", 401, 200, 401},
		{"program-gateway", "/v1/programs/" + strings.Repeat("a", 32) + "/http/", 401, 404, 401}, // there is no such program
		{"build-gateway", "/v1/builds", 401, 401, 200},
	} {
		for as, want := range map[string]int{key: c.ai, forPrograms: c.programs, forBuilds: c.builds, byHand: 401} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+p.runs[c.service].health+c.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+as)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if _ = resp.Body.Close(); resp.StatusCode != want {
				t.Errorf("%s %s: %d, want %d; the key for programs: %t, for builds: %t", c.service, c.path, resp.StatusCode, want, as == forPrograms, as == forBuilds)
			}
		}
	}

	// They leave the team. The key ends in that call, and a yes that they have just said brings none.
	code, comes = asks("ai")
	p.as(t, other, "POST", customer, yes(code), 204)
	p.as(t, somebody, "DELETE", "/api/v1/workspaces/"+somebody+"/members/"+other, "", 204)
	if opens(key, "ai") || opens(forPrograms, "programs") || opens(forBuilds, "builds") {
		t.Error("a key of somebody who has left still opens")
	}
	if said := program("/v1/device/token", comes, 400); said["error"] != "access_denied" {
		t.Errorf("a yes of somebody who has left: %v", said)
	}
	alive := p.runs["billing-svc"].query(t, `SELECT count(*) FROM api_key WHERE label = 'mark-of-a-program' AND revoked_at IS NULL`)[0][0].(int64)
	if alive != 0 {
		t.Errorf("%d keys are left", alive)
	}
}
