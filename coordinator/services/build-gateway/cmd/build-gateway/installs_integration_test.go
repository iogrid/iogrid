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

// The whole way of an app, from the end of its build to an iPhone (ADR 0005): two processes of
// this program as in production, a PostgreSQL and an S3 server. Only what knows the Macs is a
// stand-in.
func TestInstall_TheWholeWay(t *testing.T) {
	dsn, s3 := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL"), os.Getenv("BUILD_GATEWAY_TEST_S3_ENDPOINT")
	if dsn == "" || s3 == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL and BUILD_GATEWAY_TEST_S3_ENDPOINT are not both set")
	}
	const (
		apiKey, serviceToken, dispatchToken = "an-api-key-with-many-characters", "the-service-token", "the-dispatch-token"
		mac                                 = "00000000-0000-4000-8000-000000000001"
	)
	macs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/v1/providers/"+mac+"/build-trust" || r.Header.Get("Authorization") != "Bearer "+serviceToken {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"trusted":true,"owner_user_id":"x","trusted_at":"2026-01-02T03:04:05.678901Z","trusted_by":"y"}`)
	}))
	defer macs.Close()

	program := filepath.Join(t.TempDir(), "build-gateway")
	args := []string{"build", "-o", program}
	if raceEnabled {
		args = append(args, "-race")
	}
	if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var pods [2]string
	var ids [2]int
	var logs [2]*bytes.Buffer
	var ended [2]func() error
	for i := range pods {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		cmd := exec.Command(program)
		logs[i] = &bytes.Buffer{}
		cmd.Stdout, cmd.Stderr = logs[i], logs[i]
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LISTEN_ADDR=" + address, "DATABASE_URL=" + dsn, "GOMEMLIMIT=400MiB",
			"BUILD_GATEWAY_S3_ENDPOINT=" + s3, "BUILD_GATEWAY_S3_REGION=us-east-1", "BUILD_GATEWAY_S3_BUCKET=builds",
			"BUILD_GATEWAY_S3_ACCESS_KEY_ID=test", "BUILD_GATEWAY_S3_SECRET_ACCESS_KEY=test-secret",
			"BUILD_GATEWAY_STATIC_API_KEY=" + apiKey, "BUILD_GATEWAY_STATIC_WORKSPACE=ada", "BUILD_GATEWAY_DISPATCH_TOKEN=" + dispatchToken,
			"IOGRID_SERVICE_TOKEN=" + serviceToken, "PROVIDERS_SVC_URL=" + macs.URL, "BUILD_GATEWAY_INSTALL_BASE_URL=https://example.org",
			"GORACE=halt_on_error=1"}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pods[i], ids[i] = "http://"+address, cmd.Process.Pid
		var once sync.Once
		var result error
		ended[i] = func() error {
			once.Do(func() { _ = cmd.Process.Signal(syscall.SIGTERM); result = cmd.Wait() })
			return result
		}
		defer func() { _ = ended[i]() }()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if resp, err := http.Get(pods[i] + "/readyz"); err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
			}
			if time.Now().After(deadline) {
				_ = ended[i]()
				t.Fatalf("it does not start: %s", logs[i])
			}
		}
	}
	// call returns the status and the body. key is sent as in "Authorization: Bearer".
	call := func(pod int, method, path, key string, body []byte, headers ...string) (int, []byte, http.Header) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, method, pods[pod]+path, bytes.NewReader(body))
		if err != nil {
			t.Error(err)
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
			t.Error(err)
			return 0, nil, nil
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Error(err)
		}
		return resp.StatusCode, raw, resp.Header
	}
	must := func(status, pod int, method, path, key string, body []byte, headers ...string) map[string]any {
		t.Helper()
		got, raw, _ := call(pod, method, path, key, body, headers...)
		if got != status {
			t.Fatalf("%s %s: %d, want %d: %.500s", method, path, got, status, raw)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}

	// The build: 60 MB that cannot be packed, so several parts in the store.
	size := 60
	if v := os.Getenv("BUILD_GATEWAY_TEST_APP_MB"); v != "" {
		size, _ = strconv.Atoi(v)
	}
	film := make([]byte, size<<20)
	_, _ = rand.Read(film)
	app := apptest.Archive("My Demo", "org.example.demo", "1.0", map[string][]byte{"film.mov": film})
	sum := sha256.Sum256(app)
	id := fmt.Sprint(must(202, 0, "POST", "/v1/builds", apiKey, []byte(`{"git_url":"https://example.org/app.git","git_ref":"main","build_command":"make","artifact_paths":["build/*"]}`))["build_id"])
	in := "/internal/v1/builds/" + id
	must(200, 0, "POST", in+"/status", "", []byte(`{"status":"running","provider_id":"`+mac+`"}`), "X-Iogrid-Dispatch-Token", dispatchToken)
	must(201, 1, "PUT", in+"/artifacts/Demo.xcarchive.zip", "", app, "X-Iogrid-Dispatch-Token", dispatchToken,
		"X-Iogrid-Sha256", hex.EncodeToString(sum[:]), "X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", mac, "X-Iogrid-Attempt-Id", "a")
	must(200, 0, "POST", in+"/status", "", []byte(`{"status":"succeeded","provider_id":"`+mac+`"}`), "X-Iogrid-Dispatch-Token", dispatchToken)

	// The link, and a look at it from the other process.
	answer := must(201, 0, "POST", "/v1/builds/"+id+"/install-links", apiKey, nil)
	ref, ok := strings.CutPrefix(fmt.Sprint(answer["link"]), "https://example.org/install/b#")
	if !ok || len(ref) != 43 {
		t.Fatalf("answer: %v", answer)
	}
	body := []byte(`{"reference":"` + ref + `"}`)
	if got := must(200, 1, "POST", "/v1/install-links/lookup", "", body); got["name"] != "My Demo" || got["usable"] != true {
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
			status[i], bodies[i], _ = call(i, "POST", "/v1/installs", "", body)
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
	got, first, _ := call(0, "GET", path, installed.Key, nil, "Range", fmt.Sprintf("bytes=0-%d", half-1))
	if got != 206 || len(first) != half {
		t.Fatalf("the first piece: %d, %d bytes", got, len(first))
	}
	got, rest, h := call(1, "GET", path, installed.Key, nil, "Range", fmt.Sprintf("bytes=%d-", half), "If-Range", `"`+installed.Statement.SHA256+`"`)
	if got != 206 || h.Get("ETag") != `"`+installed.Statement.SHA256+`"` {
		t.Fatalf("the rest: %d, %v", got, h)
	}
	sum = sha256.Sum256(append(first, rest...))
	if hex.EncodeToString(sum[:]) != installed.Statement.SHA256 || int64(len(first)+len(rest)) != installed.Statement.Size || len(first)+len(rest) < len(film) {
		t.Errorf("%d and %d bytes are not the file with %d", len(first), len(rest), installed.Statement.Size)
	}

	// Whatever the size of the app, a process stays far below the 512 MB that its pod has.
	for i, id := range ids {
		status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", id))
		if err != nil {
			t.Log("the memory is not measured: ", err) // not on Linux
			continue
		}
		_, peak, _ := strings.Cut(string(status), "VmHWM:")
		kb, _ := strconv.Atoi(strings.Fields(peak)[0])
		t.Logf("process %d: at most %d MB with an app of %d MB", i, kb>>10, size)
		if kb>>10 > 300 && !raceEnabled {
			t.Errorf("process %d has taken %d MB", i, kb>>10)
		}
	}

	// Both end as they should, and neither has written down a secret.
	for i := range pods {
		if err := ended[i](); err != nil {
			t.Errorf("process %d: %v\n%s", i, err, logs[i])
		}
		for what, secret := range map[string]string{"the reference": ref, "the key": installed.Key, "the mark": installed.Mark, "the API key": apiKey, "a token": serviceToken} {
			if len(secret) < 10 || strings.Contains(logs[i].String(), secret) {
				t.Errorf("process %d has written down %s", i, what)
			}
		}
	}
	if !strings.Contains(logs[0].String(), "the file for the iPhone is ready") {
		t.Errorf("the log says nothing: %s", logs[0])
	}
}
