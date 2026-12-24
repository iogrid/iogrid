package workload

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ClusterDirVar names the folder with what Kubernetes gives a pod to talk to its
// API server: ca.crt, token, namespace.
const ClusterDirVar = "IOGRID_KUBERNETES_DIR"

const defaultClusterDir = "/var/run/secrets/kubernetes.io/serviceaccount"

const (
	// fetchTime is the most that one look at the API server takes.
	fetchTime = 5 * time.Second
	// pause is between two looks, whatever the first one came to: a flood of tokens
	// with unknown key ids asks no more often.
	pause = 10 * time.Second
	// firstPause is the pause of a pod that has read no keys yet. Each one is twice
	// as long as the one before, up to pause.
	firstPause = time.Second
	// keep is how long a list of keys is used. After that the API server is asked
	// first, so a key that the cluster has taken out is refused, also when nobody has
	// called for a month.
	keep = 10 * time.Minute
	// keepStale is how old the list may be while the API server does not answer. What
	// is judged by it is called stale.
	keepStale = time.Hour
)

var (
	errNoSuchKey = errors.New("no key of this cluster has this id")
	errNotYet    = errors.New("the API server has not answered yet")
)

// published is what the API server says about its tokens.
type published struct {
	issuer    string
	namespace string // of this pod
	keys      map[string]publicKey
	stale     bool // older than keep, and the API server does not answer
}

// cluster remembers it.
type cluster struct {
	read func(context.Context) (published, error)
	log  *slog.Logger

	mu     sync.Mutex
	known  published     // stays when a later look fails
	asked  time.Time     // when the look began that brought it
	err    error         // of the last look
	well   bool          // the last look worked
	wait   time.Duration // the pause after the last look
	next   time.Time     // no look before
	flight chan struct{}
	lines  hourly
}

func newCluster(log *slog.Logger) *cluster {
	api := apiServer{
		dir:  setting(ClusterDirVar, defaultClusterDir),
		host: os.Getenv("KUBERNETES_SERVICE_HOST"), // the kubelet sets them in every pod
		port: os.Getenv("KUBERNETES_SERVICE_PORT"),
	}
	c := &cluster{read: api.read, log: log}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.look(time.Now())
	return c
}

// key returns the key with this id. For an unknown one, and when the list is too old,
// the API server is asked first, once for all who need it, and not again before the
// pause is over; wait says whether to wait for its answer.
func (c *cluster) key(id string, wait bool) (published, publicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	k, known := c.known.keys[id]
	if known && now.Sub(c.asked) < keep {
		return c.known, k, nil
	}
	c.look(now)
	// While the API server is away, one look after the other fails. A key that still
	// counts does not wait for each of them: that one has just failed is answer enough.
	failed := c.err != nil && now.Before(c.next.Add(fetchTime))
	counts := known && now.Sub(c.asked) < keepStale
	if c.flight != nil && (!counts || !failed) {
		flight := c.flight
		if !wait {
			return published{}, publicKey{}, errNotYet
		}
		c.mu.Unlock()
		<-flight
		c.mu.Lock()
		k, known = c.known.keys[id]
	}
	age := time.Since(c.asked)
	switch {
	case known && age < keep:
		return c.known, k, nil
	case known && age < keepStale:
		p := c.known
		p.stale = true
		return p, k, nil
	case c.err != nil:
		return published{}, publicKey{}, c.err
	}
	return published{}, publicKey{}, errNoSuchKey
}

// look asks the API server in the background, unless somebody does or it is too
// soon. c.mu is held.
func (c *cluster) look(now time.Time) {
	if c.flight != nil || now.Before(c.next) {
		return
	}
	done := make(chan struct{})
	c.flight = done
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTime)
		defer cancel()
		p, err := c.read(ctx)

		c.mu.Lock()
		defer c.mu.Unlock()
		defer close(done)
		c.wait = min(max(2*c.wait, firstPause), pause)
		if err == nil {
			c.wait = pause
		}
		c.err, c.flight, c.next = err, nil, time.Now().Add(c.wait)
		if err != nil {
			c.well = false
			if n, due := c.lines.due("", time.Now()); due {
				attrs := []any{slog.Int("times", n), slog.String("error", err.Error())}
				if c.known.keys != nil {
					attrs = append(attrs, slog.Time("those_from_before_count_until", c.asked.Add(keepStale)))
				}
				c.log.Warn("the keys of the cluster cannot be read, and the calls go on", attrs...)
			}
			return
		}
		c.known, c.asked = p, now
		if !c.well {
			c.well = true
			c.log.Info("the keys of the cluster are read", slog.String("issuer", p.issuer),
				slog.String("namespace", p.namespace), slog.Int("keys", len(p.keys)))
		}
	}()
}

// apiServer is the one of the cluster that the pod runs in. It has the documents
// of the issuer itself, also where the issuer is an outside address (a managed
// cluster), so nothing outside is asked and jwks_uri is not followed. Reading them
// needs no right of our own: Kubernetes gives it to every service account (the
// ClusterRole system:service-account-issuer-discovery).
type apiServer struct{ dir, host, port string }

func (a apiServer) read(ctx context.Context) (published, error) {
	if a.host == "" || a.port == "" {
		return published{}, errors.New("KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are not set: this is no pod")
	}
	ca, err := os.ReadFile(filepath.Join(a.dir, "ca.crt"))
	if err != nil {
		return published{}, err
	}
	account, err := readToken(filepath.Join(a.dir, "token"))
	if err != nil {
		return published{}, err
	}
	namespace, err := os.ReadFile(filepath.Join(a.dir, "namespace"))
	if err != nil {
		return published{}, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return published{}, errors.New("no certificate in ca.crt")
	}
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
		// The credential is for the API server alone.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	get := func(path string, into any) error {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+net.JoinHostPort(a.host, a.port)+path, nil)
		if err != nil {
			return err
		}
		r.Header.Set("Authorization", "Bearer "+account)
		resp, err := client.Do(r)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("the API server answers %d for %s", resp.StatusCode, path)
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(into); err != nil {
			return fmt.Errorf("%s of the API server: %w", path, err)
		}
		return nil
	}

	var document struct {
		Issuer string `json:"issuer"`
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := errors.Join(get("/.well-known/openid-configuration", &document), get("/openid/v1/jwks", &set)); err != nil {
		return published{}, err
	}
	p := published{issuer: document.Issuer, namespace: strings.TrimSpace(string(namespace)), keys: map[string]publicKey{}}
	for _, j := range set.Keys {
		if k, good := j.key(); good {
			p.keys[j.ID] = k
		}
	}
	if p.issuer == "" || p.namespace == "" || len(p.keys) == 0 {
		return published{}, errors.New("the API server names no issuer or no key, or the namespace of the pod is empty")
	}
	return p, nil
}
