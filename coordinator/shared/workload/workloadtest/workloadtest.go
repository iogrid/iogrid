// Package workloadtest stands in for a cluster in tests: an API server that
// publishes its keys, and pods with the tokens that it has signed.
package workloadtest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Issuer and Namespace are those of the cluster.
const (
	Issuer    = "https://issuer.test"
	Namespace = "iogrid"
)

// ownToken is what a pod shows to the API server.
const ownToken = "token-of-the-pod"

// Cluster is the stand-in.
type Cluster struct {
	t      testing.TB
	server *httptest.Server

	mu     sync.Mutex
	key    *rsa.PrivateKey
	keyID  int
	broken bool
	looks  int
}

// New starts one that ends with the test.
func New(t testing.TB) *Cluster {
	t.Helper()
	c := &Cluster{t: t}
	c.Rotate()
	c.server = httptest.NewTLSServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.server.Close)
	return c
}

func (c *Cluster) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case r.Header.Get("Authorization") != "Bearer "+ownToken: // as a real one: nobody without an account
		w.WriteHeader(http.StatusUnauthorized)
	case r.URL.Path == "/.well-known/openid-configuration":
		// The address of the keys is that of the issuer, where no pod gets to.
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"jwks_uri":%q}`, Issuer, Issuer+"/openid/v1/jwks")
	case r.URL.Path == "/openid/v1/jwks":
		c.looks++
		if c.broken {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		public := c.key.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": c.id(),
			"n": encode(public.N.Bytes()), "e": encode(big.NewInt(int64(public.E)).Bytes()),
		}}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (c *Cluster) id() string { return fmt.Sprint("key-", c.keyID) }

// Rotate replaces the key: the one before is no longer published.
func (c *Cluster) Rotate() {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		c.t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.keyID = key, c.keyID+1
}

// Break makes the keys unreadable, or readable again.
func (c *Cluster) Break(broken bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.broken = broken
}

// Looks is how often somebody asked for the keys.
func (c *Cluster) Looks() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.looks
}

// Claims are those of a good token of the service account for the receiver, as
// Kubernetes writes them.
func Claims(account, receiver string) map[string]any {
	now := time.Now().Unix()
	return map[string]any{
		"iss": Issuer, "sub": "system:serviceaccount:" + Namespace + ":" + account,
		"aud": []string{workload.Audience(receiver)}, "iat": now, "nbf": now, "exp": now + 600,
		"kubernetes.io": map[string]any{"namespace": Namespace, "serviceaccount": map[string]string{"name": account}},
	}
}

// Token signs a token with these claims. header changes what stands in its header.
func (c *Cluster) Token(claims map[string]any, header ...map[string]any) string {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	h := map[string]any{"alg": "RS256", "kid": c.id()}
	for _, more := range header {
		maps.Copy(h, more)
	}
	content := part(c.t, h) + "." + part(c.t, claims)
	digest := sha256.Sum256([]byte(content))
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, digest[:])
	if err != nil {
		c.t.Fatal(err)
	}
	return content + "." + encode(signature)
}

// PublicKey is what everybody can read.
func (c *Cluster) PublicKey() *rsa.PublicKey {
	c.mu.Lock()
	defer c.mu.Unlock()
	return &c.key.PublicKey
}

func part(t testing.TB, v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return encode(b)
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Pod returns the environment of a pod under this service account, with a good
// token for each of the receivers.
func (c *Cluster) Pod(account string, receivers ...string) map[string]string {
	c.t.Helper()
	own, shown := c.t.TempDir(), c.t.TempDir()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.server.Certificate().Raw})
	c.write(own, "ca.crt", string(ca))
	c.write(own, "token", ownToken)
	c.write(own, "namespace", Namespace)
	for _, receiver := range receivers {
		c.write(shown, receiver, c.Token(Claims(account, receiver)))
	}
	u, err := url.Parse(c.server.URL)
	if err != nil {
		c.t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		c.t.Fatal(err)
	}
	return map[string]string{
		"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port,
		workload.ClusterDirVar: own, workload.DirVar: shown,
	}
}

// Setenv makes the process of the test such a pod.
func (c *Cluster) Setenv(t *testing.T, account string, receivers ...string) {
	t.Helper()
	for name, value := range c.Pod(account, receivers...) {
		t.Setenv(name, value)
	}
}

func (c *Cluster) write(dir, name, content string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

// Calls is what a receiver in the process of the test has counted: "caller
// result" and how often, without the zeros.
func Calls(t testing.TB, receiver string) map[string]int {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	for _, family := range families {
		if family.GetName() != "iogrid_workload_calls_total" {
			continue
		}
		for _, m := range family.GetMetric() {
			label := map[string]string{}
			for _, l := range m.GetLabel() {
				label[l.GetName()] = l.GetValue()
			}
			if n := int(m.GetCounter().GetValue()); n > 0 && label["receiver"] == receiver {
				calls[label["caller"]+" "+label["result"]] = n
			}
		}
	}
	return calls
}

// Counts holds the receiver against what do adds to its counter, and waits for
// it: a check runs beside the call.
func Counts(t testing.TB, receiver string, want map[string]int, do func()) {
	t.Helper()
	before := Calls(t, receiver)
	do()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, total := Calls(t, receiver), 0
		for kind := range got {
			if got[kind] -= before[kind]; got[kind] == 0 {
				delete(got, kind)
			}
			total += got[kind]
		}
		expected := 0
		for _, n := range want {
			expected += n
		}
		if maps.Equal(got, want) && total == expected {
			return
		}
		if total > expected || time.Now().After(deadline) {
			t.Fatalf("%s has counted %v, want %v", receiver, got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
