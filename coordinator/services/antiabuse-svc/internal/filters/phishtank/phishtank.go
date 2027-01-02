// Package phishtank wraps the PhishTank "online-valid" JSON feed.
//
// The feed is a JSON array of objects, each containing a "url" field.
// With a registered application key it is at
//
//	https://data.phishtank.com/data/<api-key>/online-valid.json.gz
//
// and without one at
//
//	https://data.phishtank.com/data/online-valid.json.gz
//
// where one address may load it about 25 times a day. Only the packed
// file is there without a key: online-valid.json answers 404. Its terms
// of use (phishtank.org/terms.php) allow commercial use without charge.
// The cache is refreshed in the background (default 24h) and lookups
// are pure-memory O(1) against a normalised set of URLs.
package phishtank

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
)

// Name is the canonical backend identifier.
const Name = "phishtank"

// syntheticPhishHosts is the small built-in test corpus that lets the
// proxy-gateway integration test prove the phishing deny path is wired
// without registering for PhishTank's real feed (which requires a
// signed application — see #360 Part A scope guard). Any URL whose
// host matches an entry returns BLOCK. Production traffic should never
// hit these hosts.
//
//   - malware.testing.google.test — Google's published synthetic
//     malware test domain (https://testsafebrowsing.appspot.com)
//   - phishing-test.iogrid.org    — our own integration-test host
//
// The real PhishTank feed remains the authoritative source — these
// synthetics layer on top of it so cluster operators can verify the
// pre-flight wire-up at any time.
var syntheticPhishHosts = map[string]struct{}{
	"malware.testing.google.test": {},
	"phishing-test.iogrid.org":    {},
}

// Backend implements filters.Backend against the PhishTank feed.
type Backend struct {
	apiKey  string
	feedURL string
	refresh time.Duration
	client  *http.Client
	enabled bool

	mu       sync.RWMutex
	urls     map[string]struct{}
	loaded   atomic.Bool
	lastSync time.Time
}

// Options configure the Backend.
type Options struct {
	// APIKey is the PhishTank registered-app key (optional). With no
	// key the public unauthenticated URL is used.
	APIKey string
	// Refresh is the cache refresh interval (default 24h).
	Refresh time.Duration
	// Client is the HTTP client (default http.DefaultClient with a
	// 60s timeout).
	Client *http.Client
	// FeedURL overrides the feed location (used by tests).
	FeedURL string
}

// New constructs the backend. It does NOT block on the first feed
// fetch — call Start(ctx) to launch the background refresh loop.
func New(opts Options) *Backend {
	b := &Backend{
		apiKey:  opts.APIKey,
		feedURL: opts.FeedURL,
		refresh: opts.Refresh,
		client:  opts.Client,
		urls:    map[string]struct{}{},
		enabled: true,
	}
	if b.refresh <= 0 {
		b.refresh = 24 * time.Hour
	}
	if b.client == nil {
		b.client = &http.Client{Timeout: 60 * time.Second}
	}
	if b.feedURL == "" {
		if b.apiKey != "" {
			b.feedURL = "https://data.phishtank.com/data/" + b.apiKey + "/online-valid.json.gz"
		} else {
			b.feedURL = "https://data.phishtank.com/data/online-valid.json.gz"
		}
	}
	return b
}

// Name returns the backend slug.
func (b *Backend) Name() string { return Name }

// Enabled is true when the backend is configured to operate.
func (b *Backend) Enabled() bool { return b.enabled }

// Disable forces the backend into no-op mode.
func (b *Backend) Disable() { b.enabled = false }

// Start launches the background refresh loop. It performs one
// immediate fetch and then re-fetches every Options.Refresh interval.
// Returns immediately; cancelling ctx stops the loop.
func (b *Backend) Start(ctx context.Context) {
	// Without a key PhishTank gives the list about 25 times a day.
	go filters.KeepFresh(ctx, Name, b.refresh, time.Hour, b.Refresh)
}

// Refresh performs a single feed download + cache rebuild.
func (b *Backend) Refresh(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.feedURL, nil)
	if err != nil {
		return filters.WithoutURL(err)
	}
	req.Header.Set("User-Agent", "iogrid-antiabuse-svc/1.0")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("phishtank fetch: %w", filters.WithoutURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("phishtank fetch: status %d", resp.StatusCode)
	}
	next := map[string]struct{}{}
	err = eachURL(resp.Body, func(url string) {
		if u := normalizeURL(url); filters.IsURL(u) {
			next[u] = struct{}{}
		}
	})
	if err != nil {
		return fmt.Errorf("phishtank decode: %w", err)
	}
	if len(next) == 0 {
		return fmt.Errorf("phishtank fetch: %w", filters.ErrNoURL)
	}
	written := time.Now()
	if at, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil && at.Before(written) {
		written = at
	}
	b.mu.Lock()
	b.urls = next
	b.lastSync = written
	b.mu.Unlock()
	b.loaded.Store(true)
	return nil
}

// mostBytes is how long the unpacked feed can be, ten times what it has today.
const mostBytes = 256 << 20

// eachURL reads the feed, packed or not, row by row. A feed without its end is an error.
func eachURL(from io.Reader, do func(url string)) error {
	in := bufio.NewReader(from)
	if head, _ := in.Peek(2); len(head) == 2 && head[0] == 0x1f && head[1] == 0x8b {
		packed, err := gzip.NewReader(in)
		if err != nil {
			return err
		}
		in = bufio.NewReader(packed)
	}
	rows := json.NewDecoder(io.LimitReader(in, mostBytes))
	if begins, err := rows.Token(); err != nil {
		return err
	} else if begins != json.Delim('[') {
		return errors.New("it is not a list")
	}
	for rows.More() {
		var row struct {
			URL string `json:"url"`
		}
		if err := rows.Decode(&row); err != nil {
			return err
		}
		do(row.URL)
	}
	_, err := rows.Token()
	return err
}

// Size returns the number of cached URLs (used by ListFilters).
func (b *Backend) Size() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.urls)
}

// LastSync says when PhishTank wrote what was loaded last, or when it
// came if the answer does not say so.
func (b *Backend) LastSync() time.Time {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.lastSync
}

// URLs are the addresses of the feed, in no order.
func (b *Backend) URLs() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return slices.Collect(maps.Keys(b.urls))
}

// CheckURL performs the lookup against the cached set.
func (b *Backend) CheckURL(ctx context.Context, target string) filters.Result {
	// Synthetic test hosts win first — operators can verify the
	// phishing deny path without registering for PhishTank.
	if host := hostOf(target); host != "" {
		if _, hit := syntheticPhishHosts[host]; hit {
			return filters.NewBlock(Name, "phishtank_listed",
				"synthetic phish test host matched (proxy-gateway integration test)")
		}
	}
	if !b.enabled {
		return filters.NewAllow(Name)
	}
	n := normalizeURL(target)
	if n == "" {
		return filters.NewAllow(Name)
	}
	b.mu.RLock()
	_, hit := b.urls[n]
	b.mu.RUnlock()
	if hit {
		return filters.NewBlock(Name, "phishtank_listed",
			"PhishTank reports this URL as a verified phish")
	}
	return filters.NewAllow(Name)
}

// CheckDomain hook — phishtank is URL-only, but we DO honour the
// synthetic test corpus on the domain path too so SOCKS5 / CONNECT
// flows (which only know host:port) can prove the deny path.

// CheckDomain is mostly a no-op (PhishTank's real feed operates on
// URLs), but it DOES match the synthetic test corpus so SOCKS5 /
// HTTP-CONNECT flows (which surface host-only, no URL) can prove the
// deny path end-to-end. See syntheticPhishHosts.
func (b *Backend) CheckDomain(ctx context.Context, domain string) filters.Result {
	if _, hit := syntheticPhishHosts[strings.ToLower(strings.TrimSpace(domain))]; hit {
		return filters.NewBlock(Name, "phishtank_listed",
			"synthetic phish test host matched (proxy-gateway integration test)")
	}
	return filters.NewAllow(Name)
}

// hostOf returns the lower-cased host of a URL, or "" if the input
// isn't parseable.
func hostOf(raw string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return ""
	}
	// Quick parse — full url.Parse handles edge cases the integration
	// test never produces, so keep this tight.
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
	}
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.LastIndex(raw, "@"); i >= 0 {
		raw = raw[i+1:]
	}
	if i := strings.Index(raw, ":"); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

// normalizeURL lower-cases and strips a trailing slash so feed entries
// and lookups compare equal.
func normalizeURL(u string) string {
	u = strings.TrimSpace(strings.ToLower(u))
	u = strings.TrimSuffix(u, "/")
	return u
}
