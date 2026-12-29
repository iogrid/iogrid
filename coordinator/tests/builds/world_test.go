//go:build integration

// Package builds tests the whole way of a build for the iPhone (docs/adr/0003) and for
// Android (0007) with the real programs: the iogrid command, the services on a real Postgres and a real S3 server
// behind the rules of the public edge, and iogridd on the "Mac". Only what is not
// ours is a stand-in: Tart, the programs of macOS and of Linux and Google's kit
// (daemon/crates/workload-ios/stand-in). Nothing here
// needs a Mac: the "build" is a shell command.
//
// .github/workflows/ios-builds-ci.yml runs it, each part in a job of its own. It needs Go, Rust
// and protoc, a throwaway Postgres server in DATABASE_URL, and scripts/with-s3.sh. This runs the
// second part. All of them, one after another, take twenty minutes and a -timeout to match:
//
//	cd coordinator/tests/builds
//	GOWORK=off ../../../scripts/with-s3.sh go test -tags=integration -count=1 -v -run TestBuilds/2 .
package builds

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
	"github.com/mr-tron/base58"

	"github.com/iogrid/iogrid/coordinator/shared/freeport"
)

const admin = "33333333-3333-4333-8333-333333333333"

func random() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	// Longer than the minute for which a Mac counts as connected after its last poll.
	within(t, 90*time.Second, what, ok)
}

func within(t *testing.T, long time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(long); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited %s for %s", long, what)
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
	bin, standIn string // the folder with our programs, and the stand-in for those of a Mac
	serviceToken string
	apiKey       string // the customer's
	foreignKey   string // of somebody else, in a workspace of his own
	guestKey     string // of the same person, in the workspace of the customer
	ownKey       string // ioGrid's
	customer     user
	foreigner    user
	client       *http.Client
	*front

	identity, providers, workloads, billing, gateway *service
	demos, pages                                     *service // they have no database; pages is gateway-bff
	lines                                            *service // program-gateway, with the database of build-gateway
}

func (w *world) services() []*service {
	return []*service{w.identity, w.providers, w.workloads, w.billing, w.gateway}
}

// user has signed in to identity-svc.
type user struct{ id string }

func newWorld(t *testing.T) *world {
	t.Helper()
	s3 := os.Getenv("BUILD_GATEWAY_TEST_S3_ENDPOINT")
	if s3 == "" {
		t.Fatal("BUILD_GATEWAY_TEST_S3_ENDPOINT is not set: run this behind scripts/with-s3.sh")
	}
	standIn, err := filepath.Abs("../../../daemon/crates/workload-ios/stand-in/mac")
	if err != nil {
		t.Fatal(err)
	}
	w := &world{bin: t.TempDir(), standIn: standIn, apiKey: random(), foreignKey: random(), guestKey: random(), ownKey: random(), serviceToken: random()}
	w.compile(t)

	w.identity = &service{name: "identity-svc", addr: freeport.Addr(t)}
	w.providers = &service{name: "providers-svc", addr: freeport.Addr(t)}
	w.workloads = &service{name: "workloads-svc", addr: freeport.Addr(t)}
	w.billing = &service{name: "billing-svc", addr: freeport.Addr(t)}
	w.gateway = &service{name: "build-gateway", addr: freeport.Addr(t)}
	w.demos = &service{name: "demo-gateway", addr: freeport.Addr(t)}
	w.pages = &service{name: "gateway-bff", addr: freeport.Addr(t)}
	w.lines = &service{name: "program-gateway", addr: freeport.Addr(t)}
	w.front = newFront(t, append(w.services(), w.demos, w.pages, w.lines)...)
	w.client = w.front.client(t)

	demoToken := random()
	common := []string{"IOGRID_SERVICE_TOKEN=" + w.serviceToken, "BUILD_GATEWAY_DISPATCH_TOKEN=" + random(),
		// As in infra/k8s: the container has 512Mi.
		"GOMEMLIMIT=400MiB"}
	w.identity.env = append([]string{
		"IDENTITY_INTERNAL_TOKEN=" + random(), "JWT_KEYPAIR_AUTOGEN=true", "JWT_AUTOGEN_DIR=" + t.TempDir(),
		// No address, so it keeps its sign-ins in memory. For one that does not answer it would wait 30 s.
		"GOOGLE_CLIENT_ID=test", "GOOGLE_CLIENT_SECRET=test", "REDIS_URL=none",
	}, common...)
	w.billing.env = common
	w.providers.env = append([]string{"PROGRAM_RELEASES=" + releases(t)}, common...)
	w.workloads.env = append([]string{
		"PROVIDERS_SVC_URL=" + w.providers.url(), "BUILD_GATEWAY_INTERNAL_URL=" + w.gateway.url(), "FORWARDER_LISTEN_ADDR=127.0.0.1:0",
		"WORKLOADS_SVC_BUILDS_PER_MAC=2",
	}, common...)
	w.identity.database(t)
	t.Cleanup(w.identity.kill)
	w.identity.start(t, w.bin)
	w.customer, w.foreigner = w.user(t), w.user(t)
	if _, err := w.identity.db.Exec(t.Context(), `WITH w AS (INSERT INTO workspaces (id, owner_user_id, name) VALUES ($1, $2, 'a test') RETURNING id)
		INSERT INTO workspace_members (workspace_id, user_id, role) SELECT id, $2, 'OWNER' FROM w`, workspace, w.customer.id); err != nil {
		t.Fatal(err)
	}
	keys := []string{
		"BUILD_GATEWAY_STATIC_WORKSPACE=" + workspace, "BUILD_GATEWAY_STATIC_API_KEY=" + w.apiKey, "BUILD_GATEWAY_STATIC_USER=" + w.customer.id,
		"BUILD_GATEWAY_STATIC_PLAN=pro", "BUILD_GATEWAY_STATIC_API_KEYS=" + w.foreignKey + "=" + foreignWorkspace + ":" + w.foreigner.id + ":pro;" +
			w.guestKey + "=" + workspace + ":" + w.foreigner.id + ":pro;" +
			w.ownKey + "=" + ownWorkspace + ":" + w.user(t).id + ":pro",
	}
	kit := w.kit(t) // the made-up device plays both phones
	w.gateway.env = append([]string{
		"WORKLOADS_SVC_URL=" + w.workloads.url(), "PROVIDERS_SVC_URL=" + w.providers.url(),
		"BILLING_SVC_URL=" + w.billing.url(),
		"BUILD_GATEWAY_SECRETS_KEY=" + random() + random(), "BUILD_GATEWAY_PHONES_KEY=" + random() + random(), "BUILD_GATEWAY_REAP_INTERVAL=1s",
		"BUILD_GATEWAY_S3_ENDPOINT=" + s3, "BUILD_GATEWAY_S3_REGION=us-east-1", "BUILD_GATEWAY_S3_BUCKET=builds",
		"BUILD_GATEWAY_S3_ACCESS_KEY_ID=test", "BUILD_GATEWAY_S3_SECRET_ACCESS_KEY=test-secret",
		// Two, for that of a Mac that has gone keeps its place until everybody is sure of it.
		"BUILD_GATEWAY_DEMO_ORDERS=2", "BUILD_GATEWAY_DEMOS=on", "BUILD_GATEWAY_DEMO_PAGE_URL=" + website + "/demo", "BUILD_GATEWAY_DEMO_KIT=" + kit,
		"BUILD_GATEWAY_PROGRAMS=on", "BUILD_GATEWAY_PROGRAMS_FOR=everybody", "BUILD_GATEWAY_PROGRAMS_OURS=" + ownWorkspace, "BUILD_GATEWAY_ANDROID=on", "BUILD_GATEWAY_DEMO_KIT_ANDROID=" + kit, "BUILD_GATEWAY_PHONES_WHOLE=android",
		"BUILD_GATEWAY_DEMO_DEVICE_URL=" + strings.Replace(w.front.build, "https://", "wss://", 1), "DEMO_GATEWAY_TOKEN=" + demoToken,
	}, append(keys, common...)...)
	w.demos.env = []string{"BUILD_GATEWAY_URL=" + w.gateway.url(), "DEMO_GATEWAY_TOKEN=" + demoToken,
		"POD_IP=127.0.0.1", "DEMO_GATEWAY_PODS_ADDR=" + freeport.Addr(t), "GOMEMLIMIT=200MiB"}
	t.Cleanup(w.demos.kill)
	w.demos.start(t, w.bin)
	for _, s := range []*service{w.providers, w.workloads, w.billing, w.gateway} {
		s.database(t)
		t.Cleanup(s.kill)
		s.start(t, w.bin)
	}
	w.pages.env = append([]string{
		"IDENTITY_SVC_URL=" + w.identity.url(), "JWKS_URL=" + w.identity.url() + "/v1/.well-known/jwks.json", "PROVIDERS_SVC_URL=" + w.providers.url(),
		"WORKLOADS_SVC_URL=" + w.workloads.url(), "BILLING_SVC_URL=" + w.billing.url(), "BUILD_GATEWAY_URL=" + w.gateway.url(),
	}, common...)
	w.lines.env = append([]string{
		"DATABASE_URL=" + w.gateway.db.Config().ConnString(), "PROVIDERS_SVC_URL=" + w.providers.url(), "PROGRAM_GATEWAY_LINE=on", "BILLING_SVC_URL=" + w.billing.url(),
	}, append(keys, common...)...)
	for _, s := range []*service{w.pages, w.lines} {
		t.Cleanup(s.kill)
		s.start(t, w.bin)
	}
	w.grant(t, workspace, 1000*grid) // the foreign workspace has none until a test gives it some
	return w
}

// compile builds our programs into w.bin. IOGRIDD names an iogridd that is already built.
func (w *world) compile(t *testing.T) {
	t.Helper()
	began := time.Now()
	failed := make(chan error)
	builds := map[string]func() error{"iogridd": func() error {
		if built := os.Getenv("IOGRIDD"); built != "" {
			return os.Symlink(built, filepath.Join(w.bin, "iogridd"))
		}
		// The feature lets it take the stand-ins and the test's certificate.
		cargo := exec.Command("cargo", "build", "--locked", "--package=iogrid-core", "--bin=iogridd", "--features=stand-in-mac",
			"--message-format=json-render-diagnostics")
		cargo.Dir = "../../../daemon"
		var progress bytes.Buffer
		cargo.Stderr = &progress
		out, err := cargo.Output()
		if err != nil {
			return fmt.Errorf("%w\n%s", err, &progress)
		}
		program := regexp.MustCompile(`"executable":"([^"]+/iogridd)"`).FindSubmatch(out)
		if program == nil {
			return errors.New("cargo does not say where the program is")
		}
		return os.Symlink(string(program[1]), filepath.Join(w.bin, "iogridd"))
	}}
	for name, pkg := range map[string]string{
		"identity-svc": "../../services/identity-svc/cmd/identity-svc", "providers-svc": "../../services/providers-svc/cmd/providers-svc",
		"workloads-svc": "../../services/workloads-svc/cmd/workloads-svc", "build-gateway": "../../services/build-gateway/cmd/build-gateway",
		"billing-svc": "../../services/billing-svc/cmd/billing-svc", "gateway-bff": "../../services/gateway-bff/cmd/gateway-bff",
		"program-gateway": "../../services/build-gateway/cmd/program-gateway",
		"demo-gateway":    "../../services/demo-gateway/cmd/demo-gateway", "made-up-device": "../../../demo-device/internal/made-up-device",
		"make-apk": "../../services/build-gateway/internal/apk/apktest/make-apk", "iogrid": "../../../cmd/iogrid",
	} {
		builds[name] = func() error {
			build := exec.Command("go", "build", "-o", filepath.Join(w.bin, name), ".")
			build.Dir, build.Env = pkg, append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
			if out, err := build.CombinedOutput(); err != nil {
				return fmt.Errorf("%w\n%s", err, out)
			}
			return nil
		}
	}
	for name, build := range builds {
		go func() {
			err := build()
			if err != nil {
				err = fmt.Errorf("build %s: %w", name, err)
			}
			failed <- err
		}()
	}
	var errs []error
	for range builds {
		errs = append(errs, <-failed)
	}
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	t.Logf("our programs were built in %s", time.Since(began).Round(time.Second))
}

// user makes an account, by the signature of a wallet.
func (w *world) user(t *testing.T) user {
	t.Helper()
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wallet := base58.Encode(public)
	post := func(path, body string) (out struct {
		Challenge string
		Binding   struct {
			UserID string `json:"user_id"`
		}
	}) {
		t.Helper()
		code, answer := call(t, http.DefaultClient, "POST", w.identity.url()+"/v1/auth/siws/"+path, "", body)
		if err := json.Unmarshal([]byte(answer), &out); code != 200 || err != nil {
			t.Fatalf("%s: %d %s", path, code, answer)
		}
		return out
	}
	challenge := post("start", `{"wallet_address":"`+wallet+`"}`).Challenge
	signature := base58.Encode(ed25519.Sign(key, []byte(challenge)))
	return user{id: post("complete", `{"wallet_address":"`+wallet+`","signature":"`+signature+`","create_if_missing":true}`).Binding.UserID}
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

// databasesAway cuts all services off from their databases, as a server does that starts anew: live, all of them are on
// one. back brings them back, and nothing before that can.
func (w *world) databasesAway(t *testing.T) (back func()) {
	t.Helper()
	ctx := context.Background()
	server, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	allow := func(yes bool) {
		t.Helper()
		for _, s := range w.services() {
			name := s.db.Config().Database
			if _, err := server.Exec(ctx, fmt.Sprintf("ALTER DATABASE %s WITH ALLOW_CONNECTIONS %t", pgx.Identifier{name}.Sanitize(), yes)); err != nil {
				t.Fatal(err)
			}
			if _, err := server.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", name); err != nil {
				t.Fatal(err)
			}
		}
	}
	var once sync.Once
	back = func() {
		once.Do(func() {
			defer server.Close(ctx)
			allow(true)
			for _, s := range w.services() {
				if s.db, err = pgx.Connect(ctx, s.db.Config().ConnString()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	t.Cleanup(back) // for the tests after a red one
	allow(false)
	return back
}

func (s *service) start(t *testing.T, bin string) {
	t.Helper()
	s.cmd = exec.Command(filepath.Join(bin, s.name))
	s.cmd.Stdout, s.cmd.Stderr = &s.out, &s.out
	s.cmd.Env = append([]string{"LISTEN_ADDR=" + s.addr}, s.env...)
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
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
func (s *service) kill() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGKILL)
		_ = s.cmd.Wait()
	}
}

// peak is the most memory that a program has had, in MB.
func peak(t *testing.T, pid int) int {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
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
func call(t *testing.T, client *http.Client, method, address, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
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
	Platform      string
	StatusNote    string `json:"status_note"`
	ExitCode      int    `json:"exit_code"`
	QueuePosition int    `json:"queue_position"`
	WaitingReason string `json:"waiting_reason"`
	Artifacts     []artifact
	OnFailure     []artifact `json:"artifacts_on_failure"`
	ResultsNote   string     `json:"results_note"`
	Failure       string
	Measured      struct {
		Xcode, MacOS, Image string
		SourceSHA256        string `json:"source_sha256"`
		Simulators          []struct{ Name, OS string }
	}
	Statement json.RawMessage
	Credit    struct {
		Open           bool
		ChargedMinutes int `json:"charged_minutes"`
	}
}

type artifact struct {
	Name, SHA256 string
	BuildID      string `json:"build_id"`
	ProviderID   string `json:"provider_id"`
	AttemptID    string `json:"attempt_id"`
}

// inZip returns the content of a file in an archive.
func inZip(t *testing.T, archive, name string) string {
	t.Helper()
	r, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := fs.ReadFile(r, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ask is a call of the customer, or of whom the API key belongs to.
func (w *world) ask(t *testing.T, key, method, path, body string) (int, string) {
	t.Helper()
	return call(t, w.client, method, w.front.build+"/v1/builds"+path, key, body)
}

func (w *world) build(t *testing.T, id string) (v view) {
	t.Helper()
	code, body := w.ask(t, w.apiKey, "GET", "/"+id, "")
	if err := json.Unmarshal([]byte(body), &v); code != 200 || err != nil {
		t.Fatalf("build %s: %d %s", id, code, body)
	}
	return v
}

// opening is the order of a phone as build-gateway keeps it: no key sees that of a phone without a link (ADR 0013).
func (w *world) opening(t *testing.T, id string) (v view) {
	t.Helper()
	var credit string
	err := w.gateway.db.QueryRow(context.Background(), `SELECT status, credit::text FROM build_gateway_builds WHERE id = $1`, id).Scan(&v.Status, &credit)
	if err == nil {
		err = json.Unmarshal([]byte(credit), &v.Credit)
	}
	if err != nil {
		t.Fatalf("the order %s: %v", id, err)
	}
	return v
}

// submit posts a build without the tool.
func (w *world) submit(t *testing.T, body string) string {
	t.Helper()
	code, answer := w.ask(t, w.apiKey, "POST", "", body)
	var out struct {
		BuildID string `json:"build_id"`
	}
	if err := json.Unmarshal([]byte(answer), &out); code != 202 || err != nil {
		t.Fatalf("submit: %d %s", code, answer)
	}
	return out.BuildID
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
		"IOGRID_API_KEY=" + w.apiKey, "IOGRID_BUILD_URL=" + w.front.build, "SSL_CERT_FILE=" + w.ca}, env...)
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
	case <-time.After(5 * time.Minute):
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
