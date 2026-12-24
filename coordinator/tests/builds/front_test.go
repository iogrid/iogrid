//go:build integration

package builds

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"gopkg.in/yaml.v3"
)

// front stands in for the public edge: it ends TLS, and lets a request through to a
// service only by the rules of infra/k8s/traefik/ingressroutes.yaml, with the headers
// that middlewares.yaml beside it adds and takes away. So the command and the Mac reach
// here what they reach in the real installation, and no more.
type front struct {
	api, build string // the addresses of api.iogrid.org and build.iogrid.org
	ca         string // the file with the certificate authority

	mu   sync.Mutex
	lost []string // what was asked for and has no way to a service here
}

type rule struct {
	match    ast.Expr
	priority int
	to       http.Handler // nil: a service that this test does not run
	headers  map[string]string
}

func newFront(t *testing.T, services ...*service) *front {
	t.Helper()
	f := &front{ca: filepath.Join(t.TempDir(), "ca.pem")}
	certificate := f.certificate(t)
	rules := publicRules(t, services)
	open := func(host string) string {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			for _, rule := range rules {
				if !matches(rule.match, host, r.URL.Path) {
					continue
				}
				if rule.to == nil {
					break
				}
				for name, value := range rule.headers {
					r.Header.Del(name)
					if value != "" {
						r.Header.Set(name, value)
					}
				}
				rule.to.ServeHTTP(rw, r)
				return
			}
			f.mu.Lock()
			f.lost = append(f.lost, r.Method+" "+host+r.URL.Path)
			f.mu.Unlock()
			http.NotFound(rw, r)
		}))
		srv.Config.ErrorLog = log.New(io.Discard, "", 0) // clients that hang up
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
		srv.EnableHTTP2 = true
		srv.StartTLS()
		t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
		return srv.URL
	}
	f.api, f.build = open("api.iogrid.org"), open("build.iogrid.org")
	return f
}

// publicRules reads the rules, the one that Traefik asks first at the front.
func publicRules(t *testing.T, services []*service) (rules []rule) {
	t.Helper()
	type object struct {
		Kind     string
		Metadata struct{ Name string }
		Spec     struct {
			Headers struct {
				Request map[string]string `yaml:"customRequestHeaders"`
			}
			Routes []struct {
				Match       string
				Priority    int
				Middlewares []struct{ Name string }
				Services    []struct{ Name, Scheme string }
			}
		}
	}
	read := func(file string) (all []object) {
		raw, err := os.ReadFile("../../../infra/k8s/traefik/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for docs := yaml.NewDecoder(bytes.NewReader(raw)); ; {
			var o object
			err := docs.Decode(&o)
			if errors.Is(err, io.EOF) {
				return all
			}
			if err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			all = append(all, o)
		}
	}
	headers := map[string]map[string]string{}
	for _, m := range read("middlewares.yaml") {
		headers[m.Metadata.Name] = m.Spec.Headers.Request
	}
	if len(headers["from-outside"]) == 0 {
		t.Fatal("middlewares.yaml has no from-outside with headers")
	}
	for _, doc := range read("ingressroutes.yaml") {
		if doc.Kind != "IngressRoute" {
			continue
		}
		for _, r := range doc.Spec.Routes {
			// Traefik writes its rules like an expression of Go.
			match, err := parser.ParseExpr(r.Match)
			if err != nil {
				t.Fatalf("%s: %v", r.Match, err)
			}
			to := rule{match: match, priority: r.Priority, headers: map[string]string{}}
			for _, m := range r.Middlewares {
				maps.Copy(to.headers, headers[m.Name])
			}
			for _, s := range services {
				if s.name == r.Services[0].Name {
					to.to = s.proxy(r.Services[0].Scheme)
				}
			}
			rules = append(rules, to)
		}
	}
	slices.SortStableFunc(rules, func(a, b rule) int { return b.priority - a.priority })
	return rules
}

func matches(e ast.Expr, host, path string) bool {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return matches(e.X, host, path)
	case *ast.UnaryExpr:
		return !matches(e.X, host, path)
	case *ast.BinaryExpr:
		if e.Op == token.LAND {
			return matches(e.X, host, path) && matches(e.Y, host, path)
		}
		return matches(e.X, host, path) || matches(e.Y, host, path)
	case *ast.CallExpr:
		want, err := strconv.Unquote(e.Args[0].(*ast.BasicLit).Value)
		if err != nil {
			panic(err)
		}
		switch name := e.Fun.(*ast.Ident).Name; name {
		case "Host":
			return host == want
		case "Path":
			return path == want
		case "PathPrefix":
			return strings.HasPrefix(path, want)
		case "PathRegexp":
			return regexp.MustCompile(want).MatchString(path)
		default:
			panic("a rule of Traefik that this test does not know: " + name)
		}
	}
	panic(fmt.Sprintf("a rule of Traefik that this test does not know: %T", e))
}

// proxy passes requests on to s. An answer of 502 says that s is away, as from
// Traefik.
func (s *service) proxy(scheme string) http.Handler {
	p := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: s.addr})
	p.FlushInterval = -1
	p.ErrorLog = log.New(io.Discard, "", 0)
	if scheme == "h2c" {
		p.Transport = &http2.Transport{AllowHTTP: true, DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}}
	}
	return p
}

// certificate makes a certificate for 127.0.0.1 and stores its authority in f.ca.
func (f *front) certificate(t *testing.T) tls.Certificate {
	t.Helper()
	sign := func(c, by *x509.Certificate, key, byKey *ecdsa.PrivateKey) []byte {
		c.NotBefore, c.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
		der, err := x509.CreateCertificate(rand.Reader, c, by, &key.PublicKey, byKey)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	var keys [2]*ecdsa.PrivateKey
	for i := range keys {
		var err error
		if keys[i], err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			t.Fatal(err)
		}
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "test"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	pemCA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: sign(ca, ca, keys[0], keys[0])})
	if err := os.WriteFile(f.ca, pemCA, 0o644); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{sign(leaf, ca, keys[1], keys[0])}, PrivateKey: keys[1]}
}

// client trusts the certificate.
func (f *front) client(t *testing.T) *http.Client {
	t.Helper()
	raw, err := os.ReadFile(f.ca)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(raw)
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}}
}
