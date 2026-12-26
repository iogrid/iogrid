//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
)

// The secrets of the processes below, and the only Mac.
const (
	apiKey, serviceToken, dispatchToken = "an-api-key-with-many-characters", "the-service-token", "the-dispatch-token"
	mac                                 = "00000000-0000-4000-8000-000000000001"
	workspace                           = "00000000-0000-4000-8000-000000000002" // it pays, so it is a UUID
)

// pod is a process of this program as in production.
type pod struct {
	*testing.T
	url  string
	id   int
	log  *bytes.Buffer
	stop func() error // returns how it ended
}

// ledger is billing-svc for a customer who can pay: each hold is good, and is charged one minute.
func ledger(w http.ResponseWriter, r *http.Request) {
	const hold = `{"price_per_minute":"500000000","reserved":"%d","reserved_minutes":%d,"charged":"%d","charged_minutes":%d}`
	of, ok := strings.CutPrefix(r.URL.Path, "/v1/credit/holds/")
	switch _, step, _ := strings.Cut(of, "/"); {
	case !ok || r.Header.Get("Authorization") != "Bearer "+serviceToken:
		http.NotFound(w, r)
	case r.Method == http.MethodGet:
		_, _ = io.WriteString(w, `{"good":true}`)
	case step == "close":
		_, _ = fmt.Fprintf(w, hold, 0, 0, 500_000_000, 1)
	default:
		_, _ = fmt.Fprintf(w, hold, 5_000_000_000, 10, 0, 0)
	}
}

// startPods starts them with a PostgreSQL and an S3 server. Only what knows the Macs and the
// ledger are stand-ins.
func startPods(t *testing.T, number int, env ...string) []pod {
	t.Helper()
	dsn, s3 := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL"), os.Getenv("BUILD_GATEWAY_TEST_S3_ENDPOINT")
	if dsn == "" || s3 == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL and BUILD_GATEWAY_TEST_S3_ENDPOINT are not both set")
	}
	macs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/v1/providers/"+mac+"/build-trust" || r.Header.Get("Authorization") != "Bearer "+serviceToken {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"trusted":true,"owner_user_id":"x","trusted_at":"2026-01-02T03:04:05.678901Z","trusted_by":"y"}`)
	}))
	t.Cleanup(macs.Close)
	billing := httptest.NewServer(http.HandlerFunc(ledger))
	t.Cleanup(billing.Close)
	program := filepath.Join(t.TempDir(), "build-gateway")
	args := []string{"build", "-o", program}
	if raceEnabled {
		args = append(args, "-race")
	}
	if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var pods []pod
	for range number {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		cmd := exec.Command(program)
		log := &bytes.Buffer{}
		cmd.Stdout, cmd.Stderr = log, log
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LISTEN_ADDR=" + address, "DATABASE_URL=" + dsn, "GOMEMLIMIT=400MiB",
			"BUILD_GATEWAY_S3_ENDPOINT=" + s3, "BUILD_GATEWAY_S3_REGION=us-east-1", "BUILD_GATEWAY_S3_BUCKET=builds",
			"BUILD_GATEWAY_S3_ACCESS_KEY_ID=test", "BUILD_GATEWAY_S3_SECRET_ACCESS_KEY=test-secret",
			"BUILD_GATEWAY_STATIC_API_KEY=" + apiKey, "BUILD_GATEWAY_STATIC_WORKSPACE=" + workspace, "BUILD_GATEWAY_DISPATCH_TOKEN=" + dispatchToken,
			"IOGRID_SERVICE_TOKEN=" + serviceToken, "PROVIDERS_SVC_URL=" + macs.URL, "BILLING_SVC_URL=" + billing.URL, "BUILD_GATEWAY_INSTALL_BASE_URL=https://example.org",
			"GORACE=halt_on_error=1"}, env...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		p := pod{t, "http://" + address, cmd.Process.Pid, log, sync.OnceValue(func() error { _ = cmd.Process.Signal(syscall.SIGTERM); return cmd.Wait() })}
		t.Cleanup(func() { _ = p.stop() })
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if resp, err := http.Get(p.url + "/readyz"); err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
			}
			if time.Now().After(deadline) {
				_ = p.stop()
				t.Fatalf("it does not start: %s", log)
			}
		}
		pods = append(pods, p)
	}
	return pods
}

// call returns the status and the body. key is sent as in "Authorization: Bearer".
func (p pod) call(method, path, key string, body []byte, headers ...string) (int, []byte, http.Header) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, p.url+path, bytes.NewReader(body))
	if err != nil {
		p.Error(err)
		return 0, nil, nil
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.Error(err)
		return 0, nil, nil
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		p.Error(err)
	}
	return resp.StatusCode, raw, resp.Header
}

func (p pod) must(status int, method, path, key string, body []byte, headers ...string) map[string]any {
	p.Helper()
	got, raw, _ := p.call(method, path, key, body, headers...)
	if got != status {
		p.Fatalf("%s %s: %d, want %d: %.500s", method, path, got, status, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// build is one that has succeeded and returned these results.
func (p pod) build(results map[string][]byte) string {
	p.Helper()
	id := fmt.Sprint(p.must(202, "POST", "/v1/builds", apiKey, []byte(`{"git_url":"https://example.org/app.git","git_ref":"main","build_command":"make","artifact_paths":["build/*"]}`))["build_id"])
	in := "/internal/v1/builds/" + id
	p.must(200, "POST", in+"/status", "", []byte(`{"status":"running","provider_id":"`+mac+`"}`), "X-Iogrid-Dispatch-Token", dispatchToken)
	for name, content := range results {
		sum := sha256.Sum256(content)
		p.must(201, "PUT", in+"/artifacts/"+name, "", content, "X-Iogrid-Dispatch-Token", dispatchToken,
			"X-Iogrid-Sha256", hex.EncodeToString(sum[:]), "X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", mac, "X-Iogrid-Attempt-Id", "a")
	}
	p.must(200, "POST", in+"/status", "", []byte(`{"status":"succeeded","provider_id":"`+mac+`"}`), "X-Iogrid-Dispatch-Token", dispatchToken)
	return id
}

// staysSmall fails if the process has ever taken more than 300 MB. Its pod has 512.
func (p pod) staysSmall(what string) {
	p.Helper()
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", p.id))
	if err != nil {
		p.Log("the memory is not measured: ", err) // not on Linux
		return
	}
	_, peak, _ := strings.Cut(string(status), "VmHWM:")
	kb, _ := strconv.Atoi(strings.Fields(peak)[0])
	p.Logf("process %d: at most %d MB, %s", p.id, kb>>10, what)
	if kb>>10 > 300 && !raceEnabled {
		p.Errorf("process %d has taken %d MB", p.id, kb>>10)
	}
}

// reference is that of the link in an answer.
func reference(t *testing.T, answer map[string]any) string {
	t.Helper()
	ref, ok := strings.CutPrefix(fmt.Sprint(answer["link"]), "https://example.org/install/b#")
	if !ok || len(ref) != 43 {
		t.Fatalf("answer: %v", answer)
	}
	return ref
}

// The whole way of an app, from the end of its build to an iPhone (ADR 0005), with two processes.
func TestInstall_TheWholeWay(t *testing.T) {
	pods := startPods(t, 2)
	one, two := pods[0], pods[1]

	// The build: 60 MB that cannot be packed, so several parts in the store.
	size := 60
	if v := os.Getenv("BUILD_GATEWAY_TEST_APP_MB"); v != "" {
		size, _ = strconv.Atoi(v)
	}
	film := make([]byte, size<<20)
	_, _ = rand.Read(film)
	id := one.build(map[string][]byte{"Demo.xcarchive.zip": apptest.Archive("My Demo", "org.example.demo", "1.0", map[string][]byte{"film.mov": film})})

	// The link, and a look at it from the other process.
	ref := reference(t, one.must(201, "POST", "/v1/builds/"+id+"/install-links", apiKey, nil))
	body := []byte(`{"reference":"` + ref + `"}`)
	if got := two.must(200, "POST", "/v1/install-links/lookup", "", body); got["name"] != "My Demo" || got["usable"] != true {
		t.Fatalf("look: %v", got)
	}

	// Two iPhones use it at the same moment, one at each process.
	var status [2]int
	var bodies [2][]byte
	start := make(chan struct{})
	var both sync.WaitGroup
	for i := range status {
		both.Go(func() {
			<-start
			status[i], bodies[i], _ = pods[i].call("POST", "/v1/installs", "", body)
		})
	}
	close(start)
	both.Wait()
	won := 0
	if status[1] == 201 {
		won = 1
	}
	if status[won] != 201 || status[1-won] != 410 || !strings.Contains(string(bodies[1-won]), `"link_used"`) {
		t.Fatalf("the two get %v: %s", status, bodies[1-won])
	}
	var installed struct {
		Key       string `json:"installation_key"`
		Mark      string `json:"maker_mark"`
		Statement struct {
			SHA256 string
			Size   int64
		}
	}
	if err := json.Unmarshal(bodies[won], &installed); err != nil {
		t.Fatal(err)
	}

	// The file, in two pieces, the second one from the other process.
	const half = 31_234_567
	path := "/v1/installs/current/app?sha256=" + installed.Statement.SHA256
	got, first, _ := one.call("GET", path, installed.Key, nil, "Range", fmt.Sprintf("bytes=0-%d", half-1))
	if got != 206 || len(first) != half {
		t.Fatalf("the first piece: %d, %d bytes", got, len(first))
	}
	got, rest, h := two.call("GET", path, installed.Key, nil, "Range", fmt.Sprintf("bytes=%d-", half), "If-Range", `"`+installed.Statement.SHA256+`"`)
	if got != 206 || h.Get("ETag") != `"`+installed.Statement.SHA256+`"` {
		t.Fatalf("the rest: %d, %v", got, h)
	}
	sum := sha256.Sum256(append(first, rest...))
	if hex.EncodeToString(sum[:]) != installed.Statement.SHA256 || int64(len(first)+len(rest)) != installed.Statement.Size || len(first)+len(rest) < len(film) {
		t.Errorf("%d and %d bytes are not the file with %d", len(first), len(rest), installed.Statement.Size)
	}

	// It is on the iPhone. A week later the helper asks before it renews, and then the app goes.
	const current, events = "/v1/installs/current", "/v1/installs/events"
	for i, event := range []string{"installed", "renewed"} {
		got := pods[i].must(200, "GET", current, installed.Key, nil)
		app, _ := got["installed"].(map[string]any)
		if statement, _ := app["statement"].(map[string]any); got["kind"] != "own" || app["name"] != "My Demo" || statement["sha256"] != installed.Statement.SHA256 {
			t.Errorf("what is installed: %v", got)
		}
		pods[i].must(204, "POST", events, installed.Key, []byte(`{"event":"`+event+`","sha256":"`+installed.Statement.SHA256+`"}`))
	}
	for _, p := range pods {
		p.must(204, "DELETE", current, installed.Key, nil)
	}
	two.must(401, "GET", current, installed.Key, nil)
	one.must(401, "GET", path, installed.Key, nil)

	for _, p := range pods {
		p.staysSmall(fmt.Sprintf("with an app of %d MB", size))
	}

	// Both end as they should, and neither has written down a secret.
	for i, p := range pods {
		if err := p.stop(); err != nil {
			t.Errorf("process %d: %v\n%s", i, err, p.log)
		}
		for what, secret := range map[string]string{"the reference": ref, "the key": installed.Key, "the mark": installed.Mark, "the API key": apiKey, "a token": serviceToken} {
			if len(secret) < 10 || strings.Contains(p.log.String(), secret) {
				t.Errorf("process %d has written down %s", i, what)
			}
		}
	}
	if !strings.Contains(one.log.String(), "the file for an iPhone is ready") {
		t.Errorf("the log says nothing: %s", one.log)
	}
}

// What a build returns is read for callers without an account, many at once. Here it is as much
// as a build can return, and the process has one processor, as in its pod.
func TestInstall_ALotFromABuild(t *testing.T) {
	p := startPods(t, 1, "GOMAXPROCS=1")[0]
	rights := func(first, n, letters int) []byte {
		var all []string
		for i := range n {
			all = append(all, fmt.Sprintf("r%0*d", letters-1, first+i), "<true/>")
		}
		return []byte(apptest.List(all...))
	}
	at32 := func(status int, method, path, key string, body []byte) {
		t.Helper()
		var all sync.WaitGroup
		for range 32 {
			all.Go(func() {
				if got, raw, _ := p.call(method, path, key, body); got != status {
					t.Errorf("%s: %d, want %d: %.200s", path, got, status, raw)
				}
			})
		}
		all.Wait()
	}

	// 48 files with 45,000 rights in each.
	results := map[string][]byte{"Demo.xcarchive.zip": apptest.Archive("Demo", "org.example.demo", "1.0", nil)}
	for i := range 48 {
		results[fmt.Sprintf("r%d.entitlements", i)] = rights(i*45000, 45000, 9)
	}
	if got := p.must(422, "POST", "/v1/builds/"+p.build(results)+"/install-links", apiKey, nil); got["error"] != "package_too_many_rights" {
		t.Errorf("48 files: %v", got)
	}
	// One of them alone is short enough to be read, and still has too many.
	one := map[string][]byte{"Demo.xcarchive.zip": results["Demo.xcarchive.zip"], "Demo.entitlements": rights(0, 38000, 9)}
	if got := p.must(422, "POST", "/v1/builds/"+p.build(one)+"/install-links", apiKey, nil); got["error"] != "package_too_many_rights" {
		t.Errorf("one file: %v", got)
	}
	p.staysSmall("with too many rights")

	// As many as there may be.
	one["Demo.entitlements"] = rights(0, 500, 131)
	ref := reference(t, p.must(201, "POST", "/v1/builds/"+p.build(one)+"/install-links", apiKey, nil))
	body := []byte(`{"reference":"` + ref + `"}`)
	at32(200, "POST", "/v1/install-links/lookup", "", body)
	key := fmt.Sprint(p.must(201, "POST", "/v1/installs", "", body)["installation_key"])
	at32(410, "POST", "/v1/installs", "", body)
	at32(200, "GET", "/v1/installs/current/app", key, nil)
	at32(200, "GET", "/v1/installs/current/rights", key, nil)
	at32(200, "GET", "/v1/installs/current", key, nil)
	at32(204, "DELETE", "/v1/installs/current", key, nil)
	p.staysSmall("with 500 rights and 32 callers at once")
}
