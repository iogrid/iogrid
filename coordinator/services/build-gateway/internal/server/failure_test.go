package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// The files of a build whose command has failed, from the Mac to the customer, and what the
// customer reads about such a build.
func TestOnFailure_FromTheMacToTheCustomer(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, strings.Replace(validBody(), "{", `{"artifact_paths_on_failure":["logs/**"],`, 1))["build_id"].(string)
	in, out := "/internal/v1/builds/"+id, "/v1/builds/"+id
	if b, _ := expect(t, ts, 200, "GET", in+"/job", "", "", internalHeaders()); !strings.Contains(b, `"artifact_paths_on_failure":["logs/**"]`) {
		t.Fatalf("job = %s", b)
	}
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"running"}`, internalHeaders())
	from := internalHeaders("X-Iogrid-Sha256", sumOf("it broke"), "X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", "m", "X-Iogrid-Attempt-Id", "a")
	expect(t, ts, 401, "PUT", in+"/artifacts-on-failure/run.log", "api-key-pro", "it broke", nil)
	expect(t, ts, 201, "PUT", in+"/artifacts-on-failure/run.log", "", "it broke", from)
	if b, _ := expect(t, ts, 200, "GET", out, "api-key-pro", "", nil); strings.Contains(b, "statement") {
		t.Errorf("a note before the end: %s", b)
	}
	hooks.disp.SetState(id, workloadclient.State{Status: "failed", ExitCode: 65, ProviderID: "m", Failure: "command", Measured: `{"xcode":"26.5"}`})
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"failed","exit_code":65}`, internalHeaders())

	b, _ := expect(t, ts, 200, "GET", out, "api-key-pro", "", nil)
	var got struct {
		Status    string `json:"status"`
		ExitCode  int    `json:"exit_code"`
		Failure   string `json:"failure"`
		Artifacts []any  `json:"artifacts"`
		OnFailure []struct {
			Name   string `json:"name"`
			SHA256 string `json:"sha256"`
		} `json:"artifacts_on_failure"`
		Measured map[string]any `json:"measured"`
	}
	if err := json.Unmarshal([]byte(b), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" || got.ExitCode != 65 || got.Failure != "command" || len(got.Artifacts) != 0 || got.Measured["xcode"] != "26.5" ||
		len(got.OnFailure) != 1 || got.OnFailure[0].Name != "run.log" || got.OnFailure[0].SHA256 != sumOf("it broke") {
		t.Fatalf("build = %s", b)
	}
	file := out + "/artifacts-on-failure/run.log"
	if b, h := expect(t, ts, 200, "GET", file, "api-key-pro", "", nil); b != "it broke" || h.Get("X-Iogrid-Sha256") != sumOf(b) ||
		h.Get("Content-Disposition") != `attachment; filename="run.log"` || h.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("download: %q, %v", b, h)
	}
	if b, _ := expect(t, ts, 206, "GET", file, "api-key-pro", "", map[string]string{"Range": "bytes=3-"}); b != "broke" {
		t.Fatalf("the rest of the download: %q", b)
	}
	expect(t, ts, 401, "GET", file, "", "", nil)
	expect(t, ts, 404, "GET", file, "api-key-pro-2", "", nil)
	expect(t, ts, 404, "GET", out+"/artifacts/run.log", "api-key-pro", "", nil)
	// This Mac has not signed them, and the customer reads that.
	if !strings.Contains(b, `"statement_note":"the Mac has not signed what it returned; if its program can do that and has reported the end of the build, the log says why"`) || strings.Contains(b, `"statement":`) {
		t.Errorf("build = %s", b)
	}
}

// An older tool orders without the new fields and an older Mac reports without them. Both read
// what they have read before, and nothing that they have not asked for.
func TestOnFailure_OlderToolAndOlderMac(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	in, out := "/internal/v1/builds/"+id, "/v1/builds/"+id
	same := func(path, apiKey string, headers map[string]string) {
		t.Helper()
		b, _ := expect(t, ts, 200, "GET", path, apiKey, "", headers)
		for _, word := range []string{"on_failure", `"failure"`, `"measured"`, "Idempotency"} {
			if strings.Contains(b, word) {
				t.Errorf("GET %s has %s: %s", path, word, b)
			}
		}
	}
	same(out, "api-key-pro", nil)
	same(in+"/job", "", internalHeaders())
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"running"}`, internalHeaders())
	hooks.disp.SetState(id, workloadclient.State{Status: "failed", ExitCode: 1, ProviderID: "m"})
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"failed","exit_code":1}`, internalHeaders())
	same(out, "api-key-pro", nil)
}

// The same key gives the same build, so an order can be sent until there is an answer.
func TestSubmit_IdempotencyKey(t *testing.T) {
	ts, hooks := newTestServer(t)
	order := func(status int, apiKey, body string, key ...string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/builds", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		for _, k := range key {
			req.Header.Add("Idempotency-Key", k)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatalf("%d, want %d: %s, %v", resp.StatusCode, status, raw, err)
		}
		return string(raw)
	}
	id := func(answer string) string {
		var a struct {
			ID string `json:"build_id"`
		}
		if err := json.Unmarshal([]byte(answer), &a); err != nil || a.ID == "" {
			t.Fatalf("answer = %s", answer)
		}
		return a.ID
	}
	first := id(order(202, "api-key-pro", validBody(), "k-1"))
	// Not the bytes count but what they say.
	if again := id(order(202, "api-key-pro", strings.ReplaceAll(validBody(), "\n", " "), "k-1")); again != first {
		t.Errorf("another build: %s and %s", first, again)
	}
	other := strings.Replace(validBody(), "archive", "test", 1)
	if b := order(422, "api-key-pro", other, "k-1"); !strings.Contains(b, `"error":"idempotency_key_reused"`) || !strings.Contains(b, `"field":"Idempotency-Key"`) {
		t.Errorf("another order: %s", b)
	}
	if id(order(202, "api-key-pro-2", other, "k-1")) == first || id(order(202, "api-key-pro", validBody())) == first {
		t.Error("another customer, or no key, and the same build")
	}
	for _, keys := range [][]string{{""}, {"a", "b"}, {"with a space"}} {
		if b := order(400, "api-key-pro", validBody(), keys...); !strings.Contains(b, `"error":"validation_failed"`) || !strings.Contains(b, `"field":"Idempotency-Key"`) {
			t.Errorf("%q: %s", keys, b)
		}
	}
	if n := len(hooks.disp.Submissions()); n != 3 {
		t.Errorf("%d builds were submitted, want 3", n)
	}
}

// A refusal has a code that stays, and names what is wrong.
func TestSubmit_RefusalNamesTheField(t *testing.T) {
	ts, _ := newTestServer(t)
	with := func(field string) string { return strings.Replace(validBody(), "{", "{"+field+",", 1) }
	for body, want := range map[string][2]string{
		with(`"artifact_paths_on_failure":["/etc"]`): {"validation_failed", "artifact_paths_on_failure"},
		with(`"artifact_paths":["../x"]`):            {"validation_failed", "artifact_paths"},
		with(`"timeout_secs":1`):                     {"validation_failed", "timeout_secs"},
		with(`"timeout_secs":"long"`):                {"invalid_body", "timeout_secs"},
		with(`"of_tomorrow":1`):                      {"invalid_body", "of_tomorrow"},
	} {
		b, _ := expect(t, ts, 400, "POST", "/v1/builds", "api-key-pro", body, nil)
		if !strings.Contains(b, `"error":"`+want[0]+`"`) || !strings.Contains(b, `"field":"`+want[1]+`"`) {
			t.Errorf("%s: %s", want[1], b)
		}
	}
	if b, _ := expect(t, ts, 400, "POST", "/v1/builds", "api-key-pro", "{", nil); strings.Contains(b, `"field"`) {
		t.Errorf("no JSON: %s", b)
	}
	b, _ := expect(t, ts, 403, "POST", "/v1/builds", "api-key-free", with(`"webhook_url":"https://example.com/hook","webhook_secret":"0123456789abcdef"`), nil)
	if !strings.Contains(b, `"error":"plan_required"`) || !strings.Contains(b, `"field":"webhook_url"`) {
		t.Errorf("a webhook for the free plan: %s", b)
	}
}
