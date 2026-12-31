package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// What an AI agent reads that orders builds: the end of a log as text, the errors of a failed build,
// and the build as soon as its status changes.

func TestLogs_TheLastLinesAsText(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	logs := "/v1/builds/" + id + "/logs"
	if b, _ := expect(t, ts, 200, "GET", logs+"?format=text", "api-key-pro", "", nil); b != "" {
		t.Errorf("no line yet: %q", b)
	}
	var lines []string
	for range 301 {
		lines = append(lines, "x")
	}
	if _, err := hooks.svc.AppendLog(context.Background(), id, "stdout", append(lines, "<b>one</b>", "two")); err != nil {
		t.Fatal(err)
	}
	b, h := expect(t, ts, 200, "GET", logs+"?format=text&tail=2", "api-key-pro", "", nil)
	if b != "<b>one</b>\ntwo\n" || h.Get("Content-Type") != "text/plain; charset=utf-8" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("the last two: %q, %v", b, h)
	}
	if b, _ := expect(t, ts, 200, "GET", logs+"?format=text", "api-key-pro", "", nil); strings.Count(b, "\n") != 300 {
		t.Errorf("%d lines when none are named", strings.Count(b, "\n"))
	}
	if b, _ := expect(t, ts, 200, "GET", logs+"?format=text&tail=2000", "api-key-pro", "", nil); strings.Count(b, "\n") != 303 {
		t.Errorf("%d lines of all", strings.Count(b, "\n"))
	}
	for query, field := range map[string]string{
		"?format=text&tail=0": "tail", "?format=text&tail=2001": "tail", "?format=text&tail=": "tail", "?format=text&tail=1.5": "tail",
		"?format=json": "format", "?format=": "format", "?tail=5": "tail",
	} {
		if b, _ := expect(t, ts, 400, "GET", logs+query, "api-key-pro", "", nil); !strings.Contains(b, `"field":"`+field+`"`) {
			t.Errorf("%s: %s", query, b)
		}
	}
	expect(t, ts, 404, "GET", logs+"?format=text", "api-key-pro-2", "", nil)
	expect(t, ts, 401, "GET", logs+"?format=text", "", "", nil)
}

func TestGetBuild_Errors(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	in, out := "/internal/v1/builds/"+id, "/v1/builds/"+id
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"running"}`, internalHeaders())
	if _, err := hooks.svc.AppendLog(context.Background(), id, "stdout", []string{"App/V.swift:12:3: error: no x", "** BUILD FAILED **"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := expect(t, ts, 200, "GET", out, "api-key-pro", "", nil); strings.Contains(b, `"errors"`) {
		t.Errorf("while it runs: %s", b)
	}
	hooks.disp.SetState(id, workloadclient.State{Status: "failed", ExitCode: 65, ProviderID: "m", Failure: "command"})
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"failed","exit_code":65}`, internalHeaders())
	const want = `"errors":[{"text":"error: no x","file":"App/V.swift","line":12},{"text":"** BUILD FAILED **"}]`
	if b, _ := expect(t, ts, 200, "GET", out, "api-key-pro", "", nil); !strings.Contains(b, want) {
		t.Errorf("build = %s", b)
	}
	if b, _ := expect(t, ts, 200, "GET", "/v1/builds", "api-key-pro", "", nil); strings.Contains(b, `"errors"`) {
		t.Errorf("list = %s", b)
	}
}

func TestGetBuild_WaitsForAnotherStatus(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	path := "/v1/builds/" + id
	type answer struct {
		status int
		build  string
		after  time.Duration
	}
	ask := func(query string) <-chan answer {
		out := make(chan answer, 1)
		begun := time.Now()
		go func() {
			req, _ := http.NewRequest("GET", ts.URL+path+query, nil)
			req.Header.Set("Authorization", "Bearer api-key-pro")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				close(out)
				return
			}
			defer resp.Body.Close()
			var b struct{ Status, Error string }
			_ = json.NewDecoder(resp.Body).Decode(&b)
			out <- answer{resp.StatusCode, b.Status + b.Error, time.Since(begun)}
		}()
		return out
	}

	if got := <-ask("?wait=1"); got.status != 200 || got.build != "dispatched" || got.after < time.Second || got.after > 3*time.Second {
		t.Errorf("nothing changes: %+v", got)
	}

	// Two may wait at once here; the third hears so.
	waiting := []<-chan answer{ask("?wait=60"), ask("?wait=60")}
	time.Sleep(300 * time.Millisecond)
	if got := <-ask("?wait=60"); got.status != 429 || got.build != "too_many_log_readers" {
		t.Errorf("the third: %+v", got)
	}
	if got := <-ask(""); got.status != 200 || got.build != "dispatched" || got.after > time.Second {
		t.Errorf("who does not wait needs no place: %+v", got)
	}
	expect(t, ts, 200, "POST", "/internal"+path+"/status", "", `{"status":"running"}`, internalHeaders())
	for _, w := range waiting {
		if got := <-w; got.status != 200 || got.build != "running" || got.after > 5*time.Second {
			t.Errorf("it runs: %+v", got)
		}
	}

	w := ask("?wait=60")
	time.Sleep(300 * time.Millisecond)
	if _, err := hooks.svc.UpdateStatus(context.Background(), id, builds.StatusSucceeded, "", "", 0); err != nil {
		t.Fatal(err)
	}
	if got := <-w; got.build != "succeeded" || got.after > 5*time.Second {
		t.Errorf("it ends: %+v", got)
	}
	if got := <-ask("?wait=60"); got.build != "succeeded" || got.after > time.Second {
		t.Errorf("a build that has ended: %+v", got)
	}

	for _, wrong := range []string{"0", "61", "-1", "x", ""} {
		if b, _ := expect(t, ts, 400, "GET", path+"?wait="+wrong, "api-key-pro", "", nil); !strings.Contains(b, `"field":"wait"`) {
			t.Errorf("wait=%s: %s", wrong, b)
		}
	}
	expect(t, ts, 404, "GET", path+"?wait=60", "api-key-pro-2", "", nil)
}
