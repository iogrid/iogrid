//go:build integration

package demos

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const relayToken = "token-of-demo-gateway"

// api is the whole service as main puts it together: these routes beside those of builds.
func (e *env) api() http.Handler {
	v := auth.NewStaticValidator()
	v.Add("key-of-maker", auth.Identity{WorkspaceID: maker, UserID: "maker"})
	v.Add("key-of-other", auth.Identity{WorkspaceID: other, UserID: "other"})
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(server.LargerBodies))
	HTTP{Service: e.pod(), Validator: v, Origins: []string{"https://site.example"}, Token: relayToken}.Mount(r)
	server.New(server.Deps{Service: e.builds, Validator: v, DispatchToken: "dispatch"})(r)
	return r
}

type call struct {
	method, path, body string
	header             map[string]string
}

func (c call) to(h http.Handler) (int, map[string]any, http.Header) {
	r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
	for k, v := range c.header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	raw, _ := io.ReadAll(w.Body)
	_ = json.Unmarshal(raw, &out)
	return w.Code, out, w.Header()
}

func bearer(key string) map[string]string { return map[string]string{"Authorization": "Bearer " + key} }

// The keys of a closed workspace are refused here as at the other routes.
func TestHTTP_ClosedWorkspace(t *testing.T) {
	e := newEnv(t)
	h := e.api()
	b := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator"))
	links := call{method: "POST", path: "/v1/builds/" + b.ID + "/demo-links", header: bearer("key-of-maker")}
	if status, answer, _ := links.to(h); status != http.StatusCreated {
		t.Fatalf("before: %d %v", status, answer)
	}
	if err := e.builds.CloseWorkspace(t.Context(), other, nil); err != nil {
		t.Fatal(err)
	}
	if status, answer, _ := links.to(h); status != http.StatusCreated {
		t.Errorf("somebody else's workspace is closed: %d %v", status, answer)
	}
	if err := e.builds.CloseWorkspace(t.Context(), maker, nil); err != nil {
		t.Fatal(err)
	}
	if status, answer, _ := links.to(h); status != http.StatusUnauthorized || answer["error"] != "invalid_api_key" {
		t.Errorf("closed: %d %v", status, answer)
	}
}

func TestHTTP(t *testing.T) {
	e := newEnv(t)
	h := e.api()
	b := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator"))
	links := "/v1/builds/" + b.ID + "/demo-links"

	if code, _, _ := (call{"POST", links, "", nil}).to(h); code != 401 {
		t.Errorf("a link without a key: %d", code)
	}
	if code, _, _ := (call{"POST", links, "", bearer("key-of-other")}).to(h); code != 404 {
		t.Errorf("a link to the build of somebody else: %d", code)
	}
	code, link, _ := call{"POST", links, "", bearer("key-of-maker")}.to(h)
	if code != 201 || link["starts_left"] != nil || link["expires_at"] != nil || link["idle_seconds"] != nil {
		t.Fatalf("%d %v", code, link)
	}
	if note, _ := link["note"].(string); !strings.Contains(note, "every server that the app calls sees the address of the line") {
		t.Errorf("its maker is not told what the app gives away: %v", link)
	}
	_, reference, _ := strings.Cut(link["url"].(string), "#")
	if code, all, _ := (call{"GET", links, "", bearer("key-of-maker")}).to(h); code != 200 || len(all["demo_links"].([]any)) != 1 || strings.Contains(mustJSON(all), reference) {
		t.Errorf("%d %v", code, all)
	}
	// The routes of the builds are still where they were.
	if code, got, _ := (call{"GET", "/v1/builds/" + b.ID, "", bearer("key-of-maker")}).to(h); code != 200 || got["id"] != b.ID {
		t.Errorf("the build itself: %d %v", code, got)
	}
	if code, _, _ := (call{"GET", "/v1/builds/" + b.ID + "/artifacts/Shop.app.zip", "", bearer("key-of-maker")}).to(h); code != 200 {
		t.Errorf("its result: %d", code)
	}

	page := map[string]string{"Origin": "https://site.example", "Content-Type": "application/json"}
	start := `{"reference":"` + reference + `"}`
	if code, _, head := (call{"OPTIONS", "/v1/demos", "", page}).to(h); code != 204 || head.Get("Access-Control-Allow-Origin") != "https://site.example" {
		t.Errorf("%d %v", code, head)
	}
	if code, _, head := (call{"POST", "/v1/demos", start, map[string]string{"Origin": "https://evil.example"}}).to(h); code != 403 || head.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another website: %d %v", code, head)
	}
	for _, body := range []string{"", "[]", `{"reference":1}`, `{"reference":"x","more":1}`} {
		if code, _, _ := (call{"POST", "/v1/demos", body, page}).to(h); code != 400 {
			t.Errorf("%.40q: %d", body, code)
		}
	}
	for _, no := range []string{"nothing", strings.Repeat("x", 60<<10)} {
		if code, got, _ := (call{"POST", "/v1/demos", `{"reference":"` + no + `"}`, page}).to(h); code != 404 || got["error"] != "link_unknown" {
			t.Errorf("%.40q: %d %v", no, code, got)
		}
	}
	code, demo, head := call{"POST", "/v1/demos", start, page}.to(h)
	if code != 201 || demo["state"] != "waiting" || demo["app"] != "Shop" || head.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", code, demo)
	}
	if code, got, _ := (call{"POST", "/v1/demos", start, page}).to(h); code != 409 || got["error"] != "already_running" {
		t.Errorf("%d %v", code, got)
	}
	state := "/v1/demos/" + demo["id"].(string) + "/state"
	if code, got, head := (call{"POST", state, "", bearer(demo["viewer_key"].(string))}).to(h); code != 200 || got["place"] != 1.0 || head.Get("Retry-After") != "2" {
		t.Errorf("%d %v", code, got)
	}
	for _, key := range []string{"", reference, "x"} {
		if code, _, _ := (call{"POST", strings.Replace(state, "/state", "%00/state", 1), "", bearer(key)}).to(h); code != 404 {
			t.Errorf("an id that no database takes, and the key %q: %d", key, code)
		}
		if code, _, _ := (call{"POST", state, "", bearer(key)}).to(h); code != 404 {
			t.Errorf("the state with the key %q: %d", key, code)
		}
	}

	hold := "/internal/v1/demos/" + demo["id"].(string) + "/hold"
	ask := `{"relay":"a:1","as":"viewer","key_sha256":"` + hexHash(demo["viewer_key"].(string)) + `"}`
	if code, _, _ := (call{"POST", hold, ask, bearer("dispatch")}).to(h); code != 401 {
		t.Errorf("the token of workloads-svc: %d", code)
	}
	outside := bearer(relayToken)
	outside[svcauth.OutsideHeader] = "1"
	if code, _, _ := (call{"POST", hold, ask, outside}).to(h); code != 401 {
		t.Errorf("from outside: %d", code)
	}
	if code, got, _ := (call{"POST", hold, ask, bearer(relayToken)}).to(h); code != 200 || got["mine"] != true || got["epoch"] != 1.0 {
		t.Errorf("%d %v", code, got)
	}
	if code, got, _ := (call{"POST", hold, `{"relay":"b:1","epoch":7}`, bearer(relayToken)}).to(h); code != 409 || got["error"] != "lost" {
		t.Errorf("%d %v", code, got)
	}
	if code, _, _ := (call{"DELETE", links + "/" + link["id"].(string), "", bearer("key-of-other")}).to(h); code != 404 {
		t.Errorf("somebody else ends the link: %d", code)
	}
	if code, _, _ := (call{"DELETE", links + "/" + link["id"].(string), "", bearer("key-of-maker")}).to(h); code != 204 {
		t.Errorf("%d", code)
	}
	if _, got, _ := (call{"POST", state, "", bearer(demo["viewer_key"].(string))}).to(h); got["reason"] != "link_ended" {
		t.Errorf("%v", got)
	}
	if code, got, _ := (call{"POST", "/v1/demos", start, page}).to(h); code != 410 || got["error"] != "link_expired" {
		t.Errorf("%d %v", code, got)
	}
}

// The routes of the demos take what every route takes, and have no other limit of their own.
func TestHTTP_HowLargeABodyMayBe(t *testing.T) {
	e := newEnv(t)
	h := e.api()
	_, reference := e.link(maker)
	b := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator"))
	key := map[string]map[string]string{"maker": bearer("key-of-maker"), "relay": bearer(relayToken)}
	for _, c := range []struct {
		path, body string
		header     map[string]string
		code       int // of a body that is just small enough
	}{
		{"/v1/builds/" + b.ID + "/demo-links", `{"artifact":"Shop.app.zip"}`, key["maker"], 201},
		{"/internal/v1/demos/" + strings.Repeat("0", 32) + "/hold", `{"relay":"a:1"}`, key["relay"], 404},
		{"/v1/demos/" + strings.Repeat("0", 32) + "/state", `{}`, nil, 404},
		{"/v1/demos", `{"reference":"` + reference + `"}`, nil, 201}, // after the one that was too large: it used nothing up
	} {
		full := strings.Repeat(" ", 64<<10-len(c.body)) + c.body
		if code, got, _ := (call{"POST", c.path, " " + full, c.header}).to(h); code != 413 || got["error"] != "too_large" {
			t.Errorf("%s with more than 64 KB: %d %v", c.path, code, got)
		}
		if code, got, _ := (call{"POST", c.path, full, c.header}).to(h); code != c.code {
			t.Errorf("%s with 64 KB: %d %v, want %d", c.path, code, got, c.code)
		}
	}
}

// Whoever calls hears that he was late, and not that he was wrong.
func TestHTTP_ALateBody(t *testing.T) {
	e := newEnv(t)
	h := sharedserver.BodyWithin(time.Minute)(e.api()) // as main puts it around every route
	b := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator"))
	for path, header := range map[string]map[string]string{
		"/v1/demos":                          nil,
		"/v1/builds/" + b.ID + "/demo-links": bearer("key-of-maker"),
		"/internal/v1/demos/" + strings.Repeat("0", 32) + "/hold": bearer(relayToken),
	} {
		r := httptest.NewRequest("POST", path, io.MultiReader(strings.NewReader("{"), late{}))
		for k, v := range header {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Body.String(); w.Code != http.StatusRequestTimeout || !strings.Contains(got, `"error":"late_body","message":"the body of the request did not arrive in time"`) {
			t.Errorf("%s: %d %s", path, w.Code, got)
		}
	}
}

// late is a body whose rest does not come in time.
type late struct{}

func (late) Read([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }

// Every visitor arrives with the same address of our own entry (measured). 12 of them, each
// with a link of his own, must all get in.
func TestHTTP_VisitorsWithOneAddress(t *testing.T) {
	e := newEnv(t)
	e.limits.OpenPerSpace = 100
	h := e.api()
	for i := range 12 {
		_, reference := e.link(maker)
		code, got, _ := call{"POST", "/v1/demos", `{"reference":"` + reference + `"}`, map[string]string{"X-Forwarded-For": "10.0.0.7"}}.to(h)
		if code != 201 {
			t.Fatalf("visitor %d: %d %v", i, code, got)
		}
	}
}

func TestHTTP_NoTokenRefusesEveryHold(t *testing.T) {
	e := newEnv(t)
	r := chi.NewRouter()
	HTTP{Service: e.pod(), Validator: auth.NewStaticValidator()}.Mount(r)
	if code, _, _ := (call{"POST", "/internal/v1/demos/x/hold", "{}", bearer("")}).to(r); code != 503 {
		t.Errorf("%d", code)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
