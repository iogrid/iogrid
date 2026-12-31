package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/webhook"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

func newTestServer(t *testing.T) (*httptest.Server, *testHooks) {
	t.Helper()
	return newTestServerOn(t, store.NewInMemory(nil))
}

func newTestServerOn(t *testing.T, st builds.Store) (*httptest.Server, *testHooks) {
	t.Helper()
	return newTestServerWith(t, st, false)
}

func newTestServerWith(t *testing.T, st builds.Store, android bool) (*httptest.Server, *testHooks) {
	t.Helper()
	disp := workloadclient.NewInMemory(nil)
	storage := s3artifact.NewInMemory()
	rec := webhook.NewRecorder()
	sealer, err := builds.NewSealer(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	ledger := credittest.New()
	svc := builds.NewService(builds.Options{
		Store:      st,
		Dispatcher: disp,
		Storage:    storage,
		Credit:     ledger,
		Webhooks:   rec,
		Sealer:     sealer,
		Limits:     builds.Limits{Source: 1 << 20, LogReaders: 2, List: 3},
		Android:    android,
	})
	v := &endable{StaticValidator: auth.NewStaticValidator()}
	v.Add("api-key-free", auth.Identity{WorkspaceID: "ws-free", Plan: "free"})
	v.Add("api-key-pro", auth.Identity{WorkspaceID: "ws-pro", Plan: "pro", KeyName: "settings:ws-pro/me"})
	v.Add("api-key-pro-2", auth.Identity{WorkspaceID: "ws-pro-2", Plan: "pro"})

	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(server.LargerBodies))
	mount := server.New(server.Deps{
		Service:       svc,
		Validator:     v,
		DispatchToken: "secret-dispatch-token",
		InstallBase:   "https://example.org",
	})
	mount(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return ts, &testHooks{svc: svc, disp: disp, recorder: rec, files: storage, credit: ledger, keys: v}
}

// endable has keys that a customer can end.
type endable struct {
	*auth.StaticValidator
	ended sync.Map
}

func (e *endable) Validate(ctx context.Context, key string) (auth.Identity, error) {
	if _, over := e.ended.Load(key); over {
		return auth.Identity{}, auth.ErrInvalidKey
	}
	return e.StaticValidator.Validate(ctx, key)
}

type testHooks struct {
	keys     *endable
	svc      *builds.Service
	disp     *workloadclient.InMemory
	files    *s3artifact.InMemory
	recorder *webhook.Recorder
	credit   *credittest.Ledger
}

func doReq(t *testing.T, ts *httptest.Server, method, path, apiKey, body string, headers map[string]string) *http.Response {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, rdr)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do req: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func decodeBody[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return v
}

func validBody() string {
	return `{
		"git_url": "https://github.com/example/ios-app.git",
		"git_ref": "main",
		"xcode_version": "16.2",
		"build_command": "xcodebuild -scheme App archive"
	}`
}

func TestRoutes_RequireAuth(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "", validBody(), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestRoutes_RejectsUnknownKey(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "nope", validBody(), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestSubmit_Accepts(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-free", validBody(), nil)
	if resp.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 202, got %d body=%s", resp.StatusCode, body)
	}
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["build_id"] == nil || got["build_id"] == "" {
		t.Fatalf("missing build_id: %+v", got)
	}
	if got["status_url"] == nil {
		t.Fatalf("missing status_url: %+v", got)
	}
}

func TestSubmit_RejectsBadJSON(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-free", `{"unknown_field": 1}`, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestSubmit_FreeTierCannotRegisterWebhook(t *testing.T) {
	ts, _ := newTestServer(t)
	body := `{
		"git_url": "https://github.com/example/ios-app.git",
		"git_ref": "main",
		"build_command": "xcodebuild",
		"webhook_url": "https://example.com/hook",
		"webhook_secret": "a-long-enough-secret-1234"
	}`
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-free", body, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", resp.StatusCode)
	}
}

func TestSubmit_ProTierWebhookOk(t *testing.T) {
	ts, hooks := newTestServer(t)
	body := `{
		"git_url": "https://github.com/example/ios-app.git",
		"git_ref": "main",
		"build_command": "xcodebuild",
		"webhook_url": "https://example.com/hook",
		"webhook_secret": "a-long-enough-secret-1234"
	}`
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", body, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", resp.StatusCode)
	}
	// Wait briefly for webhook event enqueue (synchronous in our test
	// recorder, but be defensive).
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && len(hooks.recorder.Events()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if len(hooks.recorder.Events()) == 0 {
		t.Fatal("expected webhook event recorded")
	}
}

func TestSubmit_WebhookSecretNotEchoedBack(t *testing.T) {
	ts, _ := newTestServer(t)
	body := `{
		"git_url": "https://github.com/example/ios-app.git",
		"git_ref": "main",
		"build_command": "xcodebuild",
		"webhook_url": "https://example.com/hook",
		"webhook_secret": "a-long-enough-secret-1234"
	}`
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", body, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	if bytes.Contains(raw, []byte("a-long-enough-secret-1234")) {
		t.Fatalf("response leaked webhook secret: %s", raw)
	}
}

func TestGetBuild_TenancyScoped(t *testing.T) {
	ts, _ := newTestServer(t)
	// Create a build under ws-pro.
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("submit: %d", resp.StatusCode)
	}
	var sb map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&sb); err != nil {
		t.Fatalf("decode: %v", err)
	}
	id, _ := sb["build_id"].(string)
	if id == "" {
		t.Fatal("missing build_id")
	}
	// Own workspace can read.
	resp2 := doReq(t, ts, http.MethodGet, "/v1/builds/"+id, "api-key-pro", "", nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp2.StatusCode)
	}
	// Different workspace gets 404.
	resp3 := doReq(t, ts, http.MethodGet, "/v1/builds/"+id, "api-key-pro-2", "", nil)
	if resp3.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant, got %d", resp3.StatusCode)
	}
}

func TestList_WorkspaceIsolated(t *testing.T) {
	ts, _ := newTestServer(t)
	for i := 0; i < 2; i++ {
		_ = doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil)
	}
	_ = doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro-2", validBody(), nil)

	resp := doReq(t, ts, http.MethodGet, "/v1/builds", "api-key-pro", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var got struct {
		Builds []map[string]any `json:"builds"`
		Count  int              `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Count != 2 {
		t.Fatalf("expected 2 builds, got %d", got.Count)
	}
}

func TestCancel_HappyPath(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil)
	var sb map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&sb)
	id, _ := sb["build_id"].(string)
	resp2 := doReq(t, ts, http.MethodDelete, "/v1/builds/"+id, "api-key-pro", "", nil)
	if resp2.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", resp2.StatusCode)
	}
}

// askedStore is a database that fails the test when it is asked for a build.
type askedStore struct {
	builds.Store
	t *testing.T
}

func (s askedStore) Get(_ context.Context, _, id string) (*builds.Build, error) {
	return s.GetByIDInternal(context.Background(), id)
}

func (s askedStore) GetByIDInternal(_ context.Context, id string) (*builds.Build, error) {
	s.t.Errorf("the database is asked for the build %q", id)
	return nil, store.ErrNotFound
}

func (s askedStore) Update(_ context.Context, id string, _ func(*builds.Build) error) (*builds.Build, error) {
	return s.GetByIDInternal(context.Background(), id)
}

// What cannot be the id of a build is not there, and nobody has to look for it.
func TestRoutes_NoID(t *testing.T) {
	ts, _ := newTestServerOn(t, askedStore{store.NewInMemory(nil), t})
	body := `{"status": "running", "text": "x"}`
	for _, call := range []string{
		"GET /v1/builds/%s", "DELETE /v1/builds/%s", "DELETE /v1/builds/%s/lease", "PUT /v1/builds/%s/source",
		"GET /v1/builds/%s/logs", "GET /v1/builds/%s/artifacts/App.ipa",
		"POST /internal/v1/builds/%s/status", "POST /internal/v1/builds/%s/logs", "POST /internal/v1/builds/%s/heartbeat",
		"GET /internal/v1/builds/%s/job", "GET /internal/v1/builds/%s/source", "PUT /internal/v1/builds/%s/artifacts/App.ipa",
		"PUT /internal/v1/builds/%s/statement",
	} {
		method, path, _ := strings.Cut(call, " ")
		sent := ""
		if method == http.MethodPost {
			sent = body
		}
		id := strings.Repeat("0123456789abcdef", 2)
		for _, no := range []string{"%00", "none", "%FF", id[1:], id + "0", id + "%00", id + "%0A", strings.ToUpper(id), id[1:] + "%2F"} {
			resp := doReq(t, ts, method, fmt.Sprintf(path, no), "api-key-pro", sent, map[string]string{"X-Iogrid-Dispatch-Token": "secret-dispatch-token"})
			if got := decodeBody[map[string]string](t, resp); resp.StatusCode != http.StatusNotFound || got["error"] != "not_found" {
				t.Errorf(call+": %d %v", no, resp.StatusCode, got)
			}
		}
	}
}

// Asking for the state and opening the log are the signs of a customer; the lease ends
// with a call of its own.
func TestLease_Routes(t *testing.T) {
	ts, hooks := newTestServer(t)
	order := strings.Replace(validBody(), "{", `{"lease_secs": 300,`, 1)
	for _, path := range []string{"", "/logs"} {
		id, _ := decodeBody[map[string]any](t, doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", order, nil))["build_id"].(string)
		seen := func() *time.Time {
			b, err := hooks.svc.Get(context.Background(), "ws-pro", id)
			if err != nil {
				t.Fatal(err)
			}
			return b.SeenAt
		}
		if seen() != nil {
			t.Fatal("there was no sign yet")
		}
		if resp := doReq(t, ts, http.MethodGet, "/v1/builds/"+id+path, "api-key-pro", "", nil); resp.StatusCode != http.StatusOK || seen() == nil {
			t.Errorf("GET %q: %d, seen %v", path, resp.StatusCode, seen())
		}
		if v := decodeBody[builds.Build](t, doReq(t, ts, http.MethodGet, "/v1/builds/"+id, "api-key-pro", "", nil)); v.LeaseSecs != 300 {
			t.Errorf("lease_secs = %d", v.LeaseSecs)
		}
		resp := doReq(t, ts, http.MethodDelete, "/v1/builds/"+id+"/lease", "api-key-pro", "", nil)
		if v := decodeBody[builds.Build](t, resp); resp.StatusCode != http.StatusOK || v.LeaseSecs != 0 || v.Status.Terminal() {
			t.Errorf("%d, %+v", resp.StatusCode, v)
		}
	}
}

// Behind a proxy a log stays open for long after its reader is gone.
func TestLease_OpenLogIsNoSign(t *testing.T) {
	ts, hooks := newTestServer(t)
	order := strings.Replace(validBody(), "{", `{"lease_secs": 10,`, 1) // a sign is stored after a second
	id, _ := decodeBody[map[string]any](t, doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", order, nil))["build_id"].(string)
	if resp := doReq(t, ts, http.MethodGet, "/v1/builds/"+id+"/logs", "api-key-pro", "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("log: %d", resp.StatusCode)
	}
	opened, err := hooks.svc.Get(context.Background(), "ws-pro", id)
	if err != nil || opened.SeenAt == nil {
		t.Fatalf("%+v, %v", opened, err)
	}
	time.Sleep(3500 * time.Millisecond) // three rounds of the log
	if b, err := hooks.svc.Get(context.Background(), "ws-pro", id); err != nil || !b.SeenAt.Equal(*opened.SeenAt) {
		t.Errorf("seen %s and %s, %v", opened.SeenAt, b.SeenAt, err)
	}
}

func TestLogs_SSEStream(t *testing.T) {
	ts, hooks := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil)
	var sb map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&sb)
	id, _ := sb["build_id"].(string)

	// Push log lines BEFORE the stream connects; SSE replay should
	// surface them.
	if _, err := hooks.svc.AppendLog(context.Background(), id, "stdout", []string{"alpha", "beta"}); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/builds/"+id+"/logs", nil)
	req.Header.Set("Authorization", "Bearer api-key-pro")
	httpResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get logs: %v", err)
	}
	defer httpResp.Body.Close()
	if got := httpResp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("expected SSE content type, got %s", got)
	}
	// Read a small chunk — the two replayed lines should be in the
	// first read.
	buf := make([]byte, 4096)
	n, _ := httpResp.Body.Read(buf)
	body := string(buf[:n])
	if !strings.Contains(body, `"text":"alpha"`) || !strings.Contains(body, `"text":"beta"`) {
		t.Fatalf("expected replayed lines in SSE body: %s", body)
	}
}

func TestXcodeVersions_Endpoint(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, err := http.Get(ts.URL + "/v1/xcode-versions")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	versions, ok := got["versions"].([]any)
	if !ok || len(versions) == 0 {
		t.Fatalf("expected versions array, got %+v", got)
	}
	if got["default"] != "latest" {
		t.Fatalf("expected default=latest, got %v", got["default"])
	}
	if one, ok := got["any_of"].([]any); !ok || len(one) < 2 || one[0] != got["resolves_to"] {
		t.Errorf("any_of = %v, want %v and more", got["any_of"], got["resolves_to"])
	}
}

func TestStub_BackwardsCompatMountStill(t *testing.T) {
	// The server.Mount entrypoint (no deps) survives so the smoke-test
	// envelope clients (and the proxy-gateway scaffold parity test)
	// don't break when wiring the real handler.
	r := chi.NewRouter()
	server.Mount(r)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "build-gateway") {
		t.Fatalf("expected service name in body, got %s", w.Body.String())
	}
}

// Sanity coverage helpers — keep coverage broad for the auth + webhook
// modules that aren't directly hit by HTTP tests.

func TestAuthHeaders_Extract(t *testing.T) {
	cases := []struct {
		name string
		set  func(*http.Request)
		want string
	}{
		{"bearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer abc") }, "abc"},
		{"x-iogrid", func(r *http.Request) { r.Header.Set("X-Iogrid-Api-Key", "xyz") }, "xyz"},
		{"none", func(_ *http.Request) {}, ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			tc.set(req)
			if got := auth.ExtractAPIKey(req); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestWebhookSig_RoundTrip(t *testing.T) {
	body := []byte(`{"hello":"world"}`)
	sig := webhook.SignBody("supersecret", body)
	if !webhook.VerifySignatureHeader("supersecret", sig, body) {
		t.Fatal("signature verify should succeed")
	}
	if webhook.VerifySignatureHeader("other", sig, body) {
		t.Fatal("signature verify should fail with wrong secret")
	}
}

// Whoever follows a log reads no more of it once the key is ended, while the build goes on.
func TestLogs_EndWithTheKey(t *testing.T) {
	defer server.SetKeyAgain(time.Millisecond)()
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	resp := doReq(t, ts, http.MethodGet, "/v1/builds/"+id+"/logs", "api-key-pro", "", nil)
	line := func(text string) {
		t.Helper()
		if _, err := hooks.svc.AppendLog(t.Context(), id, "stdout", []string{text}); err != nil {
			t.Fatal(err)
		}
	}
	line("before")
	in := bufio.NewReader(resp.Body)
	for text := ""; !strings.Contains(text, "before"); {
		var err error
		if text, err = in.ReadString('\n'); err != nil {
			t.Fatalf("a good key does not follow the log: %v", err)
		}
	}
	hooks.keys.ended.Store("api-key-pro", true)
	over := make(chan string)
	go func() {
		rest, _ := io.ReadAll(in)
		over <- string(rest)
	}()
	select {
	case rest := <-over:
		if strings.Contains(rest, "event: end") {
			t.Errorf("it says that the build has ended: %s", rest)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the log is still open")
	}
	expect(t, ts, http.StatusUnauthorized, "GET", "/v1/builds/"+id+"/logs", "api-key-pro", "", nil)
}

// ensure no goroutine leak in heartbeat path
func TestLogs_HeartbeatCancellation(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil)
	var sb map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&sb)
	id, _ := sb["build_id"].(string)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/v1/builds/%s/logs", ts.URL, id), nil)
	req.Header.Set("Authorization", "Bearer api-key-pro")
	httpResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	cancel()
	io.Copy(io.Discard, httpResp.Body)
	httpResp.Body.Close()
}

// Without a database or an object store there are no links. The page behind one can still read that.
func TestNoInstalls_ThePageReadsIt(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/install-links/lookup", "", `{}`, map[string]string{"Origin": "https://example.org"})
	var refusal struct{ Error string }
	if err := json.NewDecoder(resp.Body).Decode(&refusal); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || refusal.Error != "no_installs" || resp.Header.Get("Access-Control-Allow-Origin") != "https://example.org" {
		t.Errorf("%d %q, %v", resp.StatusCode, refusal.Error, resp.Header)
	}
}
