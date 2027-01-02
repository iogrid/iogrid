//go:build integration

// Package startup runs the real binary of every coordinator service with all
// of its secrets in files, against a real Postgres, Valkey and NATS that refuse
// a login without the right one.
//
// Run it with scripts/go-integration.sh. It changes the settings of the Postgres
// and the Valkey it gets, and changes them back at the end.
package startup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"

	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

const services = "../../services"

// world is what the services connect to.
type world struct {
	pg     *postgres
	valkey *valkey
	nats   *broker
	bin    string
}

// service is one binary and what it needs to start.
type service struct {
	name      string            // services/*/cmd/<name>
	database  bool              // DATABASE_BINDING_DIR
	table     string            // a table that exists when the migrations have run, "" = it has none
	valkey    bool              // REDIS_URL with a database number, and REDIS_PASSWORD_FILE
	nats      bool              // NATS_URL and NATS_CREDENTIALS_FILE
	secrets   []string          // each as <name>_FILE
	env       map[string]string // what is no secret
	healthEnv string            // the setting of the address with /readyz; default LISTEN_ADDR
	larger    []string          // routes that take a body of more than 64 KB
	prepare   func(t *testing.T, r *run)
	check     func(t *testing.T, r *run)
}

// run is a service while it runs.
type run struct {
	w      *world
	env    map[string]string
	health string
	value  map[string]string // the secrets by name
	marks  map[string]string // what must not be in the output
	db     *login
	number int    // of its database in Valkey
	creds  string // content of the NATS credentials file
	user   string // the NATS user in it
	cmd    *exec.Cmd
	out    output
	exited chan error
}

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

func table(t *testing.T) []service {
	const token = "IOGRID_SERVICE_TOKEN"
	tmp, pods := t.TempDir(), freeport.Addr(t)
	return []service{
		{
			name: "identity-svc", database: true, table: "goose_db_version", valkey: true,
			secrets: []string{token, "GOOGLE_CLIENT_SECRET", "SMTP_PASSWORD", "SMTP_USERNAME",
				"JWT_SIGNING_SECRET", "JWT_PREVIOUS_SIGNING_SECRET"},
			// Google cannot be reached, whatever the machine of the test can reach.
			env: map[string]string{"GOOGLE_CLIENT_ID": "test", "HTTPS_PROXY": "http://127.0.0.1:1"},
			check: func(t *testing.T, r *run) {
				if code := r.call(t, "POST", "/v1/auth/google/complete", "", "", `{"code":"c","state":"s"}`); code != 503 {
					t.Errorf("a sign-in with Google while Google is away: %d", code)
				}
				// No user at all: one without a verified address is refused with 403 too.
				r.guarded(t, "POST", "/internal/v1/users/sign-in", "Authorization", "Bearer "+r.value[token], "[]")
			},
		},
		{
			name: "providers-svc", database: true, table: "goose_db_version", nats: true, secrets: []string{token},
			larger: []string{"POST /iogrid.providers.v1.ProviderRegistrationService/ListProviders",
				"POST /iogrid.providers.v1.SchedulingService/StreamHeartbeats", "POST /iogrid.providers.v1.DashboardService/ListAuditEvents"},
			check: func(t *testing.T, r *run) {
				r.guarded(t, "POST", "/iogrid.providers.v1.ProviderRegistrationService/ListProviders",
					"Authorization", "Bearer "+r.value[token], "{}")
			},
		},
		{
			name: "workloads-svc", database: true, table: "goose_db_version",
			secrets: []string{token, "BUILD_GATEWAY_DISPATCH_TOKEN"},
			env:     map[string]string{"FORWARDER_LISTEN_ADDR": "127.0.0.1:0"},
			larger: []string{"POST /v1/providers/p/assigned-workloads/a/status", "POST /v1/providers/p/assigned-workloads/a/logs",
				"PUT /v1/providers/p/assigned-workloads/a/artifacts/App.ipa",
				"PUT /v1/providers/p/assigned-workloads/a/artifacts-on-failure/App.ipa",
				"PUT /v1/providers/p/assigned-workloads/a/statement",
				"POST /iogrid.workloads.v1.WorkloadSubmissionService/SubmitWorkload", "POST /iogrid.workloads.v1.WorkloadDispatchService/Dispatch"},
			check: func(t *testing.T, r *run) {
				r.guarded(t, "POST", "/iogrid.workloads.v1.WorkloadSubmissionService/ListWorkloads",
					"Authorization", "Bearer "+r.value[token], "{}")
			},
		},
		{
			name: "vpn-svc", database: true, table: "goose_db_version", nats: true,
			secrets: []string{token, "SOLANA_RPC_URL"},
			env: map[string]string{"STUN_LISTEN_ADDR": "127.0.0.1:0", "GRID_TOKEN_MINT_ADDRESS": "So11111111111111111111111111111111111111112",
				"VPN_DIRECT": "on", "VPN_HOMES": "on", "VPN_HOMES_OF": "all", "VPN_EXITS_OF": "all", "PROVIDERS_SVC_URL": "http://127.0.0.1:1"},
			check: func(t *testing.T, r *run) {
				r.guarded(t, "GET", "/internal/v1/vpn/accounts/somebody/devices", "Authorization", "Bearer "+r.value[token], "")
			},
		},
		{
			name: "billing-svc", database: true, table: "goose_db_version", nats: true,
			secrets: []string{token, "STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET", "MOONPAY_API_KEY", "MOONPAY_WEBHOOK_SECRET",
				"CASH_WEBHOOK_SECRET", "SOLANA_RPC_URL"},
			env: map[string]string{"GRID_TOKEN_MINT_ADDRESS": "So11111111111111111111111111111111111111112",
				"IOGRID_GRID_WALLET": "11111111111111111111111111111111", "OFFRAMP_PROVIDERS": "moonpay,sociable-cash"},
			larger: []string{"POST /v1/stripe/webhook", "POST /v1/offramp/webhook/moonpay", "POST /v1/credit/ping/events"},
			check: func(t *testing.T, r *run) {
				r.guarded(t, "GET", "/v1/credit", "Authorization", "Bearer "+r.value[token], "")
				// The node of the chain is away.
				if code := r.call(t, "POST", "/v1/credit/money", "Authorization", "Bearer "+r.value[token],
					`{"transaction":"`+strings.Repeat("5", 88)+`","amount":"1","by":"x","reason":"x"}`); code != 409 {
					t.Errorf("money that nobody has looked at: %d", code)
				}
				eventually(t, "a line about the chain", func() bool {
					return strings.Contains(r.out.String(), "the chain said nothing about a transaction")
				})
			},
		},
		{
			name: "antiabuse-svc", database: true, table: "antiabuse_audit", valkey: true, nats: true,
			secrets: []string{"PHISHTANK_API_KEY", "GSB_API_KEY", "PHOTODNA_API_KEY"},
			check: func(t *testing.T, r *run) {
				// The rate limiter counts in Valkey. The reputation services are not
				// asked before the verdict of a blocked host, and are not there anyway.
				r.call(t, "POST", "/iogrid.antiabuse.v1.AbuseFilterService/CheckUrl", "", "",
					`{"context":{"workspaceId":{"value":"w"}},"url":"https://example.com/"}`)
			},
		},
		{
			name: "build-gateway", database: true, table: "build_gateway_builds", nats: true,
			secrets: []string{token, "BUILD_GATEWAY_DISPATCH_TOKEN",
				"BUILD_GATEWAY_STATIC_API_KEY", "BUILD_GATEWAY_STATIC_API_KEYS",
				"BUILD_GATEWAY_SECRETS_KEY", "BUILD_GATEWAY_PHONES_KEY", "BUILD_GATEWAY_S3_SECRET_ACCESS_KEY", "DEMO_GATEWAY_TOKEN"},
			// It starts without its object store and without billing-svc, and says so.
			env: map[string]string{"BILLING_SVC_URL": "http://127.0.0.1:1", "BUILD_GATEWAY_S3_ENDPOINT": "http://127.0.0.1:1", "BUILD_GATEWAY_S3_REGION": "test",
				"BUILD_GATEWAY_S3_BUCKET": "test", "BUILD_GATEWAY_S3_ACCESS_KEY_ID": "test",
				"BUILD_GATEWAY_DEVICE": "on", "IDENTITY_SVC_URL": "http://127.0.0.1:1",
				"BUILD_GATEWAY_DEMOS": "on", "BUILD_GATEWAY_DEMO_PAGE_URL": "https://iogrid.org/demo",
				"BUILD_GATEWAY_DEMO_DEVICE_URL": "wss://build.iogrid.org", "BUILD_GATEWAY_DEMO_KIT": demoKit(t, tmp)},
			larger: []string{"POST /v1/builds", "PUT /v1/builds/b/source", "POST /internal/v1/builds/b/status",
				"POST /internal/v1/builds/b/logs", "PUT /internal/v1/builds/b/artifacts/App.ipa",
				"PUT /internal/v1/builds/b/artifacts-on-failure/App.ipa", "PUT /internal/v1/builds/b/statement",
				"PUT /v1/phones/p/openings/1/data"},
			check: func(t *testing.T, r *run) {
				r.guarded(t, "GET", "/v1/builds", "Authorization", "Bearer "+r.value["BUILD_GATEWAY_STATIC_API_KEY"], "")
				r.guarded(t, "POST", "/internal/v1/builds/none/heartbeat", "X-Iogrid-Dispatch-Token", r.value["BUILD_GATEWAY_DISPATCH_TOKEN"], "{}")
				r.guarded(t, "POST", "/internal/v1/demos/none/hold", "Authorization", "Bearer "+r.value["DEMO_GATEWAY_TOKEN"], "{}")
			},
		},
		{
			name: "demo-gateway", secrets: []string{"DEMO_GATEWAY_TOKEN"},
			env: map[string]string{"POD_IP": "127.0.0.1", "DEMO_GATEWAY_PODS_ADDR": pods, "BUILD_GATEWAY_URL": "http://127.0.0.1:1"},
			check: func(t *testing.T, r *run) {
				// The way from pod to pod has a listener of its own.
				outside := r.health
				r.health = pods
				r.sizes(t, nil)
				r.guarded(t, "GET", "/internal/v1/demos/"+strings.Repeat("0", 32)+"/view", "Authorization", "Bearer "+r.value["DEMO_GATEWAY_TOKEN"], "")
				r.health = outside
			},
		},
		{
			// The second program in the image of build-gateway. All of it is off.
			name: "program-gateway", database: true, table: "program_runs", secrets: []string{token},
			env: map[string]string{"PROVIDERS_SVC_URL": "http://127.0.0.1:1"},
			larger: []string{"POST /v1/ai/chat/completions", "POST /v1/ai/audio/transcriptions", "POST /v1/programs/p/http",
				"PUT /v1/programs/p/http/a"},
		},
		{
			name: "gateway-bff", secrets: []string{token, "TRANSPARENCY_PUBLISH_TOKEN"},
			larger: []string{"POST /api/v1/webhooks/offramp/moonpay", "POST /api/v1/webhooks/ping", "POST /api/v1/provide/schedule"},
			check: func(t *testing.T, r *run) {
				for _, s := range []string{token, "TRANSPARENCY_PUBLISH_TOKEN"} {
					r.guarded(t, "POST", "/api/v1/transparency/publish", "Authorization", "Bearer "+r.value[s], `{"year":2026,"quarter":4}`)
				}
			},
		},
		{
			name: "proxy-gateway", valkey: true, nats: true, healthEnv: "HEALTH_ADDR",
			secrets: []string{token, "DEV_API_KEYS"},
			check: func(t *testing.T, r *run) {
				// A connection to a closed port ends after the sticky session was
				// looked up in Valkey.
				key, _, _ := strings.Cut(r.value["DEV_API_KEYS"], "=")
				for with, want := range map[string]string{"wrong": "407", key: "403"} {
					if got := connect(t, r.env["LISTEN_ADDR"], with); got != want {
						t.Errorf("CONNECT answered %s, want %s", got, want)
					}
				}
			},
		},
		{
			name: "telemetry-svc", database: true, table: "goose_db_version",
			secrets: []string{token, "ADMIN_TOKEN", "MIMIR_BASIC_AUTH", "LOKI_BASIC_AUTH"},
			env: map[string]string{
				"COLLECTOR_CONFIG_PATH": filepath.Join(tmp, "otelcol.yaml"), "SLO_DIR": services + "/telemetry-svc/slo",
				"MIMIR_URL": "http://mimir.invalid", "LOKI_URL": "http://loki.invalid",
			},
			check: func(t *testing.T, r *run) {
				r.guarded(t, "POST", "/status/incidents", "Authorization", "Bearer "+r.value["ADMIN_TOKEN"], "{}")
				r.guarded(t, "POST", "/admin/reload", "Authorization", "Bearer "+r.value[token], "")
			},
		},
		{
			// No table: billing-svc makes them. Without them, and without a node, it pays nobody and runs on.
			name: "payout-svc", database: true, secrets: []string{"SOLANA_RPC_URL"},
			env: map[string]string{"IOGRID_PAYOUT_KEY_PATH": payingKey(t, tmp), "WEB_BASE_URL": "https://web.invalid",
				"IOGRID_PAYOUT_GENESIS":   "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG",
				"GRID_TOKEN_MINT_ADDRESS": "So11111111111111111111111111111111111111112"},
		},
		{
			name: "vpn-gateway", // reads no secret
			// The address starts the weekly refresh, which has to end with the service.
			env: map[string]string{"BLOCKLIST_URL": "http://127.0.0.1:1/"},
			check: func(t *testing.T, r *run) {
				// It is told no address of a server, and makes none up.
				if code := r.call(t, "POST", "/v1/config/render", "", "", `{"customer_id":"c","platform":"linux"}`); code != 503 {
					t.Errorf("a configuration for a server that nobody has: %d", code)
				}
			},
		},
	}
}

// demoKit writes the smallest file that BUILD_GATEWAY_DEMO_KIT may name.
func demoKit(t *testing.T, dir string) string {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	if err := errors.Join(w.WriteHeader(&tar.Header{Name: "run.sh", Mode: 0o755, Typeflag: tar.TypeReg}), w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, dir, "demo-kit.tar.gz", b.String())
}

// payingKey writes a new key as the tools of Solana do: its 64 bytes as numbers.
func payingKey(t *testing.T, dir string) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	numbers := make([]int, len(key))
	for i, b := range key {
		numbers[i] = int(b)
	}
	raw, err := json.Marshal(numbers)
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, dir, "key.json", string(raw))
}

// entry returns one service of the table, with files that no other test has.
func entry(t *testing.T, name string) service {
	t.Helper()
	for _, s := range table(t) {
		if s.name == name {
			return s
		}
	}
	t.Fatalf("no service %s", name)
	return service{}
}

// newRun writes the files of a service and returns its environment, in which
// no secret is.
func newRun(t *testing.T, w *world, s service) *run {
	t.Helper()
	dir := t.TempDir()
	r := &run{w: w, env: map[string]string{"LOG_LEVEL": "debug"}, value: map[string]string{}, marks: map[string]string{}}
	for k, v := range s.env {
		r.env[k] = v
	}
	healthEnv := s.healthEnv
	if healthEnv == "" {
		healthEnv = "LISTEN_ADDR"
	}
	for _, k := range []string{"LISTEN_ADDR", healthEnv} {
		r.env[k] = freeport.Addr(t)
	}
	r.health = r.env[healthEnv]
	for _, name := range s.secrets {
		value, mark := newSecret("s3cr3t-", "")
		switch name {
		case "BUILD_GATEWAY_STATIC_API_KEYS", "DEV_API_KEYS":
			value += "=workspace"
		case "BUILD_GATEWAY_SECRETS_KEY", "BUILD_GATEWAY_PHONES_KEY":
			value += value // at least 32 characters
		case "MIMIR_BASIC_AUTH", "LOKI_BASIC_AUTH":
			value = "user:" + value
		case "JWT_SIGNING_SECRET", "JWT_PREVIOUS_SIGNING_SECRET":
			value += value // at least 32 characters
		case "SOLANA_RPC_URL":
			value = "http://" + freeport.Addr(t) + "/?api-key=" + value // nobody is there
		}
		r.value[name] = value
		if name != "SMTP_USERNAME" { // no secret, only kept with one
			r.marks[name] = mark
		}
		r.env[name+"_FILE"] = writeFile(t, dir, name, value+"\n")
	}
	if s.database {
		r.db = w.pg.newDatabase(t, s.name)
		r.env["DATABASE_BINDING_DIR"], r.marks["the database password"] = r.db.dir, r.db.mark
	}
	if s.valkey {
		r.number = w.valkey.number(t)
		r.env["REDIS_URL"], r.env["REDIS_PASSWORD_FILE"] = withDatabase(w.valkey.addr, r.number), w.valkey.passwordFile
		r.marks["the Valkey password"] = w.valkey.mark
	}
	if s.nats {
		_, account := w.nats.newAccount(t, true)
		var seed string
		r.creds, r.user, seed = newUser(t, account, 0)
		r.env["NATS_URL"], r.marks["the NATS seed"] = w.nats.srv.ClientURL(), seed
		r.env["NATS_CREDENTIALS_FILE"] = writeFile(t, dir, "nats.creds", r.creds)
	}
	return r
}

func (r *run) start(t *testing.T, binary string, args ...string) {
	t.Helper()
	r.cmd = exec.Command(filepath.Join(r.w.bin, binary), args...)
	r.cmd.Stdout, r.cmd.Stderr = &r.out, &r.out
	r.cmd.Env = []string{}
	for k, v := range r.env {
		r.cmd.Env = append(r.cmd.Env, k+"="+v)
	}
	if err := r.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.exited = make(chan error, 1)
	go func(c *exec.Cmd, exited chan<- error) { exited <- c.Wait() }(r.cmd, r.exited)
	kill := r.cmd.Process.Kill // of this process: r may start another one
	t.Cleanup(func() { _ = kill() })
}

// ready waits for /readyz, which asks the database of the services that have one.
func (r *run) ready(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		select {
		case err := <-r.exited:
			t.Fatalf("it ended (%v):\n%s", err, &r.out)
		default:
		}
		resp, err := http.Get("http://" + r.health + "/readyz")
		if err != nil {
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return
		}
	}
	t.Fatalf("not ready after 60 s:\n%s", &r.out)
}

// stopLimit is for how long a service may take to end, whatever goes on. Then
// Kubernetes kills it: TestPodsWaitForTheStop.
const stopLimit = 30 * time.Second

func (r *run) stop(t *testing.T) {
	t.Helper()
	_ = r.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-r.exited:
		if err != nil {
			t.Errorf("it ended with %v:\n%s", err, &r.out)
		}
	case <-time.After(stopLimit):
		t.Errorf("it goes on %s after the signal", stopLimit)
	}
}

// silent checks that no secret is in what the service printed or answered.
func (r *run) silent(t *testing.T) {
	t.Helper()
	out := r.out.String()
	if len(out) == 0 {
		t.Error("it printed nothing at all, so this proves nothing")
	}
	for name, mark := range r.marks {
		if i := strings.Index(out, mark); i >= 0 {
			line := out[strings.LastIndexByte(out[:i], '\n')+1:]
			line, _, _ = strings.Cut(line, "\n")
			t.Errorf("%s is in the output: %s", name, strings.ReplaceAll(line, mark, "<HERE>"))
		}
	}
}

func (r *run) call(t *testing.T, method, path, header, value, body string) int {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+r.health+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if header != "" {
		req.Header.Set(header, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(&r.out, resp.Body) // silent looks at the answers, too
	return resp.StatusCode
}

// sizes checks that every route refuses a body of more than 64 KB, also one that nobody has
// thought of, but for those that take more.
func (r *run) sizes(t *testing.T, larger []string) {
	t.Helper()
	send := func(method, path string, size int, length bool) (int, string) {
		var body io.Reader = strings.NewReader(strings.Repeat(" ", size))
		if !length {
			body = io.MultiReader(body) // the client cannot ask this one
		}
		req, err := http.NewRequest(method, "http://"+r.health+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		text, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(text)
	}
	for _, length := range []bool{true, false} {
		if code, text := send("POST", "/v1/a-route-of-tomorrow", 64<<10+1, length); code != http.StatusRequestEntityTooLarge ||
			!strings.Contains(text, "the body of the request is larger than 64 KB") {
			t.Errorf("a body of more than 64 KB (its length is known: %v): %d %s", length, code, text)
		}
		if code, text := send("POST", "/v1/a-route-of-tomorrow", 64<<10, length); code == http.StatusRequestEntityTooLarge {
			t.Errorf("a body of 64 KB (its length is known: %v): %s", length, text)
		}
	}
	for _, route := range larger {
		method, path, _ := strings.Cut(route, " ")
		if code, text := send(method, path, 100<<10, true); code == http.StatusRequestEntityTooLarge {
			t.Errorf("%s with 100 KB: %s", route, text)
		}
	}
}

// guarded checks that a call is let in with the secret from the file, and not
// with another one.
func (r *run) guarded(t *testing.T, method, path, header, secret, body string) {
	t.Helper()
	refused := func(code int) bool { return code == 401 || code == 403 || code == 503 }
	if code := r.call(t, method, path, header, secret, body); refused(code) {
		t.Errorf("%s %s with the secret of the file: %d", method, path, code)
	}
	if code := r.call(t, method, path, header, strings.TrimSuffix(secret, secret[len(secret)-1:])+"_", body); !refused(code) {
		t.Errorf("%s %s with a wrong secret: %d", method, path, code)
	}
}

// connect asks the proxy for a connection and returns the status of its answer.
func connect(t *testing.T, addr, key string) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	login := base64.StdEncoding.EncodeToString([]byte("user:" + key))
	fmt.Fprintf(c, "CONNECT example.com:25 HTTP/1.1\r\nHost: example.com:25\r\nProxy-Authorization: Basic %s\r\n\r\n", login)
	answer, _ := io.ReadAll(c)
	_, rest, _ := strings.Cut(string(answer), " ")
	status, _, _ := strings.Cut(rest, " ")
	return status
}

func TestStartFromFiles(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// image-roller reads nothing from a file. TestProgramsWithoutFiles in shared/settings holds it to that.
	tested := map[string]bool{"transparency-report": true, "image-roller": true}
	for _, s := range table(t) {
		tested[s.name] = true
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			s := entry(t, s.name)
			r := newRun(t, w, s)
			if s.prepare != nil {
				s.prepare(t, r)
			}
			r.start(t, s.name)
			r.ready(t)
			r.sizes(t, s.larger)
			if s.check != nil {
				s.check(t, r)
			}
			if s.database {
				eventually(t, "its connection to Postgres", func() bool { return w.pg.connections(t, r.db) > 0 })
				r.hasTable(t, s.table)
			}
			if s.valkey {
				eventually(t, "its connection to Valkey", func() bool { return w.valkey.connected(t, r.number) })
			}
			if s.nats {
				eventually(t, "its connection to NATS", func() bool { return w.nats.connected(t, r.user) })
			}
			r.stop(t)
			if strings.Contains(r.out.String(), "IOGRID_SERVICE_TOKEN is not set") && r.value["IOGRID_SERVICE_TOKEN"] != "" {
				t.Error("it says that it has no service token")
			}
			r.silent(t)
		})
		if s.nats {
			t.Run(s.name+" with a NATS password", func(t *testing.T) {
				t.Parallel()
				s := entry(t, s.name)
				b, passwordFile, mark := startPasswordNATS(t)
				r := newRun(t, w, s)
				r.user, r.marks["the NATS password"] = "product", mark
				r.env["NATS_URL"] = strings.Replace(b.srv.ClientURL(), "nats://", "nats://product@", 1)
				r.env["NATS_CREDENTIALS_FILE"] = passwordFile
				if s.prepare != nil {
					s.prepare(t, r)
				}
				r.start(t, s.name)
				r.ready(t)
				eventually(t, "its connection to NATS", func() bool { return b.connected(t, r.user) })
				r.stop(t)
				r.silent(t)
			})
		}
		t.Run(s.name+" set twice", func(t *testing.T) { t.Parallel(); setTwice(t, w, s.name) })
		if s.database {
			t.Run(s.name+" with a wrong password", func(t *testing.T) {
				t.Parallel()
				r := newRun(t, w, entry(t, s.name))
				password, mark := nasty()
				writeFile(t, r.db.dir, "password", password)
				r.marks["the wrong password"] = mark
				r.start(t, s.name)
				eventually(t, "the refusal of the login", func() bool {
					return regexp.MustCompile("password authentication failed").MatchString(r.out.String())
				})
				_ = r.cmd.Process.Kill()
				r.silent(t)
			})
		}
	}
	t.Run("refused at first", func(t *testing.T) { t.Parallel(); refusedAtFirst(t, w) })
	t.Run("transparency-report", func(t *testing.T) { t.Parallel(); transparencyReport(t, w) })
	t.Run("transparency-report set twice", func(t *testing.T) { t.Parallel(); setTwice(t, w, "transparency-report") })

	built, err := os.ReadDir(w.bin)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range built {
		if !tested[b.Name()] {
			t.Errorf("no test starts %s from files", b.Name())
		}
	}
}

// refusedAtFirst starts the services while their store takes no connection yet. A new pod
// is refused until the network policies know its address. It must neither end by that nor
// go on without its store, and it is ready only when it has it.
func refusedAtFirst(t *testing.T, w *world) {
	start := func(t *testing.T, name string, late func(r *run)) *run {
		t.Parallel()
		r := newRun(t, w, entry(t, name))
		late(r)
		began := time.Now()
		r.start(t, name)
		r.ready(t)
		if took := time.Since(began); took < closedFor {
			t.Errorf("it is ready after %s, before its store has answered", took)
		}
		return r
	}
	for _, s := range table(t) {
		// antiabuse-svc only keeps a copy of its records there, and starts without it.
		if s.database && s.name != "antiabuse-svc" {
			t.Run(s.name, func(t *testing.T) {
				r := start(t, s.name, func(r *run) {
					_, port, _ := net.SplitHostPort(opensLate(t, net.JoinHostPort(w.pg.host, w.pg.port)))
					writeFile(t, r.db.dir, "port", port)
				})
				r.hasTable(t, s.table)
				r.stop(t)
				r.silent(t)
			})
		}
		if s.name == "identity-svc" {
			t.Run(s.name+", by Valkey", func(t *testing.T) {
				r := start(t, s.name, func(r *run) {
					r.env["REDIS_URL"] = withDatabase("redis://"+opensLate(t, w.valkey.admin.Options().Addr), r.number)
				})
				eventually(t, "its connection to Valkey", func() bool { return w.valkey.connected(t, r.number) })
				r.stop(t)
				r.silent(t)
			})
		}
	}
}

// closedFor is longer than one try of a service takes.
const closedFor = 4 * time.Second

// opensLate hands connections on to an address, but none in the time closedFor after the
// first one.
func opensLate(t *testing.T, to string) string {
	var once sync.Once
	var opens time.Time
	return listen(t, "127.0.0.1:0", func(c net.Conn) {
		once.Do(func() { opens = time.Now().Add(closedFor) })
		if time.Now().Before(opens) {
			return
		}
		far, err := net.Dial("tcp", to)
		if err != nil {
			return
		}
		defer far.Close()
		go func() { _, _ = io.Copy(far, c) }()
		_, _ = io.Copy(c, far)
	})
}

func (r *run) hasTable(t *testing.T, name string) {
	t.Helper()
	if name == "" {
		return
	}
	cfg := r.w.pg.admin.Config().Copy()
	cfg.Database = r.db.database
	ctx := context.Background()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var owner string
	if err := conn.QueryRow(ctx, "SELECT tableowner FROM pg_tables WHERE tablename = $1", name).Scan(&owner); err != nil {
		t.Errorf("table %s: %v", name, err)
	} else if owner != r.db.role {
		t.Errorf("table %s belongs to %s, not to %s", name, owner, r.db.role)
	}
}

// setTwice starts a service with a plain variable beside its file.
func setTwice(t *testing.T, w *world, name string) {
	value, mark := newSecret("s3cr3t-", "")
	r := &run{w: w, marks: map[string]string{"the plain value": mark}, env: map[string]string{
		"IOGRID_SERVICE_TOKEN":      value,
		"IOGRID_SERVICE_TOKEN_FILE": writeFile(t, t.TempDir(), "token", value),
	}}
	r.start(t, name)
	select {
	case err := <-r.exited:
		if err == nil {
			t.Error("it ended without an error")
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("it started:\n%s", &r.out)
	}
	if !strings.Contains(r.out.String(), "IOGRID_SERVICE_TOKEN and IOGRID_SERVICE_TOKEN_FILE are both set") {
		t.Errorf("it does not name both:\n%s", &r.out)
	}
	r.silent(t)
}

// transparencyReport is the one binary that ends by itself.
func transparencyReport(t *testing.T, w *world) {
	var got string
	bff := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) { got = req.Header.Get("Authorization") }))
	defer bff.Close()
	r := newRun(t, w, service{name: "transparency-report", secrets: []string{"IOGRID_SERVICE_TOKEN"}, env: map[string]string{"IOGRID_GATEWAY_BFF_URL": bff.URL}})
	r.start(t, "transparency-report")
	if err := <-r.exited; err != nil || got != "Bearer "+r.value["IOGRID_SERVICE_TOKEN"] {
		t.Errorf("it ended with %v, token sent: %v\n%s", err, got != "", &r.out)
	}
	r.start(t, "transparency-report", "-h") // prints every flag with its default
	<-r.exited
	if !strings.Contains(r.out.String(), "bff-token") {
		t.Errorf("no usage text:\n%s", &r.out)
	}
	r.silent(t)
}

// A plain address with a password that nobody has escaped. The drivers quote
// it, or pieces of it, in their errors. Most of these are even valid URLs, in
// which a part of the password is the host or the name of the database.
func TestPasswordThatIsNotEscaped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, c := range []struct{ service, setting, scheme string }{
		{"identity-svc", "DATABASE_URL", "postgres"},
		{"providers-svc", "DATABASE_URL", "postgres"},
		{"workloads-svc", "DATABASE_URL", "postgres"},
		{"vpn-svc", "DATABASE_URL", "postgres"},
		{"billing-svc", "DATABASE_URL", "postgres"},
		{"build-gateway", "DATABASE_URL", "postgres"},
		{"telemetry-svc", "DATABASE_URL", "postgres"},
		{"antiabuse-svc", "AUDIT_POSTGRES_DSN", "postgres"},
		{"antiabuse-svc", "REDIS_URL", "redis"},
		{"proxy-gateway", "REDIS_URL", "redis"},
		{"antiabuse-svc", "NATS_URL", "nats"},
		{"proxy-gateway", "NATS_URL", "nats"},
		{"providers-svc", "NATS_URL", "nats"},
		{"build-gateway", "NATS_URL", "nats"},
		{"vpn-svc", "NATS_URL", "nats"},
	} {
		for _, password := range []string{"ONE/TWO%zz", "/ONE+TWO", "1/ONE+TWO", "1?ONE+TWO", "ONE@TWO/x"} {
			t.Run(c.service+" "+c.setting+" "+password, func(t *testing.T) {
				t.Parallel()
				one, mark1 := newSecret("", "")
				two, mark2 := newSecret("", "")
				password := strings.NewReplacer("ONE", one, "TWO", two).Replace(password)
				r := &run{
					w: w, health: freeport.Addr(t), marks: map[string]string{"the first half": mark1, "the second half": mark2},
					env: map[string]string{
						c.setting + "_FILE": writeFile(t, t.TempDir(), "address", c.scheme+"://user:"+password+"@localhost:1/x\n"),
						"STUN_LISTEN_ADDR":  "127.0.0.1:0",
						"BILLING_SVC_URL":   "http://127.0.0.1:1", // build-gateway does not start without one
					},
				}
				r.env["LISTEN_ADDR"], r.env["HEALTH_ADDR"] = r.health, r.health
				if c.service == "proxy-gateway" {
					r.env["LISTEN_ADDR"] = freeport.Addr(t)
				}
				r.start(t, c.service)
				eventually(t, "a line about the address", func() bool {
					return regexp.MustCompile(`not a valid (URL|address)`).MatchString(r.out.String())
				})
				_ = r.cmd.Process.Kill()
				r.silent(t)
			})
		}
	}
}

// The address of the Solana RPC can have its API key in several places.
// vpn-svc says at the start which RPC it uses.
func TestRPCAddress(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	const mint = "So11111111111111111111111111111111111111112"
	vpn := service{name: "vpn-svc", env: map[string]string{"STUN_LISTEN_ADDR": "127.0.0.1:0", "GRID_TOKEN_MINT_ADDRESS": mint}}
	for _, shape := range []string{
		"http://HOST/?api-key=ONE", "http://HOST?api-key=ONE", "http://HOST/v2/ONE", "http://user:ONE@HOST",
		"http://user:ONE@HOST/v2/TWO", "http://ONE@HOST/", "http://user:ONE/TWO@HOST", "http://user:/ONE@HOST/?api-key=TWO",
	} {
		t.Run(shape, func(t *testing.T) {
			t.Parallel()
			one, mark1 := newSecret("", "")
			two, mark2 := newSecret("", "")
			r := newRun(t, w, vpn)
			r.marks["the first secret"], r.marks["the second secret"] = mark1, mark2
			r.env["SOLANA_RPC_URL_FILE"] = writeFile(t, t.TempDir(), "rpc",
				strings.NewReplacer("ONE", one, "TWO", two, "HOST", freeport.Addr(t)).Replace(shape))
			r.start(t, "vpn-svc")
			r.ready(t)
			if !strings.Contains(r.out.String(), `"solana_rpc":`) {
				t.Errorf("no line about the RPC:\n%s", &r.out)
			}
			r.stop(t)
			r.silent(t)
		})
	}
}

// The platform changes a password by changing the role and then the file. What
// is open stays open; the next connection must use the new one.
func TestNewPasswordWithoutARestart(t *testing.T) {
	pg := newWorld(t).pg
	l := pg.newDatabase(t, "rotation")
	t.Setenv("DATABASE_BINDING_DIR", l.dir)
	for _, plain := range []string{"DATABASE_URL", "AUDIT_POSTGRES_DSN"} { // scripts/go-integration.sh sets them
		t.Setenv(plain, "")
	}
	if err := settings.Load(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pool, err := db.NewPool(ctx, db.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	handle, err := db.OpenSQL(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	both := func() error {
		if err := pool.Ping(ctx); err != nil {
			return err
		}
		return handle.PingContext(ctx)
	}
	if err := both(); err != nil {
		t.Fatal(err)
	}

	next, mark := nasty()
	pg.exec(t, "ALTER ROLE "+pgx.Identifier{l.role}.Sanitize()+" PASSWORD "+sqlString(next))
	endAll := func() {
		pool.Reset()
		pg.exec(t, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = "+sqlString(l.role))
	}
	endAll()
	err = both()
	if err == nil || !strings.Contains(err.Error(), "password authentication failed") {
		t.Fatalf("the old password should be refused: %v", err)
	}
	if strings.Contains(err.Error(), l.mark) || strings.Contains(err.Error(), mark) {
		t.Error("the driver's error has the password in it")
	}

	writeFile(t, l.dir, "password", next+"\n")
	endAll()
	if err := both(); err != nil {
		t.Fatalf("with the new file: %v", err)
	}
}

// A NATS login ends; the file with the next one arrives only after the server
// has refused the old one several times.
//
// What settings.Load has read stays in the process, and the clients of the other tests
// would use this login too. So the test has a process of its own.
func TestNewNATSLoginWithoutARestart(t *testing.T) {
	const own = "STARTUP_TEST_IN_OWN_PROCESS"
	if os.Getenv(own) == "" {
		t.Parallel()
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=2m")
		cmd.Env = append(os.Environ(), own+"=yes")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()+" ") {
			t.Fatalf("%v:\n%s", err, out)
		}
		return
	}
	b := startNATS(t)
	_, account := b.newAccount(t, false)
	creds, user, _ := newUser(t, account, 3*time.Second)
	dir := t.TempDir()
	t.Setenv("NATS_URL", b.srv.ClientURL())
	t.Setenv("NATS_CREDENTIALS_FILE", writeFile(t, dir, "nats.creds", creds))
	for _, unused := range []string{"DATABASE_BINDING_DIR", "REDIS_PASSWORD_FILE"} {
		t.Setenv(unused, "")
	}
	if err := settings.Load(); err != nil {
		t.Fatal(err)
	}
	nc, err := natsconn.Connect(b.srv.ClientURL(), nats.MaxReconnects(-1), nats.ReconnectWait(200*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	if !b.connected(t, user) {
		t.Fatal("not signed in with the file")
	}
	eventually(t, "the end of the first login", func() bool { return !nc.IsConnected() })
	time.Sleep(2 * time.Second) // about ten refusals
	if nc.IsClosed() {
		t.Fatal("the connection gave up")
	}
	creds, user, _ = newUser(t, account, 0)
	writeFile(t, dir, "nats.creds", creds)
	eventually(t, "the login with the new file", func() bool { return b.connected(t, user) })
}

// Without a login both test servers refuse, so the tests above prove something.
func TestNATSRefusesWithoutALogin(t *testing.T) {
	withPassword, _, _ := startPasswordNATS(t)
	for _, b := range []*broker{startNATS(t), withPassword} {
		if nc, err := nats.Connect(b.srv.ClientURL()); err == nil {
			nc.Close()
			t.Error("the test server lets everybody in")
		}
	}
}
