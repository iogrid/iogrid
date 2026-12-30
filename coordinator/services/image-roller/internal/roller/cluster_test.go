package roller

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The way from the files of the kubelet to the API server: its certificate is checked, the
// token is read again for each call, and nobody gets the token at another address.
func TestInCluster(t *testing.T) {
	var tokens []string
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the program has followed a redirect")
	}))
	defer elsewhere.Close()
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, r.Header.Get("Authorization"))
		if r.URL.Path != "/api/v1/namespaces/iogrid" {
			http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
			return
		}
		_, _ = fmt.Fprint(w, `{"metadata": {"annotations": {"iogrid.org/roll-hold": "2030-01-01T00:00:00Z"}}}`)
	}))
	defer api.Close()

	dir := t.TempDir()
	write := func(name string, content []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at, err := url.Parse(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("IOGRID_KUBERNETES_DIR", dir)
	t.Setenv("KUBERNETES_SERVICE_HOST", at.Hostname())
	t.Setenv("KUBERNETES_SERVICE_PORT", at.Port())
	if _, err := InCluster(); err == nil {
		t.Error("a pod without a service account")
	}
	write("ca.crt", []byte("no certificate"))
	if _, err := InCluster(); err == nil {
		t.Error("a ca.crt without a certificate")
	}
	write("ca.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw}))
	c, err := InCluster()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.hold(t.Context()); err == nil {
		t.Error("a call without a token")
	}
	for _, token := range []string{"one\n", "two"} {
		write("token", []byte(token))
		if until, err := c.hold(t.Context()); err != nil || until != "2030-01-01T00:00:00Z" {
			t.Errorf("%q, %v", until, err)
		}
	}
	if _, err := c.read(t.Context(), Workloads[0]); err == nil {
		t.Error("a redirect is no object")
	}
	if !slices.Equal(tokens, []string{"Bearer one", "Bearer two", "Bearer two"}) {
		t.Errorf("the tokens %q", tokens)
	}

	// The certificate of another one.
	t.Setenv("KUBERNETES_SERVICE_HOST", "localhost")
	c, err = InCluster()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.hold(t.Context()); err == nil {
		t.Error("the certificate is for another name")
	}
}

// The policy refuses a patch that names the containers in another order than they have. Both
// images of the CronJob are written at once when main has the next version already.
func TestContainersKeepTheirOrder(t *testing.T) {
	var got []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var o object
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			t.Error(err)
		}
		o.Kind = cronJob
		got = nil
		for _, c := range o.containers() {
			got = append(got, c.Name+" "+c.Image)
		}
		_, _ = fmt.Fprint(w, "{}")
	}))
	defer api.Close()
	c := Cluster{URL: api.URL, HTTP: api.Client(), Token: func() (string, error) { return "one", nil }}
	for _, names := range [][]string{{itself, backup}, {backup, itself}} {
		live, want := &object{Kind: cronJob}, []string{}
		for _, name := range names {
			live.Spec.JobTemplate.Spec.Template.Spec.Containers = append(live.containers(), container{name, "old"})
			want = append(want, name+" new-"+name)
		}
		for range 40 {
			both := patch{images: map[string]string{itself: "new-" + itself, backup: "new-" + backup}}
			if err := c.write(t.Context(), Own, live, both); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("written %q, and they stand as %q", got, want)
			}
		}
	}
}
