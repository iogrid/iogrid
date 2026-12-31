package programs

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
)

// aRegistry answers for example.test and its service for tokens, over TLS, on this machine.
type aRegistry struct {
	mu    sync.Mutex
	paths []string
	what  map[string]string // path: content
	open  bool              // asks nobody for a token
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (a *aRegistry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.paths = append(a.paths, r.Host+r.URL.String())
	if r.URL.Path == "/token" {
		_, _ = w.Write([]byte(`{"token":"for ` + r.URL.Query().Get("scope") + `"}`))
		return
	}
	if !a.open && r.Header.Get("Authorization") != "Bearer for repository:app:pull" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="https://example.test/token",service="example.test",scope="repository:app:pull"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch content, ok := a.what[r.URL.Path]; {
	case !ok:
		w.WriteHeader(http.StatusNotFound)
	case strings.HasPrefix(content, "https://"), strings.HasPrefix(content, "http://"):
		http.Redirect(w, r, content, http.StatusTemporaryRedirect)
	default:
		_, _ = w.Write([]byte(content))
	}
}

// registryAt is a Registry for which every name is this server.
func registryAt(t *testing.T, a http.Handler) *Registry {
	t.Helper()
	srv := httptest.NewTLSServer(a)
	t.Cleanup(srv.Close)
	r := newRegistry(nil, &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}) //nolint:gosec // a server of this test
	transport := r.client.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, srv.Listener.Addr().String())
	}
	return r
}

func TestAnImageGetsItsDigest(t *testing.T) {
	config := `{"architecture":"arm64","os":"linux"}`
	one := fmt.Sprintf(`{"config":{"digest":"%s","size":30},"layers":[{"digest":"%s","size":1048576},{"digest":"%s","size":1}]}`, digestOf(config), digestOf("x"), digestOf("y"))
	large := fmt.Sprintf(`{"config":{"digest":"%s","size":30},"layers":[{"digest":"%s","size":5242880}]}`, digestOf(config), digestOf("z"))
	list := fmt.Sprintf(`{"manifests":[{"digest":"%s","platform":{"os":"linux","architecture":"arm64"}},{"digest":"%s","platform":{"os":"linux","architecture":"amd64"}}]}`,
		digestOf("other"), digestOf(one))
	both := fmt.Sprintf(`{"manifests":[{"digest":"%s","platform":{"os":"linux","architecture":"arm64"}},{"digest":"%s","platform":{"os":"linux","architecture":"amd64"}}]}`,
		digestOf(large), digestOf(one))
	mac := fmt.Sprintf(`{"manifests":[{"digest":"%s","platform":{"os":"windows","architecture":"amd64"}},{"digest":"%s","platform":{"os":"linux","architecture":"arm64"}}]}`,
		digestOf("other"), digestOf(large))
	huge := fmt.Sprintf(`{"config":{"digest":"%s","size":30},"layers":[{"digest":"%s","size":%d}]}`, digestOf(config), digestOf("w"), int64(41)<<30)
	tooLarge := strings.Replace(both, digestOf(large), digestOf(huge), 1)
	noneGood := strings.Replace(strings.Replace(both, digestOf(one), digestOf(huge), 1), digestOf(large), digestOf("other"), 1)
	a := &aRegistry{what: map[string]string{
		"/v2/app/manifests/too-large": tooLarge, "/v2/app/manifests/none-good": noneGood, "/v2/app/manifests/" + digestOf(huge): huge,
		"/v2/app/manifests/half-away":           strings.Replace(both, digestOf(large), digestOf("away"), 1),
		"/v2/app/manifests/" + digestOf("away"): "http://example.test/v2/app/manifests/list",
		"/v2/app/manifests/both":                both, "/v2/app/manifests/mac": mac, "/v2/app/manifests/" + digestOf(large): large,
		"/v2/app/manifests/list": list, "/v2/app/manifests/" + digestOf(list): list, "/v2/app/manifests/" + digestOf(one): one,
		"/v2/app/manifests/latest": one, "/v2/app/blobs/" + digestOf(config): "https://example.test/v2/app/blobs/elsewhere",
		"/v2/app/blobs/elsewhere": config, "/v2/app/manifests/empty": `{}`, "/v2/app/manifests/html": `<html>`,
		"/v2/app/manifests/" + digestOf("a lie"): one, "/v2/app/manifests/down": "http://example.test/v2/app/manifests/list",
	}}
	r := registryAt(t, a)
	for _, c := range []struct{ image, processor, want string }{
		{"example.test/app:list", "amd64", "example.test/app@" + digestOf(list)},
		{"example.test/app:list@" + digestOf(list), "amd64", "example.test/app@" + digestOf(list)},
		{"example.test/app", "arm64", "example.test/app@" + digestOf(one)},
	} {
		got, err := r.Find(t.Context(), c.image, c.processor)
		if err != nil || got.Name != c.want || got.MiB != 2 {
			t.Errorf("%s: %+v, %v, want %s", c.image, got, err, c.want)
		}
	}
	// Without a processor: whatever the image is for, and the size of the larger one.
	for tag, want := range map[string]Image{
		"both":   {Name: "example.test/app@" + digestOf(both), MiB: 5},
		"mac":    {Name: "example.test/app@" + digestOf(mac), MiB: 5, Processor: "arm64"},
		"latest": {Name: "example.test/app@" + digestOf(one), MiB: 2, Processor: "arm64"},
		// One half is not there, or too large for a computer at home: the other one is as good as before.
		"list":      {Name: "example.test/app@" + digestOf(list), MiB: 2, Processor: "amd64"},
		"too-large": {Name: "example.test/app@" + digestOf(tooLarge), MiB: 2, Processor: "amd64"},
	} {
		if got, err := r.Find(t.Context(), "example.test/app:"+tag, ""); err != nil || got != want {
			t.Errorf("%s for whatever it has: %+v, %v, want %+v", tag, got, err, want)
		}
	}
	// No half is good: what is wrong with the first. And a registry that does not answer says nothing about a half.
	if _, err := r.Find(t.Context(), "example.test/app:none-good", ""); err == nil || !strings.Contains(err.Error(), "has 41 GB") {
		t.Errorf("no good half: %v", err)
	}
	if _, err := r.Find(t.Context(), "example.test/app:half-away", ""); !errors.Is(err, errRegistry) {
		t.Errorf("a half that nobody knows: %v", err)
	}
	for image, says := range map[string]string{
		"example.test/app:none":                 "no such tag",
		"example.test/app":                      "is for arm64",
		"example.test/app:empty":                "no image",
		"example.test/app:html":                 "no image",
		"example.test/app@" + digestOf("a lie"): "not what its digest says",
		"example.test:5000/app":                 "port 443 only",
	} {
		_, err := r.Find(t.Context(), image, "amd64")
		if fault := (*Fault)(nil); !errors.As(err, &fault) || fault.Field != "image" || !strings.Contains(fault.Message, says) {
			t.Errorf("%s: %v, want a fault with %q", image, err, says)
		}
	}
	if _, err := r.Find(t.Context(), "example.test/app:list", "riscv64"); err == nil || !strings.Contains(err.Error(), "no version for Linux on riscv64") {
		t.Errorf("another processor: %v", err)
	}
	// Never without encryption, also not when the registry says so.
	if _, err := r.Find(t.Context(), "example.test/app:down", "amd64"); !errors.Is(err, errRegistry) {
		t.Errorf("a redirect to http: %v", err)
	}
}

func TestTheRegistryIsAway(t *testing.T) {
	r := registryAt(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }))
	if _, err := r.Find(t.Context(), "example.test/app", "amd64"); !errors.Is(err, errRegistry) {
		t.Errorf("%v, want that nobody knows", err)
	}
}

// The address is one that a customer wrote: never one of ours, also not behind a redirect or as the service
// for tokens.
func TestOnlyPublicRegistriesAreAsked(t *testing.T) {
	for _, image := range []string{"localhost/app", "127.0.0.1/app", "10.0.0.1/app", "169.254.169.254/latest", "192.168.1.1/app"} {
		_, err := NewRegistry().Find(t.Context(), image, "amd64")
		if fault := (*Fault)(nil); !errors.As(err, &fault) || !strings.Contains(fault.Message, "cannot be reached from the internet") {
			t.Errorf("%s: %v", image, err)
		}
	}

	inside := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("an address of ours was asked") }))
	defer inside.Close()
	for what, answer := range map[string]http.HandlerFunc{
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, inside.URL+"/secret", http.StatusFound)
		},
		"token": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+inside.URL+`/token"`)
			w.WriteHeader(http.StatusUnauthorized)
		},
	} {
		outside := httptest.NewTLSServer(answer)
		// The first address counts as a public one, every other is looked at as in production.
		control := func(network, address string, c syscall.RawConn) error {
			if address == outside.Listener.Addr().String() {
				return nil
			}
			return publicnet.Control(network, address, c)
		}
		r := newRegistry(control, &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}) //nolint:gosec // a server of this test
		q := &question{client: r.client, base: outside.URL}
		_, _, err := q.manifest(t.Context(), "latest")
		if fault := (*Fault)(nil); !errors.As(err, &fault) || !strings.Contains(fault.Message, "cannot be reached from the internet") {
			t.Errorf("%s: %v", what, err)
		}
		outside.Close()
	}
}

func TestTheNameOfAnImage(t *testing.T) {
	for image, want := range map[string][3]string{
		"busybox":                      {"docker.io", "library/busybox", "latest"},
		"busybox:1.36":                 {"docker.io", "library/busybox", "1.36"},
		"example/app:2":                {"docker.io", "example/app", "2"},
		"docker.io/example/app":        {"docker.io", "example/app", "latest"},
		"index.docker.io/busybox":      {"docker.io", "library/busybox", "latest"},
		"ghcr.io/example/team/app:v1":  {"ghcr.io", "example/team/app", "v1"},
		"registry.example:443/app:v1":  {"registry.example:443", "app", "v1"},
		"ghcr.io/example/app:v1@sha2:": {"ghcr.io", "example/app", "sha2:"},
	} {
		host, repository, reference := parts(image)
		if got := [3]string{host, repository, reference}; got != want {
			t.Errorf("%s: %v, want %v", image, got, want)
		}
	}
}
