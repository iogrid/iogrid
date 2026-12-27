// Package workload lets a coordinator service show which one it is, and lets the
// service that it calls check that (docs/adr/0004-paying-for-builds.md, section 8).
//
// Kubernetes puts a signed token into the pod of the caller. It says which
// service account runs there, for which one receiver it is (the audience) and
// until when: ten minutes. The kubelet replaces it in time. Transport sends it in
// a header of its own. A Receiver checks it against the keys that the API server
// of the cluster publishes, which is the only place it asks.
//
// The receiver counts what it finds and does nothing else: no call is refused or
// held up because of it. The service token (svcauth) is checked as before.
//
// web and admin send the same header: src/lib/workload.ts there.
package workload

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Header carries the token.
const Header = "X-Iogrid-Workload"

// The services that show who they are, and those that check it. Each runs under a
// service account of this name, unless AccountsVar says another one.
const (
	Admin              = "admin"
	BillingSvc         = "billing-svc"
	BuildGateway       = "build-gateway"
	GatewayBFF         = "gateway-bff"
	IdentitySvc        = "identity-svc"
	ProgramGateway     = "program-gateway"
	TransparencyReport = "antiabuse-svc-transparency-report"
	Web                = "web"
	WorkloadsSvc       = "workloads-svc"
)

// callers are all that send a token.
var callers = []string{Admin, BillingSvc, BuildGateway, GatewayBFF, ProgramGateway, TransparencyReport, Web, WorkloadsSvc}

// Audience is what a token for the receiver is made out to. A token for one
// receiver is worth nothing at another one.
func Audience(receiver string) string { return "iogrid/" + receiver }

// DirVar names the folder with the tokens, one file for each receiver, named like it.
const DirVar = "IOGRID_WORKLOAD_DIR"

// It lies in no folder that a volume with other secrets may take.
const defaultDir = "/var/run/secrets/iogrid-workload"

// longest is more than any token of a cluster has. The usual limit for all headers
// of a request together is far above it.
const longest = 8 << 10

// Transport returns a RoundTripper that shows who this service is. to holds the
// base URL of each receiver; a request to any other host, also after a redirect,
// goes without a token, and so does every request while there is no file. A header
// that came in from elsewhere never goes on. base nil means http.DefaultTransport.
func Transport(base http.RoundTripper, to map[string]string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	t := &transport{base: base, dir: setting(DirVar, defaultDir), receivers: map[string]string{}}
	for receiver, address := range to {
		if u, err := url.Parse(address); err == nil && u.Host != "" {
			t.receivers[strings.ToLower(u.Host)] = receiver
		}
	}
	return t
}

type transport struct {
	base      http.RoundTripper
	dir       string
	receivers map[string]string // by host
	lines     hourly
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	var token string
	if receiver, ok := t.receivers[strings.ToLower(r.URL.Host)]; ok {
		var err error
		if token, err = readToken(filepath.Join(t.dir, receiver)); err != nil {
			if n, ok := t.lines.due(receiver, time.Now()); ok {
				slog.Warn("this service cannot show who it is; its calls go on without",
					slog.String("receiver", receiver), slog.Int("calls", n), slog.String("error", err.Error()))
			}
		}
	}
	if _, had := r.Header[Header]; had || token != "" {
		r = r.Clone(r.Context())
		r.Header.Del(Header)
		if token != "" {
			r.Header.Set(Header, token)
		}
	}
	return t.base.RoundTrip(r)
}

// readToken reads the file at each call, because the kubelet replaces it: nothing
// is remembered that could be used beyond its end. Its errors never hold a token.
func readToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	// A character that no token has could make the request itself impossible.
	token := strings.TrimSpace(string(b))
	if token == "" || len(token) > longest || strings.Trim(token, base64URL+".") != "" {
		return "", errors.New(path + " holds no token")
	}
	return token, nil
}

const base64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

func setting(name, otherwise string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return otherwise
}
