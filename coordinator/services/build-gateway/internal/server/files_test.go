package server_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
)

// The routes of ADR 0003.

const dispatchToken = "secret-dispatch-token"

func sumOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// expect does a request and returns the body of the answer.
func expect(t *testing.T, ts *httptest.Server, status int, method, path, apiKey, body string, headers map[string]string) (string, http.Header) {
	t.Helper()
	resp := doReq(t, ts, method, path, apiKey, body, headers)
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status {
		t.Fatalf("%s %s: %d, want %d: %s", method, path, resp.StatusCode, status, raw)
	}
	return string(raw), resp.Header
}

func submitted(t *testing.T, ts *httptest.Server, body string) map[string]any {
	t.Helper()
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", body, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("submit: %d", resp.StatusCode)
	}
	return decodeBody[map[string]any](t, resp)
}

func internalHeaders(extra ...string) map[string]string {
	h := map[string]string{"X-Iogrid-Dispatch-Token": dispatchToken}
	for i := 0; i < len(extra); i += 2 {
		h[extra[i]] = extra[i+1]
	}
	return h
}

// emptyZip is an archive without files: only its end, which is 22 bytes long.
func emptyZip() string { return "PK\x05\x06" + strings.Repeat("\x00", 18) }

func TestFiles_FromTheCustomerToTheMacAndBack(t *testing.T) {
	ts, hooks := newTestServer(t)
	got := submitted(t, ts, `{"source":"upload","build_command":"make","artifact_paths":["build/*.ipa"],"secrets":{"TOKEN":"t0ps3cret"}}`)
	id, _ := got["build_id"].(string)
	url, _ := got["source_url"].(string)
	if got["status"] != "awaiting_source" || url != "/v1/builds/"+id+"/source" {
		t.Fatalf("answer = %v", got)
	}
	if strings.Contains(fmt.Sprint(got), "t0ps3cret") {
		t.Fatal("the answer shows a secret")
	}

	const code = "the code"
	app := emptyZip()
	expect(t, ts, 401, "PUT", url, "", code, map[string]string{"X-Iogrid-Sha256": sumOf(code)})
	expect(t, ts, 404, "PUT", url, "api-key-pro-2", code, map[string]string{"X-Iogrid-Sha256": sumOf(code)})
	expect(t, ts, 400, "PUT", url, "api-key-pro", code, nil)
	if b, _ := expect(t, ts, 400, "PUT", url, "api-key-pro", code, map[string]string{"X-Iogrid-Sha256": sumOf("x")}); !strings.Contains(b, "checksum_mismatch") {
		t.Fatalf("wrong checksum: %s", b)
	}
	if b, _ := expect(t, ts, 413, "PUT", url, "api-key-pro", strings.Repeat("x", 1<<20+1), map[string]string{"X-Iogrid-Sha256": sumOf("x")}); !strings.Contains(b, "too_large") {
		t.Fatalf("too large: %s", b)
	}
	if b, _ := expect(t, ts, 202, "PUT", url, "api-key-pro", code, map[string]string{"X-Iogrid-Sha256": strings.ToUpper(sumOf(code))}); !strings.Contains(b, `"dispatched"`) {
		t.Fatalf("the build is not on its way: %s", b)
	}
	if b, _ := expect(t, ts, 409, "PUT", url, "api-key-pro", "y", map[string]string{"X-Iogrid-Sha256": sumOf("y")}); !strings.Contains(b, "other_source") {
		t.Fatalf("another source: %s", b)
	}

	// What workloads-svc fetches for the Mac.
	in := "/internal/v1/builds/" + id
	if b, h := expect(t, ts, 200, "GET", in+"/job", "", "", internalHeaders()); !strings.Contains(b, `"TOKEN":"t0ps3cret"`) || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("job = %s", b)
	}
	if b, h := expect(t, ts, 206, "GET", in+"/source", "", "", internalHeaders("Range", "bytes=4-")); b != "code" || h.Get("X-Iogrid-Sha256") != sumOf(code) {
		t.Fatalf("the rest of the source: %q, %v", b, h)
	}
	expect(t, ts, 400, "PUT", in+"/artifacts/App.ipa", "", app, internalHeaders("X-Iogrid-Sha256", sumOf(app), "X-Iogrid-Given-Back", "x"))
	if b, _ := expect(t, ts, 422, "PUT", in+"/artifacts/App.ipa", "", "no app", internalHeaders("X-Iogrid-Sha256", sumOf("no app"))); !strings.Contains(b, `"error":"package_not_an_app","message":"it is no archive`) {
		t.Fatalf("no archive: %s", b)
	}
	expect(t, ts, 201, "PUT", in+"/artifacts/App.ipa", "", app, internalHeaders("X-Iogrid-Sha256", sumOf(app),
		"X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", "the-mac", "X-Iogrid-Attempt-Id", "the-attempt"))
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"running"}`, internalHeaders())
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"succeeded"}`, internalHeaders())
	expect(t, ts, 409, "PUT", in+"/artifacts/Late.ipa", "", "x", internalHeaders("X-Iogrid-Sha256", sumOf("x")))
	expect(t, ts, 409, "GET", in+"/job", "", "", internalHeaders())
	if keys := hooks.files.Keys("builds/" + id + "/source"); len(keys) != 0 {
		t.Fatalf("the private code is still there: %v", keys)
	}

	b, h := expect(t, ts, 200, "GET", "/v1/builds/"+id+"/artifacts/App.ipa", "api-key-pro", "", nil)
	if b != app || h.Get("X-Iogrid-Sha256") != sumOf(app) || h.Get("Content-Length") != strconv.Itoa(len(app)) ||
		h.Get("Content-Disposition") != `attachment; filename="App.ipa"` || h.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("download: %q, %v", b, h)
	}
	// curl -C -
	if b, h := expect(t, ts, 206, "GET", "/v1/builds/"+id+"/artifacts/App.ipa", "api-key-pro", "", map[string]string{"Range": "bytes=4-"}); b != app[4:] ||
		h.Get("X-Iogrid-Sha256") != sumOf(app) || h.Get("Content-Range") != fmt.Sprintf("bytes 4-%d/%d", len(app)-1, len(app)) {
		t.Fatalf("the rest of the download: %q, %v", b, h)
	}
	expect(t, ts, 404, "GET", "/v1/builds/"+id+"/artifacts/App.ipa", "api-key-pro-2", "", nil)
	if b, _ := expect(t, ts, 404, "GET", "/v1/builds/"+id+"/artifacts/Other", "api-key-pro", "", nil); !strings.Contains(b, "no_such_file") {
		t.Fatalf("a file that is not there: %s", b)
	}
	if b, _ := expect(t, ts, 200, "GET", "/v1/builds/"+id, "api-key-pro", "", nil); strings.Contains(b, "t0ps3cret") ||
		!strings.Contains(b, `"sha256":"`+sumOf(app)) || !strings.Contains(b, `"expires_at"`) || strings.Contains(b, "results/") ||
		!strings.Contains(b, `"build_id":"`+id+`","provider_id":"the-mac","attempt_id":"the-attempt"`) {
		t.Fatalf("build = %s", b)
	}
}

// The customer gets what the Mac has signed, and a word when it has signed nothing. The Mac
// gets the number of the build and the random value of the order, which stand in it.
func TestStatement_OfTheMac(t *testing.T) {
	ts, _ := newTestServer(t)
	order := func(nonce string) string { return strings.Replace(validBody(), "{", `{"nonce": "`+nonce+`",`, 1) }
	for _, wrong := range []string{"too-short", strings.Repeat("a", 129), "with a space in it"} {
		if b, _ := expect(t, ts, 400, "POST", "/v1/builds", "api-key-pro", order(wrong), nil); !strings.Contains(b, "nonce") {
			t.Errorf("nonce %q: %s", wrong, b)
		}
	}
	for _, signs := range []bool{true, false} {
		id, _ := submitted(t, ts, order("Of-this_order-01"))["build_id"].(string)
		in, app := "/internal/v1/builds/"+id, emptyZip()
		from := internalHeaders("X-Iogrid-Sha256", sumOf(app), "X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", "m", "X-Iogrid-Attempt-Id", "a")
		if b, _ := expect(t, ts, 200, "GET", in+"/job", "", "", internalHeaders()); !strings.Contains(b, `"build_id":"`+id+`"`) {
			t.Fatalf("the Mac does not hear the number of the build: %s", b)
		} else if !strings.Contains(b, `"nonce":"Of-this_order-01"`) {
			t.Fatalf("the Mac does not hear the random value of the order: %s", b)
		}
		expect(t, ts, 201, "PUT", in+"/artifacts/App.ipa", "", app, from)
		payload := fmt.Appendf(nil, `{"_type":"https://in-toto.io/Statement/v1","predicateType":"https://slsa.dev/provenance/v1",
			"subject":[{"name":"App.ipa","digest":{"sha256":%q},"annotations":{"size":%d}}],
			"predicate":{"buildDefinition":{"buildType":"https://github.com/iogrid/iogrid/blob/main/docs/adr/0003-ios-build-delivery.md#ios-build-v1"},"runDetails":{"metadata":{"invocationId":"%s/a"}}}}`, sumOf(app), len(app), id)
		raw, err := json.Marshal(builds.Envelope{PayloadType: "application/vnd.in-toto+json", Payload: payload,
			Signatures: []builds.Signature{{KeyID: "SHA256:" + strings.Repeat("a", 43), Sig: make([]byte, 64)}}})
		if err != nil {
			t.Fatal(err)
		}
		expect(t, ts, 401, "PUT", in+"/statement", "api-key-pro", string(raw), nil)
		expect(t, ts, 400, "PUT", in+"/statement", "", "{", from)
		if b, _ := expect(t, ts, 400, "PUT", in+"/statement", "", string(raw), internalHeaders("X-Iogrid-Attempt-Id", "b")); !strings.Contains(b, "another build or attempt") {
			t.Fatalf("of another attempt: %s", b)
		}
		if signs {
			expect(t, ts, 204, "PUT", in+"/statement", "", string(raw), from)
		}
		note := `"statement_note"`
		if b, _ := expect(t, ts, 200, "GET", "/v1/builds/"+id, "api-key-pro", "", nil); strings.Contains(b, note) {
			t.Fatalf("a note before the end: %s", b)
		}
		expect(t, ts, 200, "POST", in+"/status", "", `{"status":"running"}`, internalHeaders())
		expect(t, ts, 200, "POST", in+"/status", "", `{"status":"succeeded"}`, internalHeaders())
		expect(t, ts, 409, "PUT", in+"/statement", "", string(raw), from)
		b, _ := expect(t, ts, 200, "GET", "/v1/builds/"+id, "api-key-pro", "", nil)
		if strings.Contains(b, `"statement":`+string(raw)) != signs || strings.Contains(b, note) == signs {
			t.Fatalf("signed: %v, build = %s", signs, b)
		}
		if b, _ := expect(t, ts, 200, "GET", "/v1/builds", "api-key-pro", "", nil); strings.Contains(b, `"statement`) {
			t.Fatalf("list = %s", b)
		}
		expect(t, ts, 404, "GET", "/v1/builds/"+id, "api-key-pro-2", "", nil)
	}
	// Nothing came back, so there is nothing to sign.
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	in := "/internal/v1/builds/" + id
	if b, _ := expect(t, ts, 200, "GET", in+"/job", "", "", internalHeaders()); strings.Contains(b, "nonce") {
		t.Fatalf("a random value that nobody has sent: %s", b)
	}
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"running"}`, internalHeaders())
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"succeeded"}`, internalHeaders())
	if b, _ := expect(t, ts, 200, "GET", "/v1/builds/"+id, "api-key-pro", "", nil); strings.Contains(b, "statement") {
		t.Fatalf("a note about no files: %s", b)
	}
}

// What a limit answers, so that a Mac and the tool know whether to try again, and that
// the refusal does not take the memory that it is to save.
func TestLimits_Answers(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	in := "/internal/v1/builds/" + id + "/artifacts/App.txt"
	sum := internalHeaders("X-Iogrid-Sha256", sumOf("x"))
	hooks.files.Fail(s3artifact.ErrFull)
	if b, _ := expect(t, ts, 507, "PUT", in, "", "x", sum); !strings.Contains(b, `"store_full"`) || !strings.Contains(b, "costs nothing") {
		t.Errorf("the store is full: %s", b)
	}
	hooks.files.Fail(errors.New("refused"))
	if b, _ := expect(t, ts, 507, "PUT", in, "", "x", sum); !strings.Contains(b, `"store_unavailable"`) || !strings.Contains(b, "costs nothing") {
		t.Errorf("the store is away: %s", b)
	}
	hooks.files.Fail(nil)
	expect(t, ts, 201, "PUT", in, "", "x", sum)
	hooks.files.Fail(errors.New("refused"))
	// A file that is asked for is still there the next time.
	if b, h := expect(t, ts, 503, "GET", "/v1/builds/"+id+"/artifacts/App.txt", "api-key-pro", "", nil); !strings.Contains(b, `"store_unavailable"`) || h.Get("Retry-After") == "" {
		t.Errorf("a result from a store that is away: %s, %v", b, h)
	}
	hooks.files.Fail(nil)

	for _, want := range []int{200, 200, 429} { // follow the log
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/builds/"+id+"/logs", nil)
		req.Header.Set("Authorization", "Bearer api-key-pro")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("a reader of the log: %d, want %d", resp.StatusCode, want)
		}
		if want == 429 {
			if b, _ := io.ReadAll(resp.Body); !strings.Contains(string(b), `"too_many_log_readers"`) || resp.Header.Get("Retry-After") == "" {
				t.Errorf("a third reader: %s, %v", b, resp.Header)
			}
		}
	}

	for n := range 5 {
		// With the default limits: a result may have 500 of 2500 MB.
		answer := submitted(t, ts, validBody())
		warning, _ := answer["warning"].(string)
		if left, _ := answer["room_left_bytes"].(float64); left != 2500<<20-1 || (warning != "") != (n > 2) {
			t.Errorf("order %d: room_left_bytes %v, warning %q", n+2, answer["room_left_bytes"], warning)
		}
	}
	for _, query := range []string{"", "?limit=1000"} {
		if b, _ := expect(t, ts, 200, "GET", "/v1/builds"+query, "api-key-pro", "", nil); !strings.HasSuffix(b, `"count":3}`+"\n") {
			t.Errorf("a list%s: %.300s", query, b)
		}
	}
	for n := 7; ; n++ {
		resp := doReq(t, ts, "POST", "/v1/builds", "api-key-pro", validBody(), nil)
		if resp.StatusCode == http.StatusAccepted && n <= builds.DefaultLimits.OpenBuilds {
			continue
		}
		if n != builds.DefaultLimits.OpenBuilds+1 || resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
			t.Errorf("build %d: %d, %v", n, resp.StatusCode, resp.Header)
		}
		break
	}
}

// Each range would be a read of its own from the store.
func TestDownload_ManyRangesAreOneFile(t *testing.T) {
	ts, _ := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	content := strings.Repeat("0123456789", 100)
	expect(t, ts, 201, "PUT", "/internal/v1/builds/"+id+"/artifacts/App.txt", "", content, internalHeaders("X-Iogrid-Sha256", sumOf(content)))
	for ranges, status := range map[string]int{"bytes=0-0,2-2,4-4": 200, "bytes=10-19": 206} {
		b, h := expect(t, ts, status, "GET", "/v1/builds/"+id+"/artifacts/App.txt", "api-key-pro", "", map[string]string{"Range": ranges})
		if want := map[int]string{200: content, 206: "0123456789"}[status]; b != want || strings.Contains(h.Get("Content-Type"), "multipart") {
			t.Errorf("%s: %d bytes as %s", ranges, len(b), h.Get("Content-Type"))
		}
	}
}

func TestErrors_DoNotShowOurInside(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, `{"source":"upload","build_command":"make"}`)["build_id"].(string)
	hooks.files.Fail(errors.New("dial tcp 10.0.0.7:8333: refused"))
	b, _ := expect(t, ts, 507, "PUT", "/v1/builds/"+id+"/source", "api-key-pro", "x", map[string]string{"X-Iogrid-Sha256": sumOf("x")})
	if strings.Contains(b, "10.0.0.7") {
		t.Fatalf("answer = %s", b)
	}
}

// The server has no time limit for a request any more, because files take long. A
// customer who stops sending must not keep the connection, and a slot, for ever.
func TestFiles_ASilentSenderIsCutOff(t *testing.T) {
	defer server.SetIdleLimit(200 * time.Millisecond)()
	ts, _ := newTestServer(t)
	id, _ := submitted(t, ts, `{"source":"upload","build_command":"make"}`)["build_id"].(string)
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "PUT /v1/builds/%s/source HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer api-key-pro\r\n"+
		"X-Iogrid-Sha256: %s\r\nContent-Length: 100\r\n\r\nonly this", id, sumOf("x"))
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.Contains(line, " 400 ") {
		t.Fatalf("answer = %q, %v", line, err)
	}
}

// The log goes on where a lost connection left it, from any replica, and says how
// the build ended.
func TestLogs_ResumeAndEnd(t *testing.T) {
	ts, hooks := newTestServer(t)
	id, _ := submitted(t, ts, validBody())["build_id"].(string)
	ctx := context.Background()
	if _, err := hooks.svc.AppendLog(ctx, id, "stdout", []string{"one", "two"}); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/builds/"+id+"/logs", nil)
	req.Header.Set("Authorization", "Bearer api-key-pro")
	req.Header.Set("Last-Event-ID", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	go func() {
		time.Sleep(300 * time.Millisecond) // the client is connected by now
		_, _ = hooks.svc.AppendLog(ctx, id, "stderr", []string{"three"})
		_, _ = hooks.svc.UpdateStatus(ctx, id, builds.StatusFailed, "", "", 65)
	}()
	raw, err := io.ReadAll(resp.Body) // ends by itself
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, `"one"`) || !strings.Contains(s, "id: 2\nevent: log\n") || !strings.Contains(s, `"three"`) ||
		!strings.HasSuffix(s, "event: end\ndata: {\"status\":\"failed\",\"exit_code\":65}\n\n") {
		t.Fatalf("log = %s", s)
	}
}
