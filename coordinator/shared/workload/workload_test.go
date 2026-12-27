package workload_test

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// output collects the log of a service.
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

func (o *output) log() *slog.Logger { return slog.New(slog.NewJSONHandler(o, nil)) }

// lines are those that have all the words.
func (o *output) lines(words ...string) (found []string) {
next:
	for _, line := range strings.Split(strings.TrimSpace(o.String()), "\n") {
		for _, w := range words {
			if !strings.Contains(line, w) {
				continue next
			}
		}
		found = append(found, line)
	}
	return found
}

// receiver is a service with one route that only web and gateway-bff call.
func receiver(t *testing.T, name string, log *slog.Logger) *httptest.Server {
	t.Helper()
	return serve(t, workload.NewReceiver(name, log))
}

func serve(t *testing.T, rc *workload.Receiver) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(rc.From(workload.Web, workload.GatewayBFF)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values(workload.Header)) != 0 {
			t.Error("the handler still sees the token")
		}
		_, _ = io.WriteString(w, "served")
	})))
	t.Cleanup(srv.Close)
	return srv
}

// call must be served, whatever it shows.
func call(t *testing.T, client *http.Client, url string, tokens ...string) {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range tokens {
		r.Header.Add(workload.Header, token)
	}
	before := time.Now()
	resp, err := client.Do(r)
	if err != nil {
		t.Fatalf("the call was not served: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || string(body) != "served" {
		t.Fatalf("the call was not served: %d %s", resp.StatusCode, body)
	}
	if took := time.Since(before); took > 2*time.Second {
		t.Fatalf("the call waited %s", took)
	}
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func TestWhatAReceiverFinds(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, "finds", "x")
	out := &output{}
	srv := receiver(t, "finds", out.log())
	claims := func(change map[string]any) map[string]any {
		c := workloadtest.Claims(workload.GatewayBFF, "finds")
		for k, v := range change {
			if c[k] = v; v == nil {
				delete(c, k)
			}
		}
		return c
	}
	account := func(name string) map[string]any { return workloadtest.Claims(name, "finds") }
	now := time.Now().Unix()
	good := cluster.Token(claims(nil))
	parts := strings.Split(good, ".")
	sign := func(alg string, signature func(content []byte) []byte) string {
		t.Helper()
		head, err := json.Marshal(map[string]string{"alg": alg, "kid": "key-1"})
		if err != nil {
			t.Fatal(err)
		}
		content := encode(head) + "." + parts[1]
		return content + "." + encode(signature([]byte(content)))
	}
	withSecret := func(secret []byte) func([]byte) []byte {
		return func(content []byte) []byte {
			h := hmac.New(sha256.New, secret)
			h.Write(content)
			return h.Sum(nil)
		}
	}
	der, err := x509.MarshalPKIXPublicKey(cluster.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		tokens []string
		want   string
	}{
		{"no token", nil, "unknown missing"},
		{"an empty one", []string{""}, "unknown missing"},
		{"a good one", []string{good}, "gateway-bff ok"},
		{"of the other caller", []string{cluster.Token(account(workload.Web))}, "web ok"},
		{"the audience as one text", []string{cluster.Token(claims(map[string]any{"aud": "iogrid/finds"}))}, "gateway-bff ok"},
		{"for two receivers", []string{cluster.Token(claims(map[string]any{"aud": []string{"a", "iogrid/finds"}}))}, "gateway-bff ok"},

		{"wrong audience", []string{cluster.Token(workloadtest.Claims(workload.GatewayBFF, "billing-svc"))}, "gateway-bff audience"},
		{"the name of the receiver alone", []string{cluster.Token(claims(map[string]any{"aud": "finds"}))}, "gateway-bff audience"},
		{"no audience", []string{cluster.Token(claims(map[string]any{"aud": nil}))}, "gateway-bff audience"},
		{"for the API server", []string{cluster.Token(claims(map[string]any{"aud": workloadtest.Issuer}))}, "gateway-bff audience"},
		{"wrong issuer", []string{cluster.Token(claims(map[string]any{"iss": "https://other.test"}))}, "unknown issuer"},
		{"no issuer", []string{cluster.Token(claims(map[string]any{"iss": nil}))}, "unknown issuer"},

		{"a service that has no such call", []string{cluster.Token(account(workload.BuildGateway))}, "build-gateway caller"},
		{"an account that is no service", []string{cluster.Token(account("default"))}, "unknown caller"},
		{"the same name elsewhere", []string{cluster.Token(claims(map[string]any{"sub": "system:serviceaccount:other:web"}))}, "unknown caller"},
		{"no service account", []string{cluster.Token(claims(map[string]any{"sub": "web"}))}, "unknown caller"},
		{"nobody", []string{cluster.Token(claims(map[string]any{"sub": nil}))}, "unknown caller"},

		{"expired", []string{cluster.Token(claims(map[string]any{"exp": now - 70}))}, "gateway-bff time"},
		{"our clock is ahead", []string{cluster.Token(claims(map[string]any{"exp": now - 40}))}, "gateway-bff ok"},
		{"our clock is behind", []string{cluster.Token(claims(map[string]any{"nbf": now + 40, "iat": now + 40}))}, "gateway-bff ok"},
		{"of tomorrow", []string{cluster.Token(claims(map[string]any{"nbf": now + 86400, "exp": now + 87000}))}, "gateway-bff time"},
		{"without an end", []string{cluster.Token(claims(map[string]any{"exp": nil}))}, "unknown malformed"},
		{"an end that is a text", []string{cluster.Token(claims(map[string]any{"exp": "never"}))}, "unknown malformed"},

		{"algorithm none", []string{sign("none", func([]byte) []byte { return nil })}, "unknown signature"},
		{"no signature", []string{parts[0] + "." + parts[1] + "."}, "unknown signature"},
		{"HS256 with the public key", []string{sign("HS256", withSecret(der))}, "unknown signature"},
		{"HS256 with its PEM", []string{sign("HS256", withSecret(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))}, "unknown signature"},
		{"HS256 with its modulus", []string{sign("HS256", withSecret(cluster.PublicKey().N.Bytes()))}, "unknown signature"},
		{"RS512 in the header", []string{cluster.Token(claims(nil), map[string]any{"alg": "RS512"})}, "unknown signature"},
		{"the key of a stranger", []string{sign("RS256", func(content []byte) []byte {
			digest := sha256.Sum256(content)
			s, err := rsa.SignPKCS1v15(rand.Reader, stranger, crypto.SHA256, digest[:])
			if err != nil {
				t.Fatal(err)
			}
			return s
		})}, "unknown signature"},
		{"the words of another one", []string{parts[0] + "." + strings.Split(cluster.Token(account(workload.Web)), ".")[1] + "." + parts[2]}, "unknown signature"},
		{"an unknown key", []string{cluster.Token(claims(nil), map[string]any{"kid": "key-7"})}, "unknown signature"},
		{"no key", []string{cluster.Token(claims(nil), map[string]any{"kid": ""})}, "unknown malformed"},
		{"a demand in the header", []string{cluster.Token(claims(nil), map[string]any{"crit": []string{"b64"}})}, "unknown malformed"},

		{"two of them", []string{good, good}, "unknown malformed"},
		{"half of one", []string{parts[0] + "." + parts[1]}, "unknown malformed"},
		{"four parts", []string{good + "." + parts[2]}, "unknown malformed"},
		{"no base64", []string{parts[0] + "." + parts[1] + ".*"}, "unknown malformed"},
		{"no JSON", []string{"aaaa.bbbb.cccc"}, "unknown malformed"},
		{"far too long", []string{parts[0] + "." + parts[1] + "." + strings.Repeat("A", 9<<10)}, "unknown malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workloadtest.Counts(t, "finds", map[string]int{tc.want: 1}, func() { call(t, srv.Client(), srv.URL, tc.tokens...) })
		})
	}

	// Neither a token nor its signature is in a line, whatever was wrong with it.
	if text := out.String(); strings.Contains(text, parts[0]) || strings.Contains(text, "eyJ") || strings.Contains(text, "token-of-the-pod") {
		t.Errorf("a token is in the log:\n%s", text)
	}
	if lines := out.lines(`"result":"ok"`, `"caller":"gateway-bff"`); len(lines) != 1 || !strings.Contains(lines[0], `"expected":"web gateway-bff"`) {
		t.Errorf("want one line an hour for the good calls of gateway-bff, got %q", lines)
	}
	if lines := out.lines(`"result":"malformed"`); len(lines) != 1 || !strings.Contains(lines[0], `"from":"127.0.0.1"`) {
		t.Errorf("want one line an hour for what is no token, got %q", lines)
	}
}

// No change to a good token leaves one that is accepted, and none stops the service.
func TestChangedTokenIsNeverAccepted(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, "changed")
	rc := workload.NewReceiver("changed", slog.New(slog.DiscardHandler))
	good := cluster.Token(workloadtest.Claims(workload.Web, "changed"))
	const letters = "AZaz09-_.= {}\"\x00"
	const calls = 2000
	before := workloadtest.Calls(t, "changed")
	for range calls {
		b := []byte(good)
		for {
			for range 1 + mathrand.IntN(3) {
				if len(b) == 0 {
					break
				}
				at := mathrand.IntN(len(b))
				switch mathrand.IntN(3) {
				case 0:
					b[at] = letters[mathrand.IntN(len(letters))]
				case 1:
					b = append(b[:at], b[at+1:]...)
				default:
					b = b[:at]
				}
			}
			if string(b) != good {
				break
			}
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header[workload.Header] = []string{string(b)}
		rc.Count(r, workload.Web)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		total, got := 0, workloadtest.Calls(t, "changed")
		for kind, n := range got {
			total += n - before[kind]
		}
		if got["web ok"] != before["web ok"] {
			t.Fatalf("a changed token was accepted: %v", got)
		}
		if total == calls {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d calls were counted: %v", total, calls, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The cluster changes its key while the service runs. The first call with the new
// one counts as a good one, and brings one look at the API server.
func TestClusterChangesItsKey(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, "rotation")
	rc := workload.NewReceiver("rotation", slog.New(slog.DiscardHandler))
	srv := serve(t, rc)
	workloadtest.Counts(t, "rotation", map[string]int{"web ok": 1}, func() {
		call(t, srv.Client(), srv.URL, cluster.Token(workloadtest.Claims(workload.Web, "rotation")))
	})
	looks := cluster.Looks()
	old := cluster.Token(workloadtest.Claims(workload.Web, "rotation"))
	cluster.Rotate()
	rc.EndPause()
	workloadtest.Counts(t, "rotation", map[string]int{"web ok": 50}, func() {
		var all sync.WaitGroup
		token := cluster.Token(workloadtest.Claims(workload.Web, "rotation"))
		for range 50 {
			all.Go(func() { call(t, srv.Client(), srv.URL, token) })
		}
		all.Wait()
	})
	if n := cluster.Looks() - looks; n != 1 {
		t.Errorf("the API server was asked %d times for the new key", n)
	}
	workloadtest.Counts(t, "rotation", map[string]int{"unknown signature": 1}, func() { call(t, srv.Client(), srv.URL, old) })
}

// Nobody can say who calls while the keys cannot be read. That is counted, the
// calls go on, and none of them waits.
func TestKeysThatCannotBeRead(t *testing.T) {
	cluster := workloadtest.New(t)
	token := cluster.Token(workloadtest.Claims(workload.Web, "unreadable"))

	for name, set := range map[string]func(t *testing.T){
		"API server broken": func(*testing.T) { cluster.Break(true) },
		"API server silent": silentAPIServer,
		"sent elsewhere": func(t *testing.T) { // the credential of the pod is for the API server alone
			to := "https://" + net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"))
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, to+r.URL.Path, http.StatusTemporaryRedirect)
			}))
			t.Cleanup(srv.Close)
			apiServerAt(t, srv.Listener.Addr())
		},
		"no pod":         func(t *testing.T) { t.Setenv("KUBERNETES_SERVICE_HOST", "") },
		"no credential":  func(t *testing.T) { t.Setenv(workload.ClusterDirVar, t.TempDir()) },
		"another server": func(t *testing.T) { t.Setenv(workload.ClusterDirVar, otherAuthority(t)) },
	} {
		t.Run(name, func(t *testing.T) {
			cluster.Setenv(t, "unreadable")
			set(t)
			defer cluster.Break(false)
			out := &output{}
			srv := receiver(t, "unreadable", out.log())
			workloadtest.Counts(t, "unreadable", map[string]int{"unknown keys": 200, "unknown missing": 1}, func() {
				var all sync.WaitGroup
				for range 200 {
					all.Go(func() { call(t, srv.Client(), srv.URL, token) })
				}
				all.Go(func() { call(t, srv.Client(), srv.URL) })
				all.Wait()
			})
			if lines := out.lines("the keys of the cluster cannot be read"); len(lines) != 1 {
				t.Errorf("want one line that says why, got %q", lines)
			}
			if text := out.String(); strings.Contains(text, "eyJ") || strings.Contains(text, "token-of-the-pod") {
				t.Errorf("a token is in the log:\n%s", text)
			}
		})
	}
}

func apiServerAt(t *testing.T, addr net.Addr) {
	t.Helper()
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", host)
	t.Setenv("KUBERNETES_SERVICE_PORT", port)
}

// silentAPIServer takes connections and says nothing.
func silentAPIServer(t *testing.T) {
	t.Helper()
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	apiServerAt(t, silent.Addr())
}

// Calls that come faster than the API server answers do not pile up in memory.
func TestOnlyAFewChecksWait(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, "limit")
	silentAPIServer(t)
	rc := workload.NewReceiver("limit", slog.New(slog.DiscardHandler))
	token := cluster.Token(workloadtest.Claims(workload.Web, "limit"))
	for range 1000 {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(workload.Header, token)
		rc.Count(r, workload.Web)
	}
	if n := workloadtest.Calls(t, "limit")["unknown keys"]; n < 800 {
		t.Errorf("%d of 1000 calls are counted while the API server is silent, so the others wait", n)
	}
}

// increase() does not see the first call of a series that begins with it.
func TestSeriesBeginAtZero(t *testing.T) {
	workload.NewReceiver("zero", slog.New(slog.DiscardHandler))
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	results := map[string][]string{}
	for _, family := range families {
		for _, m := range family.GetMetric() {
			label := map[string]string{}
			for _, l := range m.GetLabel() {
				label[l.GetName()] = l.GetValue()
			}
			if label["receiver"] == "zero" && m.GetCounter().GetValue() == 0 {
				results[label["caller"]] = append(results[label["caller"]], label["result"])
			}
		}
	}
	want := map[string]string{"unknown": "audience caller issuer keys malformed missing signature time"}
	for _, caller := range []string{"admin", "antiabuse-svc-transparency-report", "billing-svc", "build-gateway", "gateway-bff", "program-gateway", "web", "workloads-svc"} {
		want[caller] = "audience caller stale time"
	}
	for caller, found := range results {
		slices.Sort(found)
		if got := strings.Join(found, " "); got != want[caller] {
			t.Errorf("%s: %s begin at zero, want %s", caller, got, want[caller])
		}
		delete(want, caller)
	}
	if len(want) > 0 {
		t.Errorf("no series: %v", want)
	}
}

// otherAuthority is a folder with a ca.crt that has not signed the certificate of
// the API server.
func otherAuthority(t *testing.T) string {
	t.Helper()
	other := httptest.NewUnstartedServer(nil)
	other.StartTLS()
	t.Cleanup(other.Close)
	dir := t.TempDir()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := *other.Certificate()
	template.PublicKey = nil
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"ca.crt":    string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		"token":     "token-of-the-pod",
		"namespace": workloadtest.Namespace,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// An installation may call its service accounts something else.
func TestOtherNamesOfTheAccounts(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, "names")
	t.Setenv(workload.AccountsVar, "web=shop-web\n gateway-bff=shop-gateway-bff nobody=x admin")
	out := &output{}
	srv := receiver(t, "names", out.log())
	for account, want := range map[string]string{
		"shop-web": "web ok", "shop-gateway-bff": "gateway-bff ok", "web": "unknown caller", "x": "unknown caller", "admin": "admin caller",
	} {
		workloadtest.Counts(t, "names", map[string]int{want: 1}, func() {
			call(t, srv.Client(), srv.URL, cluster.Token(workloadtest.Claims(account, "names")))
		})
	}
	if lines := out.lines(workload.AccountsVar, "nobody=x"); len(lines) != 1 {
		t.Errorf("a wrong entry is not named: %s", out)
	}
	if lines := out.lines(`"caller":"unknown"`, `"detail":"system:serviceaccount:iogrid:`); len(lines) != 1 {
		t.Errorf("want one line that names an account that nobody knows, got %q", lines)
	}
}

// Two callers with one service account cannot be told apart. Chance does not decide
// which one it was: it was neither, and the log says why.
func TestOneAccountForTwoCallers(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, "shared")
	for entry, account := range map[string]string{"web=shop gateway-bff=shop": "shop", "gateway-bff=web": "web"} {
		t.Setenv(workload.AccountsVar, entry)
		for range 20 { // it would be a walk through a map
			out := &output{}
			srv := receiver(t, "shared", out.log())
			workloadtest.Counts(t, "shared", map[string]int{"unknown caller": 1, "admin caller": 1}, func() {
				call(t, srv.Client(), srv.URL, cluster.Token(workloadtest.Claims(account, "shared")))
				call(t, srv.Client(), srv.URL, cluster.Token(workloadtest.Claims(workload.Admin, "shared")))
			})
			if lines := out.lines(`"level":"ERROR"`, `"account":"`+account+`"`, `"callers":"gateway-bff web"`); len(lines) != 1 {
				t.Fatalf("%s: want one line that names both, got %s", entry, out)
			}
		}
	}
}

// Each answer of the API server is looked at by itself.
func TestAnswersOfTheAPIServer(t *testing.T) {
	cluster := workloadtest.New(t)
	public := cluster.PublicKey()
	jwks := fmt.Sprintf(`{"keys":[{"kty":"RSA","use":"sig","alg":"RS256","kid":"key-1","n":%q,"e":"AQAB"}]}`, encode(public.N.Bytes()))
	document := fmt.Sprintf(`{"issuer":%q}`, workloadtest.Issuer)
	long := `{"x":"` + strings.Repeat("a", 1<<20) + `",` // longer than any real one, and good JSON

	for name, tc := range map[string]struct {
		status         int
		document, keys string
		issuer, want   string // of the token
		namespace      string // as the pod has it
	}{
		"good":                   {200, document, jwks, workloadtest.Issuer, "web ok", workloadtest.Namespace},
		"a page of a proxy":      {502, document, jwks, workloadtest.Issuer, "unknown keys", workloadtest.Namespace},
		"a refusal with content": {403, document, jwks, workloadtest.Issuer, "unknown keys", workloadtest.Namespace},
		"no issuer":              {200, `{}`, jwks, "", "unknown keys", workloadtest.Namespace},
		"no key":                 {200, document, `{"keys":[]}`, workloadtest.Issuer, "unknown keys", workloadtest.Namespace},
		"no namespace":           {200, document, jwks, workloadtest.Issuer, "unknown keys", "\n"},
		"a document too long":    {200, long + document[1:], jwks, workloadtest.Issuer, "unknown keys", workloadtest.Namespace},
		"keys too long":          {200, document, long + jwks[1:], workloadtest.Issuer, "unknown keys", workloadtest.Namespace},
	} {
		t.Run(name, func(t *testing.T) {
			var kept atomic.Bool
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !r.Close {
					kept.Store(true)
				}
				w.WriteHeader(tc.status)
				if r.URL.Path == "/openid/v1/jwks" {
					_, _ = io.WriteString(w, tc.keys)
					return
				}
				_, _ = io.WriteString(w, tc.document)
			}))
			defer api.Close()
			dir := t.TempDir()
			for file, content := range map[string]string{
				"ca.crt": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw})), "token": "token-of-the-pod", "namespace": tc.namespace,
			} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv(workload.ClusterDirVar, dir)
			apiServerAt(t, api.Listener.Addr())
			srv := receiver(t, "answers", slog.New(slog.DiscardHandler))
			claims := workloadtest.Claims(workload.Web, "answers")
			claims["iss"] = tc.issuer
			workloadtest.Counts(t, "answers", map[string]int{tc.want: 1}, func() { call(t, srv.Client(), srv.URL, cluster.Token(claims)) })
			if kept.Load() {
				t.Error("a connection to the API server stays open between two looks")
			}
		})
	}
}

// A service without a Receiver, as in the tests of its handlers, serves as before.
func TestNoReceiver(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(workload.Header, "x")
	w := httptest.NewRecorder()
	(*workload.Receiver)(nil).From(workload.Web)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, r)
	if w.Code != 204 {
		t.Errorf("%d", w.Code)
	}
}

// seen is a service that says which tokens it gets.
func seen(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var last atomic.Pointer[[]string]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values(workload.Header)
		last.Store(&values)
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, "served")
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		if p := last.Swap(nil); p != nil {
			return *p
		}
		return []string{"no call"}
	}
}

func TestTransport(t *testing.T) {
	out := &output{}
	before := slog.Default()
	slog.SetDefault(out.log())
	defer slog.SetDefault(before)

	dir := t.TempDir()
	t.Setenv(workload.DirVar, dir)
	billing, atBilling := seen(t)
	other, atOther := seen(t)
	client := &http.Client{Transport: workload.Transport(nil, map[string]string{
		workload.BillingSvc: billing.URL + "/", workload.IdentitySvc: "", workload.WorkloadsSvc: "::",
	})}
	put := func(name, content string) {
		t.Helper()
		// As the kubelet does it: another file under the same name.
		next := filepath.Join(dir, "next")
		if err := os.WriteFile(next, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(what string, got []string, want ...string) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: the receiver got %q, want %q", what, got, want)
		}
	}

	call(t, client, billing.URL)
	expect("no file", atBilling())
	put(workload.BillingSvc, "aaa.bbb.ccc\n")
	call(t, client, billing.URL)
	expect("a file", atBilling(), "aaa.bbb.ccc")
	put(workload.BillingSvc, "ddd.eee.fff")
	call(t, client, billing.URL)
	expect("a new file", atBilling(), "ddd.eee.fff")
	call(t, client, billing.URL, "from.the.outside")
	expect("a header that came in", atBilling(), "ddd.eee.fff")

	call(t, client, other.URL)
	expect("another host", atOther())
	call(t, client, other.URL, "from.the.outside")
	expect("a header that came in, to another host", atOther())
	call(t, client, billing.URL+"?to="+other.URL)
	expect("a redirect", atBilling(), "ddd.eee.fff")
	expect("the host it leads to", atOther())

	for name, content := range map[string]string{"empty": " \n", "two lines": "aaa\nbbb", "a letter that no header has": "a\x00b", "long": strings.Repeat("a", 9<<10)} {
		put(workload.BillingSvc, content)
		call(t, client, billing.URL, "from.the.outside")
		expect(name, atBilling())
	}
	if err := os.Remove(filepath.Join(dir, workload.BillingSvc)); err != nil {
		t.Fatal(err)
	}
	call(t, client, billing.URL)
	expect("the file is gone", atBilling())

	if lines := out.lines("cannot show who it is"); len(lines) != 1 || !strings.Contains(lines[0], `"receiver":"billing-svc"`) {
		t.Errorf("want one line an hour, got %q", lines)
	}
	if text := out.String(); strings.Contains(text, "aaa") || strings.Contains(text, "ddd") {
		t.Errorf("a token is in the log:\n%s", text)
	}

	// The request of the caller stays as it is.
	put(workload.BillingSvc, "ggg.hhh.iii")
	r, err := http.NewRequest(http.MethodGet, billing.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	expect("the last one", atBilling(), "ggg.hhh.iii")
	if r.Header.Get(workload.Header) != "" {
		t.Error("the token is in the request of the caller")
	}
}

// A whole call: a pod with its file, the network, the receiver with the keys of
// the cluster.
func TestFromTheFileToTheCount(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.GatewayBFF, "whole")
	srv := receiver(t, "whole", slog.New(slog.DiscardHandler))
	client := &http.Client{Transport: workload.Transport(srv.Client().Transport, map[string]string{"whole": srv.URL})}
	workloadtest.Counts(t, "whole", map[string]int{"gateway-bff ok": 40}, func() {
		var all sync.WaitGroup
		for range 40 {
			all.Go(func() { call(t, client, srv.URL) })
		}
		all.Wait()
	})
}
