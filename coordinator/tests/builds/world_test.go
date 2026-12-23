//go:build integration

// Package builds tests the whole way of an iOS build (docs/adr/0003): the real
// command-line tool, the real services on a real Postgres and a real S3 server, and
// a stand-in for the Mac that speaks the contract. Nothing here needs a Mac: the
// "build" is a shell command.
//
// scripts/go-integration.sh runs it, behind scripts/with-s3.sh.
package builds

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

const (
	owner    = "11111111-1111-4111-8111-111111111111"
	customer = "22222222-2222-4222-8222-222222222222"
	admin    = "33333333-3333-4333-8333-333333333333"
)

func random() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	// Longer than the minute for which a Mac counts as connected after its last poll.
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited 90 s for %s", what)
}

// output is what a program printed.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

// service is one of ours. It keeps its address over a restart.
type service struct {
	name, addr string
	env        []string
	db         *pgx.Conn
	cmd        *exec.Cmd
	out        output
}

func (s *service) url() string { return "http://" + s.addr }

type world struct {
	bin, apiKey, serviceToken     string
	providers, workloads, gateway *service
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s3 := os.Getenv("BUILD_GATEWAY_TEST_S3_ENDPOINT")
	if s3 == "" {
		t.Fatal("BUILD_GATEWAY_TEST_S3_ENDPOINT is not set: run this behind scripts/with-s3.sh")
	}
	w := &world{bin: t.TempDir(), apiKey: random(), serviceToken: random()}
	for name, dir := range map[string]string{
		"providers-svc": "../../services/providers-svc", "workloads-svc": "../../services/workloads-svc",
		"build-gateway": "../../services/build-gateway", "iogrid": "../../../cmd/iogrid",
	} {
		pkg := "./cmd/" + name
		if name == "iogrid" {
			pkg = "."
		}
		build := exec.Command("go", "build", "-o", filepath.Join(w.bin, name), pkg)
		build.Dir, build.Env = dir, append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, out)
		}
	}
	dispatchToken := random()
	w.providers = &service{name: "providers-svc", addr: freeAddr(t)}
	w.workloads = &service{name: "workloads-svc", addr: freeAddr(t)}
	w.gateway = &service{name: "build-gateway", addr: freeAddr(t)}
	common := []string{"IOGRID_SERVICE_TOKEN=" + w.serviceToken, "BUILD_GATEWAY_DISPATCH_TOKEN=" + dispatchToken,
		// As in infra/k8s: the container has 512Mi.
		"GOMEMLIMIT=400MiB"}
	w.providers.env = common
	w.workloads.env = append([]string{
		"PROVIDERS_SVC_URL=" + w.providers.url(), "BUILD_GATEWAY_INTERNAL_URL=" + w.gateway.url(), "FORWARDER_LISTEN_ADDR=127.0.0.1:0",
	}, common...)
	w.gateway.env = append([]string{
		"WORKLOADS_SVC_URL=" + w.workloads.url(), "PROVIDERS_SVC_URL=" + w.providers.url(),
		"BUILD_GATEWAY_STATIC_API_KEY=" + w.apiKey, "BUILD_GATEWAY_STATIC_USER=" + customer, "BUILD_GATEWAY_STATIC_PLAN=pro",
		"BUILD_GATEWAY_SECRETS_KEY=" + random() + random(), "BUILD_GATEWAY_REAP_INTERVAL=1s",
		"BUILD_GATEWAY_S3_ENDPOINT=" + s3, "BUILD_GATEWAY_S3_REGION=us-east-1", "BUILD_GATEWAY_S3_BUCKET=builds",
		"BUILD_GATEWAY_S3_ACCESS_KEY_ID=test", "BUILD_GATEWAY_S3_SECRET_ACCESS_KEY=test-secret",
	}, common...)
	for _, s := range []*service{w.providers, w.workloads, w.gateway} {
		s.database(t)
		s.start(t, w.bin)
	}
	return w
}

// database makes an empty database for s beside the one of DATABASE_URL.
func (s *service) database(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	raw := os.Getenv("DATABASE_URL")
	server, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatalf("DATABASE_URL must be the superuser of a throwaway Postgres: %v", err)
	}
	defer server.Close(ctx)
	name := "builds_" + strings.ReplaceAll(s.name, "-", "_")
	for _, sql := range []string{"DROP DATABASE IF EXISTS " + name + " WITH (FORCE)", "CREATE DATABASE " + name} {
		if _, err := server.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	s.env = append(s.env[:len(s.env):len(s.env)], "DATABASE_URL="+u.String())
	if s.db, err = pgx.Connect(ctx, u.String()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.db.Close(ctx) })
}

func (s *service) start(t *testing.T, bin string) {
	t.Helper()
	s.cmd = exec.Command(filepath.Join(bin, s.name))
	s.cmd.Stdout, s.cmd.Stderr = &s.out, &s.out
	s.cmd.Env = append([]string{"LISTEN_ADDR=" + s.addr}, s.env...)
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	cmd := s.cmd
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	eventually(t, s.name, func() bool {
		resp, err := http.Get(s.url() + "/readyz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
}

// kill ends s without a word.
func (s *service) kill() { _ = s.cmd.Process.Signal(syscall.SIGKILL); _ = s.cmd.Wait() }

// peak is the most memory that s has had, in MB.
func (s *service) peak(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", s.cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`VmHWM:\s+(\d+) kB`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("no VmHWM")
	}
	kb, _ := strconv.Atoi(string(m[1]))
	return kb >> 10
}

// call sends a request with a bearer token and returns the status and the body.
func call(t *testing.T, method, address, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// view is a build as the customer sees it.
type view struct {
	Status        string
	StatusNote    string `json:"status_note"`
	ExitCode      int    `json:"exit_code"`
	QueuePosition int    `json:"queue_position"`
	WaitingReason string `json:"waiting_reason"`
	Artifacts     []struct{ Name, SHA256 string }
}

func (w *world) build(t *testing.T, id string) (v view) {
	t.Helper()
	code, body := call(t, "GET", w.gateway.url()+"/v1/builds/"+id, w.apiKey, "")
	if err := json.Unmarshal([]byte(body), &v); code != 200 || err != nil {
		t.Fatalf("build %s: %d %s", id, code, body)
	}
	return v
}

// submit posts a build without the tool.
func (w *world) submit(t *testing.T, body string) string {
	t.Helper()
	code, answer := call(t, "POST", w.gateway.url()+"/v1/builds", w.apiKey, body)
	var out struct {
		BuildID string `json:"build_id"`
	}
	if err := json.Unmarshal([]byte(answer), &out); code != 202 || err != nil {
		t.Fatalf("submit: %d %s", code, answer)
	}
	return out.BuildID
}

// pair makes a Mac known, over the public way of pairing. Its display name is
// unique: the same one again would be the same Mac with a new key.
func (w *world) pair(t *testing.T, name string) *mac {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	token := random()
	if _, err := w.providers.db.Exec(context.Background(),
		`INSERT INTO pairing_tokens (token, owner_user_id, issued_at, expires_at) VALUES ($1, $2, now(), now() + interval '5 minutes')`,
		token, owner); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, "POST", w.providers.url()+"/api/v1/providers/pair", "",
		`{"pairing_token":"`+token+`","daemon_public_key_b64":"`+base64.StdEncoding.EncodeToString(der)+`","display_name":"`+name+" "+token+`"}`)
	var out struct {
		ProviderID string `json:"provider_id"`
	}
	if err := json.Unmarshal([]byte(body), &out); code != 200 || err != nil {
		t.Fatalf("pair: %d %s", code, body)
	}
	cred, err := providerauth.Token(out.ProviderID, key)
	if err != nil {
		t.Fatal(err)
	}
	return &mac{t: t, name: name, id: out.ProviderID, cred: cred, query: "?protocol=2&max_builds=1&runner=tart",
		base: w.workloads.url() + "/v1/providers/" + out.ProviderID + "/assigned-workloads"}
}

func (w *world) trust(t *testing.T, m *mac, trusted bool) {
	t.Helper()
	code, body := call(t, "PUT", w.providers.url()+"/internal/v1/providers/"+m.id+"/build-trust", w.serviceToken,
		fmt.Sprintf(`{"trusted":%v,"by":"%s","reason":"test"}`, trusted, admin))
	if code != 200 {
		t.Fatalf("trust: %d %s", code, body)
	}
}

// tool is a running "iogrid build".
type tool struct {
	cmd      *exec.Cmd
	log, say output
	done     chan int
}

// tool starts the command-line tool in dir.
func (w *world) tool(t *testing.T, dir string, env []string, args ...string) *tool {
	t.Helper()
	return w.program(t, dir, env, filepath.Join(w.bin, "iogrid"), append([]string{"build"}, args...)...)
}

func (w *world) program(t *testing.T, dir string, env []string, program string, args ...string) *tool {
	t.Helper()
	r := &tool{cmd: exec.Command(program, args...), done: make(chan int, 1)}
	r.cmd.Dir, r.cmd.Stdout, r.cmd.Stderr = dir, &r.log, &r.say
	r.cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(),
		"IOGRID_API_KEY=" + w.apiKey, "IOGRID_BUILD_URL=" + w.gateway.url()}, env...)
	if err := r.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.cmd.Process.Kill() })
	go func() { _ = r.cmd.Wait(); r.done <- r.cmd.ProcessState.ExitCode() }()
	return r
}

func (r *tool) exits(t *testing.T, want int) {
	t.Helper()
	select {
	case code := <-r.done:
		if code != want {
			t.Fatalf("exit code %d, want %d\n--- log\n%s--- tool\n%s", code, want, &r.log, &r.say)
		}
	case <-time.After(10 * time.Minute):
		t.Fatalf("the tool does not end\n--- log\n%s--- tool\n%s", &r.log, &r.say)
	}
}

func (r *tool) says(t *testing.T, what string) {
	t.Helper()
	eventually(t, fmt.Sprintf("the tool to say %q", what), func() bool { return strings.Contains(r.say.String(), what) })
}

// id is the id of the build that the tool has submitted.
func (r *tool) id(t *testing.T) string {
	t.Helper()
	re := regexp.MustCompile(`(?m)^iogrid: build ([0-9a-f]{32})$`)
	r.says(t, "iogrid: build ")
	var m []string
	eventually(t, "the id of the build", func() bool { m = re.FindStringSubmatch(r.say.String()); return m != nil })
	return m[1]
}
