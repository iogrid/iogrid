//go:build integration

package programs

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

type keys map[string]auth.Identity

func (k keys) Validate(_ context.Context, key string) (auth.Identity, error) {
	if id, ok := k[key]; ok {
		return id, nil
	}
	return auth.Identity{}, auth.ErrInvalidKey
}

// asker sends requests to the routes of a service, or of none.
func asker(t *testing.T, s *Service) func(method, path, body string, headers ...string) (int, string, http.Header) {
	t.Helper()
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(LargerBodies))
	known := keys{"mine": {WorkspaceID: home, UserID: customer, KeyName: keyID}, "other": {WorkspaceID: ours, KeyName: "key"}, "unsure": {WorkspaceID: "unsure"}}
	HTTP{Service: s, ServiceToken: "ours", QueueToken: "queue", Validator: auth.WhileOpen(known, func(_ context.Context, id string) (bool, error) {
		if id == "unsure" {
			return false, context.DeadlineExceeded
		}
		return false, nil
	})}.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return func(method, path, body string, headers ...string) (int, string, http.Header) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Add(headers[i], headers[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw), resp.Header
	}
}

const (
	mine  = "Bearer mine"
	keyID = "aaaaaaaa-0000-4000-8000-000000000001" // as billing-svc names a key from the website
)

// Whoever ends a key ends no program: what runs goes on until somebody stops it.
func TestAnEndedKeyStopsNoProgram(t *testing.T) {
	w := newWorld(t)
	code, body, _ := asker(t, w.s)("POST", "/v1/programs", `{"image":"app","stays":true}`, "Authorization", mine)
	var p Program
	if err := json.Unmarshal([]byte(body), &p); err != nil || code != 201 {
		t.Fatalf("%d %s, %v", code, body, err)
	}
	w.goes(time.Second)
	w.comesTo(w.newestRun(p.ID, 1), "a", "ready")
	w.goes(20 * time.Minute)
	w.ledger.Revoke(keyID)
	w.goes(20 * time.Minute)
	if now := w.program(p.ID); now.State != Ready {
		t.Errorf("20 minutes after the end of its key: %s %q", now.State, now.Reason)
	}
}

func TestTheRoutes(t *testing.T) {
	w := newWorld(t)
	ask := asker(t, w.s)
	is := func(want int, says string) func(int, string, http.Header) (string, http.Header) {
		return func(code int, body string, h http.Header) (string, http.Header) {
			t.Helper()
			if code != want || !strings.Contains(body, says) {
				t.Errorf("%d %s, want %d %q", code, body, want, says)
			}
			return body, h
		}
	}
	order := `{"image":"app","stays":true,"settings":{"A":"hidden"}}`
	is(401, `"invalid_api_key"`)(ask("GET", "/v1/programs", ""))
	is(401, `"invalid_api_key"`)(ask("POST", "/v1/programs", order, "Authorization", "Bearer wrong"))
	if body, _ := is(503, `"unavailable"`)(ask("GET", "/v1/programs", "", "Authorization", "Bearer unsure")); strings.Contains(body, "invalid_api_key") {
		t.Errorf("a key that nobody could check is called wrong, and a program throws it away: %s", body)
	}
	body, _ := is(201, `"state":"waiting"`)(ask("POST", "/v1/programs", order, "Authorization", mine, "Idempotency-Key", "one"))
	var p Program
	if err := json.Unmarshal([]byte(body), &p); err != nil || strings.Contains(body, "hidden") || p.Order.Image != pinned {
		t.Fatalf("%s, %v", body, err)
	}
	is(200, p.ID)(ask("POST", "/v1/programs", order, "Authorization", mine, "Idempotency-Key", "one"))
	is(409, `"idempotency_conflict"`)(ask("POST", "/v1/programs", `{"image":"app","stays":true}`, "Authorization", mine, "Idempotency-Key", "one"))
	is(400, `"field":"Idempotency-Key"`)(ask("POST", "/v1/programs", order, "Authorization", mine, "Idempotency-Key", ""))
	is(400, `"field":"image"`)(ask("POST", "/v1/programs", `{"stays":true}`, "Authorization", mine))
	is(400, `"field":"cpus"`)(ask("POST", "/v1/programs", `{"image":"app","stays":true,"cpus":"many"}`, "Authorization", mine))
	if body, _ := is(400, `"bad_order"`)(ask("POST", "/v1/programs", `{"image":"app","stays":true,"settings":{"A":"hidden"`, "Authorization", mine)); strings.Contains(body, "hidden") {
		t.Errorf("the answer says a setting: %s", body)
	}
	is(400, `"bad_order"`)(ask("POST", "/v1/programs", `{"image":"app","stays":true,"colour":1}`, "Authorization", mine))
	large := `{"image":"app","stays":true,"settings":{"A":"` + strings.Repeat("x", 60<<10) + `"}}`
	is(201, p.Order.Image)(ask("POST", "/v1/programs", large, "Authorization", mine))
	w.images = func(string, string) (Image, error) { return Image{}, errRegistry }
	if _, h := is(503, `"registry_unavailable"`)(ask("POST", "/v1/programs", order, "Authorization", mine)); h.Get("Retry-After") == "" {
		t.Error("it does not say when to come again")
	}
	w.images = func(string, string) (Image, error) { return Image{}, notThere }
	is(400, `"field":"image"`)(ask("POST", "/v1/programs", order, "Authorization", mine))
	w.images = func(string, string) (Image, error) { return Image{Name: pinned}, nil }
	w.ledger.Grant(home, credit.Grid/100)
	is(402, `"insufficient_credit"`)(ask("POST", "/v1/programs", order, "Authorization", mine))

	one := "/v1/programs/" + p.ID
	is(200, `"key":"`+keyID+`"`)(ask("GET", "/v1/programs", "", "Authorization", mine))
	if body, _ := is(200, `{"programs":[]}`)(ask("GET", "/v1/programs", "", "Authorization", "Bearer other")); strings.Contains(body, p.ID) {
		t.Errorf("another workspace sees %s", body)
	}
	is(200, `"setting_names":["A"]`)(ask("GET", one, "", "Authorization", mine))
	for _, path := range []string{one, one + "/logs"} {
		is(404, `"not_found"`)(ask("GET", path, "", "Authorization", "Bearer other"))
	}
	is(404, `"not_found"`)(ask("DELETE", one, "", "Authorization", "Bearer other"))
	is(404, `"not_found"`)(ask("GET", "/v1/programs/abc", "", "Authorization", mine))

	// The queue, with its own token.
	run := w.newestRun(p.ID, 1)
	ofRun := "/internal/v1/programs/runs/" + run
	for _, r := range [][2]string{{"GET", "/job"}, {"POST", "/status"}, {"POST", "/logs"}} {
		is(401, `"unauthorized"`)(ask(r[0], ofRun+r[1], "{}", "Authorization", "Bearer ours"))
	}
	token := []string{"X-Iogrid-Dispatch-Token", "queue"}
	w.ledger.Grant(home, credit.Grid)
	is(200, `{"settings":{"A":"hidden"}}`)(ask("GET", ofRun+"/job", "", token...))
	is(404, `"not_found"`)(ask("GET", "/internal/v1/programs/runs/none/job", "", token...))
	w.comesTo(run, "a", "ready")
	is(200, "{}")(ask("POST", ofRun+"/status", "{}", token...))
	is(200, "{}")(ask("POST", ofRun+"/logs", `{"from":0,"text":"one\n"}`, token...))
	is(200, "{}")(ask("POST", ofRun+"/logs", `{"text":"`+strings.Repeat("x", 200<<10)+`"}`, token...))
	is(400, `"bad_order"`)(ask("GET", one+"/logs?wait=60", "", "Authorization", mine))
	if body, h := is(200, "one\n")(ask("GET", one+"/logs?copy=1&from=0&wait=1", "", "Authorization", mine)); h.Get("Iogrid-Next") != "204804" ||
		h.Get("Iogrid-Run") != run || len(body) != 204804 || !strings.HasPrefix(h.Get("Content-Type"), "text/plain") {
		t.Errorf("a log of %d bytes with %v", len(body), h)
	}

	// The same for our own services, in the name of a person.
	inner := "/internal/v1/workspaces/" + home + "/programs"
	is(401, "")(ask("GET", inner, ""))
	is(401, "")(ask("GET", inner, "", "Authorization", "Bearer ours", "X-Iogrid-From-Outside", "1"))
	is(200, p.ID)(ask("GET", inner, "", "Authorization", "Bearer ours"))
	body, _ = is(201, `"waiting"`)(ask("POST", inner, order, "Authorization", "Bearer ours", "X-Iogrid-User-Id", customer))
	var second Program
	if err := json.Unmarshal([]byte(body), &second); err != nil || strings.Contains(body, `"key"`) {
		t.Fatalf("ordered on the website: %s, %v", body, err)
	}
	if r := w.queue.runs[w.newestRun(second.ID, 1)]; r.UserID != customer || r.WorkspaceID != home {
		t.Errorf("it was ordered for %q in %q", r.UserID, r.WorkspaceID)
	}
	is(202, `"stopping"`)(ask("DELETE", inner+"/"+second.ID, "", "Authorization", "Bearer ours"))
	is(202, `"state"`)(ask("DELETE", inner+"/"+second.ID, "", "Authorization", "Bearer ours"))

	is(202, `"stopping"`)(ask("DELETE", one, "", "Authorization", mine))
	w.pass()
	is(200, `"state":"stopped"`)(ask("GET", one, "", "Authorization", mine))
	is(409, `"over"`)(ask("GET", ofRun+"/job", "", token...))
}

// Until everybody may order, only ioGrid's own workspaces do and those that are invited, and what these order runs
// on checked computers alone.
func TestOnlyWhoIsInvitedMayOrder(t *testing.T) {
	const plain = `{"image": "app", "stays": true}`
	w := newWorld(t)
	w.ledger.Grant(ours, 100*credit.Grid)
	theirs := []string{"Authorization", mine}
	before := w.orders(Order{Image: "app", Stays: true})
	if _, err := w.s.Stop(t.Context(), home, before.ID); err != nil {
		t.Fatal(err)
	}
	w.goes(time.Minute)

	w.s.Everybody = false
	ask := asker(t, w.s)
	if code, body, _ := ask("POST", "/v1/programs", plain, theirs...); code != 503 || !strings.Contains(body, `"programs_off"`) {
		t.Errorf("a workspace that nobody has invited orders: %d %s", code, body)
	}
	if code, body, _ := ask("GET", "/v1/programs/"+before.ID, "", theirs...); code != 200 {
		t.Errorf("it had one before: %d %s", code, body)
	}
	if code, body, _ := ask("GET", "/v1/programs", "", theirs...); code != 200 || !strings.Contains(body, before.ID) {
		t.Errorf("it had one before: %d %s", code, body)
	}
	if _, err := w.pool.Exec(t.Context(), `TRUNCATE programs CASCADE`); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := ask("GET", "/v1/programs", "", theirs...); code != 503 || !strings.Contains(body, `"programs_off"`) {
		t.Errorf("a workspace that nobody has invited: %d %s", code, body)
	}
	if code, body, _ := ask("POST", "/v1/programs", plain, "Authorization", "Bearer other"); code != 201 || strings.Contains(body, `"checked"`) {
		t.Errorf("one of our own workspaces: %d %s", code, body)
	}

	w.s.Invited = []string{home}
	code, body, _ := ask("POST", "/v1/programs", plain, theirs...)
	var p Program
	if err := json.Unmarshal([]byte(body), &p); code != 201 || err != nil || !p.Order.Checked {
		t.Fatalf("an invited workspace: %d %s", code, body)
	}
	if !w.queue.runs[w.newestRun(p.ID, 1)].Request.GetChecked() {
		t.Error("the queue may give its program to an unchecked computer")
	}

	w.s.Everybody = true
	if code, body, _ := ask("POST", "/v1/programs", plain, theirs...); code != 201 || strings.Contains(body, `"checked"`) {
		t.Errorf("open to everybody it is as the order says: %d %s", code, body)
	}
}

func TestProgramsAreOff(t *testing.T) {
	ask := asker(t, nil)
	for _, c := range [][3]string{
		{"GET", "/v1/programs", ""}, {"POST", "/v1/programs", ""}, {"DELETE", "/v1/programs/abc", ""}, {"GET", "/v1/programs/abc/logs", ""},
		{"GET", "/internal/v1/workspaces/" + home + "/programs", "Bearer ours"},
	} {
		if code, body, _ := ask(c[0], c[1], "", "Authorization", c[2]); code != 503 || !strings.Contains(body, `"programs_off"`) {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
	}
}
