//go:build integration

// The way of an app to an iPhone (ADR 0005), through the routes and against a real PostgreSQL.
// The names of some tests are agreed with the developers of the helper on the iPhone.

package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const (
	serviceToken = "the-service-token"
	mac          = "00000000-0000-4000-8000-000000000001"
)

// phones is two replicas of the service on one database and one object store.
type phones struct {
	*testing.T
	pods     [2]*httptest.Server
	installs [2]*install.Service
	builds   *builds.Service
	pool     *pgxpool.Pool
	files    *s3artifact.InMemory
	ahead    atomic.Int64 // how far the clock of the module is ahead

	mu      sync.Mutex
	trusted map[string]time.Time // since when, by the Mac
	before  []install.Period     // of all Macs
	away    error                // of who knows that
	ended   []string             // the workspaces whose demos end
	demos   error                // of who ends them
}

func (p *phones) now() time.Time               { return time.Now().Add(time.Duration(p.ahead.Load())) }
func (p *phones) later(d time.Duration)        { p.ahead.Add(int64(d)) }
func (p *phones) trust(id string, t time.Time) { p.mu.Lock(); defer p.mu.Unlock(); p.trusted[id] = t }
func (p *phones) askingFails(err error)        { p.mu.Lock(); defer p.mu.Unlock(); p.away = err }

func (p *phones) trustOf(_ context.Context, id string) (install.Trust, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return install.Trust{Since: p.trusted[id], Before: p.before}, p.away
}

// setUpAgain is what a Mac that is trusted looks like after that: the mark has ended.
func (p *phones) setUpAgain(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.before = append(p.before, install.Period{From: p.trusted[id], Until: time.Now()})
	delete(p.trusted, id)
}

func (p *phones) endDemos(_ context.Context, workspace string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ended = append(p.ended, workspace)
	return p.demos
}

func newPhones(t *testing.T, limits install.Limits, logger *slog.Logger) *phones {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := fmt.Sprintf("phones_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	cfg := admin.Config()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns = 20
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	p := &phones{T: t, pool: pool, files: s3artifact.NewInMemory(), trusted: map[string]time.Time{mac: time.Now().Add(-time.Hour)}}
	st := store.NewPostgres(pool, p.now)
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	p.builds = builds.NewService(builds.Options{Store: st, Dispatcher: workloadclient.NewInMemory(nil), Storage: p.files, Credit: credittest.New(), Logger: logger, Android: true})
	p.builds.EndsWith(p.endDemos)
	v := auth.NewStaticValidator()
	v.Add("key-of-ada", auth.Identity{WorkspaceID: "ada", Plan: "free"})
	v.Add("key-of-bob", auth.Identity{WorkspaceID: "bob", Plan: "free"})
	for i := range p.pods {
		p.installs[i] = install.New(install.Options{Store: st, Builds: p.builds, Storage: p.files, Trust: p.trustOf, Limits: limits, Now: p.now, Logger: logger})
		t.Cleanup(func() { _ = p.installs[i].Close(ctx) })
		r := chi.NewRouter()
		r.Use(sharedserver.BodySize(server.LargerBodies))
		server.New(p.deps(i, v, logger))(r)
		p.pods[i] = httptest.NewServer(r)
		t.Cleanup(p.pods[i].Close)
	}
	return p
}

func (p *phones) deps(pod int, v auth.Validator, logger *slog.Logger) server.Deps {
	return server.Deps{Service: p.builds, Validator: v, DispatchToken: dispatchToken, Logger: logger,
		Installs: p.installs[pod], InstallBase: "https://example.org", PublicBase: publicBase, ServiceToken: serviceToken}
}

// build is one that a trusted Mac has finished, with these results.
func (p *phones) build(key string, results map[string][]byte) string {
	p.Helper()
	return p.buildOn(mac, key, results)
}

func (p *phones) buildOn(provider, key string, results map[string][]byte) string {
	p.Helper()
	return p.finished(provider, key, iPhoneOrder, results)
}

const iPhoneOrder = `{"git_url":"https://example.org/app.git","git_ref":"0123456789012345678901234567890123456789","build_command":"make","artifact_paths":["build/*"]}`

func (p *phones) finished(provider, key, order string, results map[string][]byte) string {
	p.Helper()
	id, _ := submitted2(p.T, p.pods[0], key, order)["build_id"].(string)
	in := "/internal/v1/builds/" + id
	expect(p.T, p.pods[0], 200, "POST", in+"/status", "", `{"status":"running","provider_id":"`+provider+`"}`, internalHeaders())
	for name, content := range results {
		expect(p.T, p.pods[0], 201, "PUT", in+"/artifacts/"+name, "", string(content), internalHeaders("X-Iogrid-Sha256", sumOf(string(content)),
			"X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", provider, "X-Iogrid-Attempt-Id", "attempt-1"))
	}
	expect(p.T, p.pods[0], 200, "POST", in+"/status", "", `{"status":"succeeded","provider_id":"`+provider+`"}`, internalHeaders())
	return id
}

func submitted2(t *testing.T, ts *httptest.Server, key, order string) map[string]any {
	t.Helper()
	body, _ := expect(t, ts, 202, "POST", "/v1/builds", key, order, nil)
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func demoApp(bundleID, version string) map[string][]byte {
	return map[string][]byte{"Demo.xcarchive.zip": apptest.Archive("My Demo", bundleID, version, nil)}
}

type linkBody struct {
	ID, Status, Link, Kind string
	ExpiresAt              time.Time `json:"expires_at"`
	App                    map[string]any
	Rights                 install.Rights
}

// link returns the reference of a new link for a build.
func (p *phones) link(key, build string) string {
	p.Helper()
	return p.linkAnswer(key, build, "").reference(p.T)
}

func (p *phones) linkAnswer(key, build, body string) (l linkBody) {
	p.Helper()
	raw, _ := expect(p.T, p.pods[0], 201, "POST", "/v1/builds/"+build+"/install-links", key, body, nil)
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		p.Fatal(err)
	}
	return l
}

func (l linkBody) reference(t *testing.T) string {
	t.Helper()
	ref, ok := strings.CutPrefix(l.Link, "https://example.org/install/b#")
	if b, err := base64.RawURLEncoding.DecodeString(ref); !ok || err != nil || len(b) != 32 || len(ref) != 43 {
		t.Fatalf("no link: %q", l.Link)
	}
	return ref
}

type installed struct {
	Key  string `json:"installation_key"`
	Mark string `json:"maker_mark"`
	Name string
	Kind string

	Statement struct {
		SHA256 string
		Size   int64
	}
}

func refBody(ref string) string { return `{"reference":"` + ref + `"}` }

func tryBody(ref, attempt string) string {
	return `{"reference":"` + ref + `","attempt":"` + attempt + `"}`
}

// ask sends a request to one of the replicas and returns status, reason and body.
func (p *phones) ask(pod int, method, path, key, body string, headers ...string) (int, string, []byte, http.Header) {
	p.Helper()
	req, err := http.NewRequest(method, p.pods[pod].URL+path, strings.NewReader(body))
	if err != nil {
		p.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.Error(err) // not Fatal: also called outside of the goroutine of the test
		return 0, "", nil, nil
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		p.Error(err)
	}
	var e struct{ Error string }
	_ = json.Unmarshal(raw, &e)
	return resp.StatusCode, e.Error, raw, resp.Header
}

func (p *phones) wants(what string, status int, reason string, method, path, key, body string) []byte {
	p.Helper()
	got, why, raw, h := p.ask(0, method, path, key, body)
	if got != status || why != reason {
		p.Errorf("%s: %d %q, want %d %q: %s", what, got, why, status, reason, raw)
	}
	if h.Get("Cache-Control") != "no-store" {
		p.Errorf("%s: a cache may keep the answer", what)
	}
	return raw
}

func (p *phones) redeem(ref string) (in installed) {
	p.Helper()
	if err := json.Unmarshal(p.wants("use the link", 201, "", "POST", "/v1/installs", "", refBody(ref)), &in); err != nil {
		p.Fatal(err)
	}
	return in
}

func (p *phones) count(sql string, args ...any) (n int) {
	p.Helper()
	if err := p.pool.QueryRow(context.Background(), "SELECT count(*) FROM "+sql, args...).Scan(&n); err != nil {
		p.Fatal(err)
	}
	return n
}

const activeOwn = `build_gateway_installations WHERE kind = 'own' AND ended_at IS NULL`

// sweep deletes the files that nobody needs, and a minute later their rows.
func (p *phones) sweep() {
	p.Helper()
	for range 3 { // the first one may forget only what still needed the file
		if err := p.installs[0].Sweep(context.Background()); err != nil {
			p.Fatal(err)
		}
		p.later(time.Minute + time.Second)
	}
}

// --- the tests that are agreed ------------------------------------------------

func TestOwnLinkWorksOnce(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	for range 10 {
		ref := p.link("key-of-ada", build)
		var got, used atomic.Int64
		start := make(chan struct{})
		var all sync.WaitGroup
		for i := range 20 {
			all.Go(func() {
				<-start
				switch status, why, raw, _ := p.ask(i%2, "POST", "/v1/installs", "", refBody(ref)); {
				case status == 201:
					got.Add(1)
				case status == 410 && why == "link_used":
					used.Add(1)
				default:
					t.Errorf("%d %s", status, raw)
				}
			})
		}
		close(start)
		all.Wait()
		if got.Load() != 1 || used.Load() != 19 {
			t.Fatalf("%d keys, %d times used", got.Load(), used.Load())
		}
		if n := p.count(activeOwn); n != 1 {
			t.Fatalf("%d installations", n)
		}
		p.later(time.Minute + time.Second)
	}
}

func TestLookingDoesNotUseTheLink(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	l := p.linkAnswer("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")), "")
	ref := l.reference(t)
	for range 20 {
		var got map[string]any
		if err := json.Unmarshal(p.wants("look", 200, "", "POST", "/v1/install-links/lookup", "", refBody(ref)), &got); err != nil {
			t.Fatal(err)
		}
		if size, _ := got["size"].(float64); got["kind"] != "own" || got["name"] != "My Demo" || got["maker"] != "" || got["usable"] != true || size < 400 || got["minimum_ios"] != "17.0" || got["platform"] != "ios" || len(got) != 8 {
			t.Fatalf("answer: %v", got)
		}
		if end, err := time.Parse(time.RFC3339, fmt.Sprint(got["expires_at"])); err != nil || end.Sub(l.ExpiresAt).Abs() > time.Second {
			t.Fatalf("it ends at %v, and its maker heard %v", got["expires_at"], l.ExpiresAt)
		}
	}
	if in := p.redeem(ref); len(in.Key) != 43 {
		t.Errorf("no key: %+v", in)
	}
}

// The page behind the link is on another host than this service. Its browser asks first, and
// hides every answer that does not name the page's website, a refusal and its Retry-After too.
func TestInstalls_ThePageBehindTheLink(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ref := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))
	const look, page = "/v1/install-links/lookup", "https://example.org"
	from := func(origin, method, path, body string) (int, http.Header) {
		t.Helper()
		status, _, _, h := p.ask(0, method, path, "", body, "Origin", origin, "Content-Type", "application/json")
		if h.Get("Cache-Control") != "no-store" || h.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%s %s from %s: %v", method, path, origin, h)
		}
		return status, h
	}
	status, h := from(page, "OPTIONS", look, "")
	if status != 204 || h.Get("Access-Control-Allow-Origin") != page || h.Get("Access-Control-Allow-Methods") != "POST" ||
		h.Get("Access-Control-Allow-Headers") != "Content-Type" || h.Get("Vary") != "Origin" {
		t.Errorf("the browser asks: %d, %v", status, h)
	}
	reads := func(what string, want int, ref string) {
		t.Helper()
		if status, h := from(page, "POST", look, refBody(ref)); status != want || h.Get("Access-Control-Allow-Origin") != page ||
			h.Get("Access-Control-Expose-Headers") != "Retry-After" || (want == 503) != (h.Get("Retry-After") != "") {
			t.Errorf("%s: %d, %v", what, status, h)
		}
	}
	reads("a good link", 200, ref)
	reads("an unknown one", 404, install.NewSecret().Reveal())
	p.askingFails(errors.New("away"))
	reads("nobody knows the Mac", 503, ref)
	p.askingFails(nil)

	// Another website, and the call that uses a link up.
	for _, c := range []struct{ origin, path string }{
		{"https://evil.example", look}, {"http://example.org", look}, {"https://example.org.evil.example", look}, {"null", look}, {page, "/v1/installs"},
	} {
		if status, h := from(c.origin, "OPTIONS", c.path, ""); status != 405 || h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s asks for %s: %d, %v", c.origin, c.path, status, h)
		}
		if _, h := from(c.origin, "POST", c.path, refBody("")); h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s may read %s: %v", c.origin, c.path, h)
		}
	}
	p.redeem(ref)
	reads("a used one", 410, ref)
}

func TestUnknownIsNotUsed(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	good, used, expired := p.link("key-of-ada", build), p.link("key-of-ada", build), p.link("key-of-ada", build)
	p.redeem(used)
	last := map[byte]string{'A': "B", 'Q': "R", 'g': "h", 'w': "x"}
	other := "A"
	if good[0] == 'A' {
		other = "B"
	}
	for name, body := range map[string]string{
		"missing": "", "no reference": `{}`, "empty": refBody(""), "null": `{"reference":null}`, "a number": `{"reference":7}`, "no JSON": good,
		"cut": refBody(good[:42]), "cut to nothing": refBody(good[:1]), "longer": refBody(good + "A"), "changed": refBody(other + good[1:]),
		"with an =": refBody(good + "="), "a line break": refBody(good[:20] + `\n` + good[20:]),
		// The last character has two bits that mean nothing. Another spelling is no reference.
		"another spelling": refBody(good[:42] + last[good[42]]),
		"unknown":          refBody(install.NewSecret().Reveal()), "very long": refBody(strings.Repeat("A", 60<<10)),
	} {
		for _, path := range []string{"/v1/install-links/lookup", "/v1/installs"} {
			p.wants(name+" at "+path, 404, "link_unknown", "POST", path, "", body)
		}
	}
	// What is longer than any reference could be has a word of its own, and uses nothing up.
	for path, key := range map[string]string{"/v1/install-links/lookup": "", "/v1/installs": "", linksOf(build): "key-of-ada",
		"/internal/v1/workspaces/ada/builds/" + build + "/install-links": serviceToken} {
		p.wants("too large at "+path, 413, "too_large", "POST", path, key, refBody(good)+strings.Repeat(" ", 64<<10))
	}
	ends := func(when string) {
		t.Helper()
		for ref, why := range map[string]string{used: "link_used", expired: "link_expired"} {
			for _, path := range []string{"/v1/install-links/lookup", "/v1/installs"} {
				p.wants(when+" at "+path, 410, why, "POST", path, "", refBody(ref))
			}
		}
	}
	p.redeem(good) // it was not harmed by all that
	p.later(install.LinkLife + time.Second)
	ends("a day later")
	p.later(330 * 24 * time.Hour)
	p.sweep()
	p.later(24 * time.Hour)
	ends("after 11 months")
	// The installation from the last link has shown no sign of life, so it ends with the year,
	// and the file with it.
	p.later(40 * 24 * time.Hour)
	p.sweep()
	if n := len(p.files.Keys("installs/")); n != 0 {
		t.Errorf("%d files after a year", n)
	}
	for _, ref := range []string{used, expired} {
		p.wants("after more than 12 months", 404, "link_unknown", "POST", "/v1/installs", "", refBody(ref))
	}
}

func TestNewOwnInstallEndsTheOldOne(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	first := p.redeem(p.link("key-of-ada", build))
	p.wants("the first key", 200, "", "GET", "/v1/installs/current/app", first.Key, "")
	next := p.link("key-of-ada", build)
	p.wants("a link alone ends nothing", 200, "", "GET", "/v1/installs/current/app", first.Key, "")
	second := p.redeem(next)
	p.wants("the old key", 410, "replaced", "GET", "/v1/installs/current/app", first.Key, "")
	p.wants("the new key", 200, "", "GET", "/v1/installs/current/app", second.Key, "")
	if first.Key == second.Key || first.Mark != second.Mark || len(first.Mark) != 43 {
		t.Error("the key has to be a new one, and the mark the same")
	}
}

func TestTwoOwnLinksAtOnceLeaveOneKey(t *testing.T) {
	p := newPhones(t, install.Limits{DailyLinks: 1000}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	for range 50 {
		refs := [2]string{p.link("key-of-ada", build), p.link("key-of-ada", build)}
		var keys [2]string
		start := make(chan struct{})
		var both sync.WaitGroup
		for i, ref := range refs {
			both.Go(func() {
				<-start
				status, _, raw, _ := p.ask(i, "POST", "/v1/installs", "", refBody(ref))
				var in installed
				if err := json.Unmarshal(raw, &in); status != 201 || err != nil {
					t.Errorf("%d %s", status, raw)
				}
				keys[i] = in.Key
			})
		}
		close(start)
		both.Wait()
		if n := p.count(activeOwn); n != 1 {
			t.Fatalf("%d installations go on", n)
		}
		a, _, _, _ := p.ask(0, "GET", "/v1/installs/current/app", keys[0], "")
		b, _, _, _ := p.ask(1, "GET", "/v1/installs/current/app", keys[1], "")
		if a+b != 200+410 {
			t.Fatalf("the keys get %d and %d", a, b)
		}
	}
}

func TestCopyOfTheProjectIsTheSameApp(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	first := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))))
	p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.Example.DEMO", "2.0"))))
	p.wants("the key of the first project", 410, "replaced", "GET", "/v1/installs/current/app", first.Key, "")
}

func TestOwnInstallTouchesNothingElse(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ctx := context.Background()
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	other := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.other", "1.0"))))
	bobs := p.redeem(p.link("key-of-bob", p.build("key-of-bob", demoApp("org.example.demo", "1.0"))))
	mine := p.redeem(p.link("key-of-ada", build))
	// Nothing makes invitations yet. This is how one will lie in the table.
	guest := install.NewSecret()
	h := guest.Hash()
	if _, err := p.pool.Exec(ctx, `
INSERT INTO build_gateway_installations (key_hash, kind, maker_id, bundle_id, file_id, created_at, last_seen_at)
SELECT $1, 'invitation', maker_id, bundle_id, file_id, created_at, last_seen_at FROM build_gateway_installations
 WHERE maker_id = 'ada' AND bundle_id = 'org.example.demo'`, h[:]); err != nil {
		t.Fatal(err)
	}
	p.redeem(p.link("key-of-ada", build))
	p.wants("my old key", 410, "replaced", "GET", "/v1/installs/current/app", mine.Key, "")
	for what, key := range map[string]string{"my other app": other.Key, "the app of somebody else": bobs.Key, "an invitation": guest.Reveal()} {
		p.wants(what, 200, "", "GET", "/v1/installs/current/app", key, "")
	}
	if bobs.Mark == mine.Mark {
		t.Error("two makers have one mark")
	}
}

// Every request runs through the server as in production, with its log and its traces. None of
// them has a reference, a key or a mark, and no route has a place for one.
func TestNoSecretInARecord(t *testing.T) {
	var log syncBuffer
	logger := slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug, AddSource: true}))
	old := slog.Default()
	slog.SetDefault(logger)
	defer slog.SetDefault(old)
	spans := tracetest.NewInMemoryExporter()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(tracer)
	defer otel.SetTracerProvider(before)

	p := newPhones(t, install.Limits{}, logger)
	p.builds.EndsWith(p.endDemos)
	v := auth.NewStaticValidator()
	const apiKey = "the-secret-api-key-of-ada"
	v.Add(apiKey, auth.Identity{WorkspaceID: "ada", Plan: "free"})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	var router chi.Router
	mounted := make(chan struct{})
	go func() {
		ended <- sharedserver.Run(ctx, sharedserver.Options{ServiceName: "build-gateway", ListenAddr: address, Logger: logger, LongLivedStreams: true, LargerBodies: server.LargerBodies, SecretPaths: server.SecretPaths,
			Mount: func(r chi.Router) { server.New(p.deps(0, v, logger))(r); router = r; close(mounted) }})
	}()
	<-mounted
	p.pods[0] = &httptest.Server{URL: "http://" + address}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if c, err := net.Dial("tcp", address); err == nil {
			_ = c.Close()
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}

	build := p.build(apiKey, demoApp("org.example.demo", "1.0"))
	ref := p.link(apiKey, build)
	var behindTheFront linkBody
	if err := json.Unmarshal(p.wants("signed in", 201, "", "POST", "/internal/v1/workspaces/ada/builds/"+build+"/install-links", serviceToken, ""), &behindTheFront); err != nil {
		t.Fatal(err)
	}
	unused := behindTheFront.reference(t)
	p.wants("look", 200, "", "POST", "/v1/install-links/lookup", "", refBody(ref))
	attempt := install.NewSecret().Reveal()
	var in installed
	if err := json.Unmarshal(p.wants("use the link", 201, "", "POST", "/v1/installs", "", tryBody(ref, attempt)), &in); err != nil {
		t.Fatal(err)
	}
	p.wants("again", 201, "", "POST", "/v1/installs", "", tryBody(ref, attempt))
	p.wants("another attempt", 410, "link_used", "POST", "/v1/installs", "", tryBody(ref, unused))
	p.wants("half an attempt", 400, "invalid_attempt", "POST", "/v1/installs", "", tryBody(unused, attempt[:30]))
	p.wants("used", 410, "link_used", "POST", "/v1/installs", "", refBody(ref))
	p.wants("no JSON", 404, "link_unknown", "POST", "/v1/installs", "", unused)
	p.wants("the file", 200, "", "GET", "/v1/installs/current/app", in.Key, "")
	p.wants("the rights", 200, "", "GET", "/v1/installs/current/rights", in.Key, "")
	p.wants("what is installed", 200, "", "GET", current, in.Key, "")
	p.wants("a report", 204, "", "POST", events, in.Key, eventBody("installed", in.Statement.SHA256))
	p.wants("a report with secrets in it", 400, "invalid_event", "POST", events, in.Key, eventBody(in.Key, unused))
	p.wants("a report that is none", 400, "invalid_body", "POST", events, in.Key, in.Key)
	gone := p.redeem(p.link(apiKey, p.build(apiKey, demoApp("org.example.gone", "1.0"))))
	p.wants("remove", 204, "", "DELETE", current, gone.Key, "")
	p.wants("a reference as a key", 401, "key_unknown", "GET", "/v1/installs/current/app", unused, "")
	forAndroid := p.link(apiKey, p.androidBuild(apiKey, map[string][]byte{"app.apk": apktest.NewKey("Ada").Sign(apktest.Shop.Unsigned())}))
	file := p.address(forAndroid)
	p.wants("the file for Android", 200, "", "GET", file, "", "")
	if status, _, _, _ := p.ask(0, "HEAD", file, "", ""); status != 200 {
		t.Errorf("HEAD: %d", status)
	}
	for prefix, key := range map[string]string{"/v1/builds/": apiKey, "/internal/v1/workspaces/ada/builds/": serviceToken} {
		links := prefix + build + "/install-links"
		p.wants("the links", 200, "", "GET", links, key, "")
		p.wants("withdraw one", 204, "", "DELETE", links+"/"+p.linkAnswer(apiKey, build, "").ID, key, "")
		p.wants("withdraw nothing", 400, "unknown_result", "DELETE", links+"?file=nothing", key, "")
	}
	// Everything that fails on our side writes more into the log.
	p.askingFails(errors.New("who knows the Macs is away"))
	p.wants("trust unknown", 503, "trust_unknown", "POST", "/v1/installs", "", refBody(unused))
	p.askingFails(nil)
	p.files.Fail(errors.New("the store is away"))
	p.wants("no store", 503, "store_unavailable", "GET", "/v1/installs/current/app", in.Key, "")
	p.wants("no store for Android", 503, "store_unavailable", "GET", file, "", "")
	p.files.Fail(nil)
	p.trust(mac, time.Time{})
	p.wants("no trust", 410, "link_expired", "POST", "/v1/install-links/lookup", "", refBody(unused))
	p.trust(mac, time.Now().Add(-time.Hour))
	for _, table := range []string{"build_gateway_install_addresses", "build_gateway_installations", "build_gateway_install_links"} {
		if _, err := p.pool.Exec(context.Background(), "ALTER TABLE "+table+" RENAME TO "+table+"_away"); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(table, "addresses") {
			p.wants("the database fails", 500, "internal_error", "GET", file, "", "")
			p.wants("the database fails", 500, "internal_error", "POST", "/v1/install-links/download", "", refBody(forAndroid))
			continue
		}
		p.wants("the database fails", 500, "internal_error", "POST", "/v1/installs", "", tryBody(unused, attempt))
		for _, call := range [][2]string{{"GET", app}, {"GET", current}, {"POST", events}, {"DELETE", current}} {
			p.wants("the database fails", 500, "internal_error", call[0], call[1], in.Key, eventBody("installed", in.Statement.SHA256))
		}
	}
	stop()
	if err := <-ended; err != nil {
		t.Error(err)
	}

	traces, err := json.Marshal(spans.GetSpans())
	if err != nil {
		t.Fatal(err)
	}
	for _, span := range spans.GetSpans() { // what JSON leaves out
		traces = fmt.Appendf(traces, "%+v", span)
	}
	if !strings.Contains(string(traces), "/v1/installs") || !strings.Contains(log.String(), "a call failed") {
		t.Fatalf("nothing was recorded: %d bytes of traces, log: %s", len(traces), log.String())
	}
	inTheAddress := strings.Split(file, "/")[3]
	for what, secret := range map[string]string{"an address": inTheAddress, "a reference for Android": forAndroid, "a used reference": ref, "a reference": unused, "the attempt": attempt, "the key": in.Key, "a key that was removed": gone.Key, "the mark": in.Mark,
		"the API key": apiKey, "the service token": serviceToken} {
		if len(secret) < 10 {
			t.Fatalf("%s is empty", what)
		}
		raw, _ := base64.RawURLEncoding.DecodeString(secret)
		for form, text := range map[string]string{"itself": secret, "its first half": secret[:len(secret)/2], "in hex": hex.EncodeToString(raw)} {
			if text == "" {
				continue
			}
			if strings.Contains(log.String(), text) {
				t.Errorf("the log has %s: %s", what, form)
			}
			if bytes.Contains(traces, []byte(text)) {
				t.Errorf("a trace has %s: %s", what, form)
			}
		}
	}
	// The only variable parts of the paths are the build, the workspace and what the maker calls
	// a link by, and the address of a file for Android, which SecretPaths keeps out of the traces.
	seen := 0
	_ = chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.Contains(route, "install") {
			return nil
		}
		seen++
		if strings.ContainsAny(strings.NewReplacer("builds/{id}", "", "workspaces/{workspace}", "", "install-links/{link}", "", "install-files/{address}/{name}", "", "/*/", "/").Replace(route), "{*") {
			t.Errorf("%s %s has a place for something else", method, route)
		}
		return nil
	})
	if seen != 18 {
		t.Errorf("%d routes, not 18: does each of them have its request above?", seen)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// --- the answers ---------------------------------------------------------------

func TestInstalls_Answers(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	results := demoApp("org.example.demo", "1.0")
	results["Demo.entitlements"] = []byte(apptest.List("aps-environment", apptest.Text("production"), "com.apple.security.application-groups", "<array/>"))
	build := p.build("key-of-ada", results)
	l := p.linkAnswer("key-of-ada", build, "")
	sum, _ := l.App["sha256"].(string)
	size, _ := l.App["size"].(float64)
	if want := map[string]any{"platform": "ios", "name": "My Demo", "bundle_id": "org.example.demo", "version": "1.0", "build": "57", "minimum_ios": "17.0", "sha256": sum, "size": size}; fmt.Sprint(l.App) != fmt.Sprint(want) {
		t.Errorf("app: %v", l.App)
	}
	rights := install.Rights{Known: true, Programs: []install.ProgramRights{{BundleID: "org.example.demo",
		List: []install.Right{{Name: "aps-environment"}, {Name: "com.apple.security.application-groups", FreeAccount: true}}}}}
	if l.Status != "ready" || l.Kind != "own" || len(l.ID) != 32 || !reflect.DeepEqual(l.Rights, rights) {
		t.Errorf("answer: %+v", l)
	}
	if left := time.Until(l.ExpiresAt); left < 23*time.Hour || left > 24*time.Hour {
		t.Errorf("it can be used for %s", left)
	}
	raw := p.wants("use the link", 201, "", "POST", "/v1/installs", "", refBody(l.reference(t)))
	var got struct {
		installed
		MinimumIOS string `json:"minimum_ios"`
		Statement  map[string]any
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	built, err := time.Parse(time.RFC3339, fmt.Sprint(got.Statement["built_at"]))
	if err != nil || time.Since(built) > time.Minute {
		t.Errorf("built at %v, %v", built, err)
	}
	delete(got.Statement, "built_at")
	if want := map[string]any{"bundle_id": "org.example.demo", "version": "1.0", "build": "57", "sha256": sum, "size": size, "maker": ""}; fmt.Sprint(got.Statement) != fmt.Sprint(want) {
		t.Errorf("statement: %v", got.Statement)
	}
	if got.Kind != "own" || got.Name != "My Demo" || got.MinimumIOS != "17.0" || len(got.Key) != 43 || len(got.Mark) != 43 {
		t.Errorf("answer: %s", raw)
	}

	want := `{"known":true,"programs":[{"bundle_id":"org.example.demo","list":[{"name":"aps-environment","free_account":false},` +
		`{"name":"com.apple.security.application-groups","free_account":true}]}]}`
	if raw := p.wants("the rights", 200, "", "GET", "/v1/installs/current/rights", got.Key, ""); strings.TrimSpace(string(raw)) != want {
		t.Errorf("rights: %s", raw)
	}
	p.wants("the rights without a key", 401, "key_unknown", "GET", "/v1/installs/current/rights", "", "")

	// The file, in one piece and in two.
	status, _, whole, h := p.ask(1, "GET", "/v1/installs/current/app?sha256="+sum, got.Key, "")
	if status != 200 || sumOf(string(whole)) != sum || float64(len(whole)) != size || h.Get("ETag") != `"`+sum+`"` || h.Get("Accept-Ranges") != "bytes" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("%d, %d bytes, %v", status, len(whole), h)
	}
	_, _, a, _ := p.ask(0, "GET", "/v1/installs/current/app", got.Key, "", "Range", "bytes=0-99")
	status, _, b, h := p.ask(1, "GET", "/v1/installs/current/app", got.Key, "", "Range", "bytes=100-", "If-Range", `"`+sum+`"`)
	if status != 206 || len(a) != 100 || sumOf(string(a)+string(b)) != sum || h.Get("Content-Range") != fmt.Sprintf("bytes 100-%d/%d", len(whole)-1, len(whole)) {
		t.Errorf("in two pieces: %d, %d and %d bytes", status, len(a), len(b))
	}
	p.wants("another file", 404, "no_such_file", "GET", "/v1/installs/current/app?sha256="+sumOf("x"), got.Key, "")
	p.wants("no key", 401, "key_unknown", "GET", "/v1/installs/current/app", "", "")
	p.wants("a wrong key", 401, "key_unknown", "GET", "/v1/installs/current/app", install.NewSecret().Reveal(), "")
	p.wants("an API key", 401, "key_unknown", "GET", "/v1/installs/current/app", "key-of-ada", "")

	// What is recorded with it, and that only hashes are.
	var record string
	if err := p.pool.QueryRow(context.Background(), `SELECT to_jsonb(f)::text FROM build_gateway_install_files f`).Scan(&record); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"build_id": "` + build + `"`, `"provider_id": "` + mac + `"`, `"attempt_id": "attempt-1"`, `"mac_trusted_at": "`, `"commit": "0123456789012345678901234567890123456789"`,
		`"result_sha256": "` + sumOf(string(results["Demo.xcarchive.zip"])) + `"`, `"statement": null`} {
		if !strings.Contains(record, want) {
			t.Errorf("the record has no %s: %s", want, record)
		}
	}
	for _, table := range []string{"build_gateway_install_links", "build_gateway_installations", "build_gateway_install_files"} {
		var rows string
		if err := p.pool.QueryRow(context.Background(), `SELECT COALESCE(jsonb_agg(to_jsonb(x)), '[]')::text FROM `+table+` x`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{l.reference(t), got.Key} {
			bin, _ := base64.RawURLEncoding.DecodeString(secret)
			if strings.Contains(rows, secret) || strings.Contains(rows, hex.EncodeToString(bin)) || strings.Contains(rows, hex.EncodeToString([]byte(secret))) {
				t.Errorf("%s has a secret itself", table)
			}
		}
	}
}

func TestInstalls_WhatGetsNoLink(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	const late, stranger = "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	app := demoApp("org.example.demo", "1.0")
	p.trust(late, time.Now().Add(time.Hour))
	signed := map[string][]byte{"Demo.app.zip": apptest.Archive("Demo", "org.example.demo", "1", map[string][]byte{"embedded.mobileprovision": []byte("x")})}
	open, _ := submitted2(t, p.pods[0], "key-of-ada", iPhoneOrder)["build_id"].(string)
	two := p.build("key-of-ada", map[string][]byte{"A.ipa": app["Demo.xcarchive.zip"], "B.ipa": app["Demo.xcarchive.zip"]})
	for what, c := range map[string]struct {
		build, body string
		status      int
		reason      string
	}{
		"no build":              {"nothing", "", 404, "not_found"},
		"of somebody else":      {p.build("key-of-bob", app), "", 404, "not_found"},
		"has not ended":         {open, "", 409, "build_not_succeeded"},
		"no results":            {p.build("key-of-ada", nil), "", 422, "no_app"},
		"no app":                {p.build("key-of-ada", map[string][]byte{"notes.txt": []byte("x")}), "", 422, "no_app"},
		"signed":                {p.build("key-of-ada", signed), "", 422, "package_already_signed"},
		"the text is no app":    {p.build("key-of-ada", map[string][]byte{"a.txt": []byte("x")}), `{"file":"a.txt"}`, 422, "package_not_an_app"},
		"two apps":              {two, "", 409, "several_apps"},
		"one that is not there": {two, `{"file":"C.ipa"}`, 404, "no_such_file"},
		"another question":      {two, `{"for":"C.ipa"}`, 400, "invalid_body"},
		"another Mac":           {p.buildOn(stranger, "key-of-ada", app), "", 422, "mac_not_trusted"},
		"trusted afterwards":    {p.buildOn(late, "key-of-ada", app), "", 422, "mac_not_trusted"},
	} {
		p.wants(what, c.status, c.reason, "POST", "/v1/builds/"+c.build+"/install-links", "key-of-ada", c.body)
	}
	if n := p.count("build_gateway_install_links"); n != 0 {
		t.Errorf("%d links", n)
	}
	if keys := p.files.Keys("installs/"); len(keys) != 0 {
		t.Errorf("files are left: %v", keys)
	}
	if l := p.linkAnswer("key-of-ada", two, `{"file":"B.ipa"}`); l.Rights.Known || l.App["name"] != "My Demo" {
		t.Errorf("one of two: %+v", l)
	}
	if raw := p.wants("signed", 422, "package_already_signed", "POST", "/v1/builds/"+p.build("key-of-ada", signed)+"/install-links", "key-of-ada", ""); !strings.Contains(string(raw), "embedded.mobileprovision") {
		t.Errorf("the reason names no place: %s", raw)
	}
	p.askingFails(errors.New("away"))
	p.wants("nobody knows the Mac", 503, "trust_unknown", "POST", "/v1/builds/"+two+"/install-links", "key-of-ada", `{"file":"B.ipa"}`)
}

// A link is worth nothing any more once we do not trust the Mac, and it is not used up while
// nobody can say so.
func TestInstalls_TrustIsAskedEachTime(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ref := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))
	since := p.trusted[mac]
	for _, path := range []string{"/v1/install-links/lookup", "/v1/installs"} {
		p.askingFails(errors.New("away"))
		p.wants("not known", 503, "trust_unknown", "POST", path, "", refBody(ref))
		p.askingFails(nil)
		p.trust(mac, time.Time{})
		p.wants("not trusted any more", 410, "link_expired", "POST", path, "", refBody(ref))
		p.trust(mac, time.Now())
		p.wants("trusted again", 410, "link_expired", "POST", path, "", refBody(ref))
		p.trust(mac, since)
	}
	p.redeem(ref)
}

// A Mac that is set up again loses its mark. What it had built before that stays good: a link that is there, a link
// that is made later, also when the results have gone. What it builds afterwards gets none.
func TestInstalls_TheMacWasSetUpAgain(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	const links = "/v1/builds/%s/install-links"
	ready, untouched := p.build("key-of-ada", demoApp("org.example.demo", "1.0")), p.build("key-of-ada", demoApp("org.example.two", "1.0"))
	ref := p.link("key-of-ada", ready)
	p.setUpAgain(mac)
	p.wants("a link from before", 200, "", "POST", "/v1/install-links/lookup", "", refBody(ref))
	p.redeem(ref)
	p.redeem(p.link("key-of-ada", ready))
	p.redeem(p.link("key-of-ada", untouched))
	later := p.build("key-of-ada", demoApp("org.example.later", "1.0"))
	p.wants("a build of the new program", 422, "mac_not_trusted", "POST", fmt.Sprintf(links, later), "key-of-ada", "")
	// An administrator says no: that ends all of it.
	p.mu.Lock()
	p.before = nil
	p.mu.Unlock()
	p.wants("after a no", 422, "mac_not_trusted", "POST", fmt.Sprintf(links, ready), "key-of-ada", "")
}

// Behind gateway-bff the person is signed in. The route takes the service token only, and not
// from outside.
func TestInstalls_SignedIn(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	path := "/internal/v1/workspaces/ada/builds/" + build + "/install-links"
	p.wants("the service", 201, "", "POST", path, serviceToken, "")
	p.wants("another workspace", 404, "not_found", "POST", strings.Replace(path, "ada", "bob", 1), serviceToken, "")
	for what, key := range map[string]string{"no token": "", "an API key": "key-of-ada", "the token of the Macs": dispatchToken} {
		if status, _, _, _ := p.ask(0, "POST", path, key, ""); status != 401 {
			t.Errorf("%s: %d", what, status)
		}
	}
	if status, _, _, _ := p.ask(0, "POST", path, serviceToken, "", "X-Iogrid-From-Outside", "1"); status != 401 {
		t.Errorf("from outside: %d", status)
	}
}

// --- the file -------------------------------------------------------------------

// The owner of the workspace deletes his account.
func TestCloseWorkspace(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	const door = "/internal/v1/workspaces/ada"
	build, others := p.build("key-of-ada", demoApp("org.example.demo", "1.0")), p.build("key-of-bob", demoApp("org.example.bob", "1.0"))
	in, bob := p.redeem(p.link("key-of-ada", build)), p.redeem(p.link("key-of-bob", others))
	unused := p.link("key-of-ada", build)
	waiting, _ := submitted2(t, p.pods[0], "key-of-ada", iPhoneOrder)["build_id"].(string)

	p.wants("with the key of the customer", 401, "", "DELETE", door, "key-of-ada", "")
	p.wants("with nothing", 401, "", "DELETE", door, "", "")
	p.wants("the app is there", 200, "", "GET", "/v1/installs/current/app", in.Key, "")
	if _, err := p.pool.Exec(context.Background(), "ALTER TABLE build_gateway_install_links RENAME TO away"); err != nil {
		t.Fatal(err)
	}
	p.wants("the database fails half-way", 503, "unavailable", "DELETE", door, serviceToken, "")
	if _, err := p.pool.Exec(context.Background(), "ALTER TABLE away RENAME TO build_gateway_install_links"); err != nil {
		t.Fatal(err)
	}
	p.demos = errors.New("a demo goes on")
	p.wants("a demo does not end", 503, "unavailable", "DELETE", door, serviceToken, "")
	p.demos = nil
	refused := func(when string) {
		t.Helper()
		p.wants(when+", an order", 401, "invalid_api_key", "POST", "/v1/builds", "key-of-ada", iPhoneOrder)
		p.wants(when+", a build", 401, "invalid_api_key", "GET", "/v1/builds/"+build, "key-of-ada", "")
		p.wants(when+", a link", 401, "invalid_api_key", "POST", "/v1/builds/"+build+"/install-links", "key-of-ada", "")
		p.wants(when+", a link by the website", 410, "workspace_closed", "POST", door+"/builds/"+build+"/install-links", serviceToken, "")
	}
	refused("half-way")
	for range 2 {
		p.wants("the workspace is closed", 204, "", "DELETE", door, serviceToken, "")
	}
	refused("closed")
	if want := []string{"ada", "ada", "ada", "ada"}; !slices.Equal(p.ended, want) {
		t.Errorf("the demos of %q end, want %q", p.ended, want)
	}
	p.wants("the app on the phone", 410, "withdrawn", "GET", "/v1/installs/current/app", in.Key, "")
	p.wants("a link that nobody used", 410, "link_withdrawn", "POST", "/v1/installs", "", refBody(unused))
	if b, err := p.builds.Get(context.Background(), "ada", waiting); err != nil || !b.Status.Terminal() && !strings.HasPrefix(b.StatusNote, "cancel requested") {
		t.Errorf("a build goes on: %+v %v", b, err)
	}
	if err := p.builds.Purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.sweep()
	for _, key := range p.files.Keys("") {
		if strings.Contains(key, build) {
			t.Errorf("still in the store: %s", key)
		}
	}
	p.wants("somebody else's app", 200, "", "GET", "/v1/installs/current/app", bob.Key, "")
	p.link("key-of-bob", others)
	submitted2(t, p.pods[0], "key-of-bob", iPhoneOrder)
	p.wants("a workspace without a build", 204, "", "DELETE", "/internal/v1/workspaces/nobody", serviceToken, "")
}

func TestInstalls_TheFileStaysWhileItIsNeeded(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ctx := context.Background()
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	stored := func(when string, want int) {
		t.Helper()
		p.sweep()
		if n := len(p.files.Keys("installs/")); n != want {
			t.Fatalf("%s: %d files, want %d", when, n, want)
		}
		if n := p.count("build_gateway_install_files"); n != want {
			t.Fatalf("%s: %d rows, want %d", when, n, want)
		}
	}
	p.link("key-of-ada", build)
	p.later(23 * time.Hour)
	stored("while the link can be used", 1)
	p.later(2 * time.Hour)
	stored("when it has expired", 0)

	in := p.redeem(p.link("key-of-ada", build)) // the file is made once more
	// The results of the build go after three days. builds.Service has the real clock.
	if _, err := p.pool.Exec(ctx, `UPDATE build_gateway_builds SET submitted_at = submitted_at - interval '9 days', record = jsonb_set(record, '{finished_at}', '"2020-01-01T00:00:00Z"')`); err != nil {
		t.Fatal(err)
	}
	if err := p.builds.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(p.files.Keys("builds/")); n != 0 {
		t.Fatalf("%d results are left", n)
	}
	stored("without the results of the build", 1)
	p.wants("the file", 200, "", "GET", "/v1/installs/current/app", in.Key, "")
	in = p.redeem(p.link("key-of-ada", build)) // and a new link for it goes as well
	trust, _ := p.trustOf(ctx, mac)
	p.trust(mac, time.Time{})
	p.wants("its Mac is not trusted any more", 422, "mac_not_trusted", "POST", "/v1/builds/"+build+"/install-links", "key-of-ada", "")
	p.trust(mac, trust.Since)
	p.later(360 * 24 * time.Hour)
	stored("after 360 days", 1)
	p.wants("a sign of life", 200, "", "GET", "/v1/installs/current/app", in.Key, "")
	p.later(360 * 24 * time.Hour)
	stored("360 days after it", 1)
	p.later(6 * 24 * time.Hour)
	stored("a year after it", 0)
	p.wants("the key", 401, "key_unknown", "GET", "/v1/installs/current/app", in.Key, "")
	p.wants("the build without results", 422, "no_app", "POST", "/v1/builds/"+build+"/install-links", "key-of-ada", "")
}

// Two links at the same moment, on two replicas, share one file. A maker who does not wait
// gets the answer later.
func TestInstalls_TheFileIsMadeOnce(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	for range 10 {
		build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
		var all sync.WaitGroup
		for i := range 6 {
			all.Go(func() {
				if status, _, raw, _ := p.ask(i%2, "POST", "/v1/builds/"+build+"/install-links", "key-of-ada", ""); status != 201 {
					t.Errorf("%d %s", status, raw)
				}
			})
		}
		all.Wait()
		if n := p.count("build_gateway_install_files WHERE build_id = $1", build); n != 1 {
			t.Fatalf("%d files", n)
		}
	}
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	_, err := p.installs[0].NewLink(context.Background(), "ada", build, "", 0)
	for deadline := time.Now().Add(20 * time.Second); errors.Is(err, install.ErrMaking) && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		_, err = p.installs[1].NewLink(context.Background(), "ada", build, "", 0)
	}
	if err != nil {
		t.Errorf("without waiting: %v", err)
	}
}

// While links are made for a file that nobody needs so far, the sweep of another replica must
// not take it away from under one.
func TestInstalls_NoLinkWithoutItsFile(t *testing.T) {
	p := newPhones(t, install.Limits{DailyLinks: 1 << 20}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	ctx, stop := context.WithCancel(context.Background())
	var sweeps sync.WaitGroup
	sweeps.Go(func() {
		for ctx.Err() == nil {
			if err := p.installs[1].Sweep(ctx); err != nil && ctx.Err() == nil {
				t.Error(err)
			}
		}
	})
	made := 0
	for began := time.Now(); time.Since(began) < 8*time.Second; {
		p.later(2 * install.LinkLife) // the file is not needed any more, and old enough to go
		o, err := p.installs[0].NewLink(ctx, "ada", build, "", 10*time.Second)
		if errors.Is(err, install.ErrMaking) || errors.Is(err, install.ErrStoreAway) {
			continue // it had just gone; whoever asks again gets a new one
		}
		if err != nil {
			t.Fatal(err)
		}
		made++
		if _, err := p.installs[0].Lookup(ctx, o.Reference.Reveal()); err != nil {
			t.Fatalf("a new link: %v", err)
		}
	}
	stop()
	sweeps.Wait()
	if t.Logf("%d links", made); made < 20 {
		t.Error("too few to say anything")
	}
}

func randomBytes(n int) []byte { // that do not get smaller when they are packed
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// What the store does wrong is not the fault of the app: nothing is remembered, and the next
// try works. So it is when the replica is stopped in the middle.
func TestInstalls_AfterAFailure(t *testing.T) {
	var log syncBuffer
	p := newPhones(t, install.Limits{}, slog.New(slog.NewJSONHandler(&log, nil)))
	path := "/v1/builds/" + p.build("key-of-ada", demoApp("org.example.demo", "1.0")) + "/install-links"
	p.files.FailReads(500, errors.New("the store is away"))
	p.wants("the store fails", 503, "store_unavailable", "POST", path, "key-of-ada", "")
	p.files.FailReads(0, nil)
	p.wants("the next try", 201, "", "POST", path, "key-of-ada", "")

	// The store is full although it should not be, by our own count. That is what the maker hears
	// and what we have to look after.
	full := linksOf(p.build("key-of-ada", demoApp("org.example.demo", "1.5")))
	p.files.FailPuts(s3artifact.ErrFull)
	p.wants("the store is full", 507, "store_full", "POST", full, "key-of-ada", "")
	if s := log.String(); !strings.Contains(s, `"level":"ERROR","msg":"the object store takes nothing more, although there should be room`) {
		t.Errorf("nobody of us hears of it: %s", s)
	}
	p.files.FailPuts(nil)
	p.wants("when it has room again", 201, "", "POST", full, "key-of-ada", "")

	// It fails in the middle, and not even what is there can be deleted. The sweep does it, and
	// the room is taken until then.
	half := linksOf(p.build("key-of-ada", demoApp("org.example.half", "1.0")))
	p.files.FailPuts(errors.New("the store is away"))
	p.files.FailDeletes(errors.New("the store is away"))
	p.wants("the store fails in the middle", 503, "store_unavailable", "POST", half, "key-of-ada", "")
	p.files.FailPuts(nil)
	if n := p.count(filesTable + " WHERE state = 'gone' AND bytes > 0 AND bundle_id = 'org.example.half'"); n != 1 {
		t.Errorf("%d files still take their room, want that one", n)
	}
	p.files.FailDeletes(nil)
	p.sweep()
	if n := p.count(filesTable + " WHERE state = 'gone'"); n != 0 {
		t.Errorf("%d are left", n)
	}

	// A replica that died: its row is there, and nobody touches it.
	path = "/v1/builds/" + p.build("key-of-ada", demoApp("org.example.demo", "2.0")) + "/install-links"
	p.wants("a file", 201, "", "POST", path, "key-of-ada", "")
	if _, err := p.pool.Exec(context.Background(), `UPDATE build_gateway_install_files SET state = 'making' WHERE state = 'ready'`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.installs[1].NewLink(context.Background(), "ada", strings.Split(path, "/")[3], "", 0); !errors.Is(err, install.ErrMaking) {
		t.Errorf("while it may be at work: %v", err)
	}
	other := "/v1/builds/" + p.build("key-of-ada", demoApp("org.example.demo", "3.0")) + "/install-links"
	p.wants("a customer makes one file at a time", 503, "busy", "POST", other, "key-of-ada", "")
	p.later(6 * time.Minute)
	p.wants("when it was silent for 6 minutes", 201, "", "POST", path, "key-of-ada", "")

	if err := p.installs[1].Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.later(time.Second)
	build := strings.Split(other, "/")[3]
	if _, err := p.installs[1].NewLink(context.Background(), "ada", build, "", 5*time.Second); !errors.Is(err, install.ErrStoreAway) {
		t.Errorf("a replica that is stopped: %v", err)
	}
	p.wants("the other replica at once", 201, "", "POST", other, "key-of-ada", "")
}

func TestInstalls_HowOften(t *testing.T) {
	p := newPhones(t, install.Limits{DailyLinks: 3}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	for range 3 {
		p.link("key-of-ada", build)
	}
	p.wants("a fourth link", 429, "too_many_links", "POST", "/v1/builds/"+build+"/install-links", "key-of-ada", "")
	p.link("key-of-bob", p.build("key-of-bob", demoApp("org.example.demo", "1.0")))
	p.later(24*time.Hour + time.Second)
	p.link("key-of-ada", build)
}

// Whoever reads our database gets no link and no key out of it.
func TestInstalls_OnlyHashesAreKept(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ref := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))
	attempt := install.NewSecret().Reveal()
	var in installed
	if err := json.Unmarshal(p.wants("use the link", 201, "", "POST", "/v1/installs", "", tryBody(ref, attempt)), &in); err != nil {
		t.Fatal(err)
	}
	for what, secret := range map[string]string{"link": ref, "attempt": attempt, "key": in.Key} {
		raw, _ := base64.RawURLEncoding.DecodeString(secret)
		for _, table := range []string{"install_files", "makers", "install_links", "installations", "builds"} {
			for _, form := range []string{secret, fmt.Sprintf("%x", secret[:16]), fmt.Sprintf("%x", raw[:16])} {
				if n := p.count("build_gateway_"+table+" t WHERE strpos(row_to_json(t)::text, $1) > 0", form); n != 0 {
					t.Errorf("the table %s has the %s", table, what)
				}
			}
		}
	}
	if n := p.count("build_gateway_install_links WHERE reference_hash = sha256(convert_to($1, 'UTF8'))", ref); n != 1 {
		t.Errorf("%d rows with the hash of the link", n)
	}
}

// The sweep finds a file that nobody needs, and before it has locked it somebody makes a link
// for it. A view that takes its time makes that moment long.
func TestInstalls_ALinkWhileTheSweepDecides(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	p.link("key-of-ada", build)
	p.later(25 * time.Hour)
	ctx := context.Background()
	do := func(sql string) {
		t.Helper()
		if _, err := p.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	do(`ALTER TABLE build_gateway_installations RENAME TO held`)
	do(`CREATE VIEW build_gateway_installations AS SELECT * FROM held UNION ALL SELECT (NULL::held).* WHERE pg_sleep(1)::text = 'never'`)
	type result struct {
		gone []string
		err  error
	}
	done := make(chan result, 1)
	began := time.Now()
	go func() {
		gone, err := p.installs[0].Store.Collect(ctx, p.now(), 100)
		done <- result{gone, err}
	}()
	time.Sleep(300 * time.Millisecond)
	ref := p.link("key-of-ada", build)
	if time.Since(began) > 900*time.Millisecond {
		t.Skip("this machine is too slow to meet the moment")
	}
	if r := <-done; r.err != nil || len(r.gone) != 0 || time.Since(began) < time.Second {
		t.Errorf("the sweep takes %v away, %v, after %s", r.gone, r.err, time.Since(began))
	}
	do(`DROP VIEW build_gateway_installations`)
	do(`ALTER TABLE held RENAME TO build_gateway_installations`)
	p.redeem(ref)
}

// The service looks at a link before it uses it. A link that expires in between is decided by
// the store alone.
func TestInstalls_ExpiredBetweenLookAndUse(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ref, _ := install.ParseSecret(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))))
	end := p.now().Add(install.LinkLife + time.Second)
	if _, _, err := p.installs[0].Store.Redeem(context.Background(), ref.Hash(), install.NewSecret().Hash(), end); !errors.Is(err, install.ErrLinkExpired) {
		t.Errorf("a second too late: %v", err)
	}
	if n := p.count("build_gateway_installations"); n != 0 {
		t.Errorf("%d installations", n)
	}
	p.redeem(ref.Reveal()) // it was not used up
}

// On some installations every iPhone arrives with the same address, that of the entry. So a
// limit holds for one link or one key, and no stranger can use up that of others.
func TestInstalls_NobodyStopsTheOthers(t *testing.T) {
	defer server.SetPerSecret(5)()
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	spent, good := p.link("key-of-ada", build), p.link("key-of-ada", build)
	entry := []string{"X-Forwarded-For", "10.0.0.1"}
	ask := func(method, path, key, body string) (int, string) {
		status, _, _, h := p.ask(0, method, path, key, body, entry...)
		return status, h.Get("Retry-After")
	}
	const lookup, use, file = "/v1/install-links/lookup", "/v1/installs", "/v1/installs/current/app"
	stranger := func() {
		t.Helper()
		for i := range 200 {
			ref, path := install.NewSecret().Reveal(), lookup
			if i%2 == 0 {
				path = use
			}
			if i%5 == 0 {
				ref = "no reference"
			}
			if status, _ := ask("POST", path, "", refBody(ref)); status != 404 {
				t.Fatalf("an unknown link: %d", status)
			}
			if status, _ := ask("GET", file, ref, ""); status != 401 {
				t.Fatalf("an unknown key: %d", status)
			}
		}
	}

	stranger()
	for i := range 7 {
		want := 200
		if i >= 5 {
			want = 429
		}
		if status, again := ask("POST", lookup, "", refBody(spent)); status != want || (want == 429) != (again != "") {
			t.Fatalf("look %d at one link: %d, again after %q", i+1, status, again)
		}
	}
	if status, again := ask("POST", use, "", refBody(spent)); status != 429 || again == "" {
		t.Errorf("use the link that was looked at too often: %d, again after %q", status, again)
	}
	in := p.redeem(good)
	stranger()
	for i := range 6 {
		want := 200
		if i == 5 {
			want = 429
		}
		if status, _ := ask("GET", file, in.Key, ""); status != want {
			t.Fatalf("file %d with one key: %d, want %d", i+1, status, want)
		}
	}
	for _, call := range [][2]string{{"GET", "/v1/installs/current/rights"}, {"GET", current}, {"POST", events}, {"DELETE", current}} {
		if status, again := ask(call[0], call[1], in.Key, eventBody("installed", in.Statement.SHA256)); status != 429 || again == "" {
			t.Errorf("%s %s with the same key: %d, again after %q", call[0], call[1], status, again)
		}
	}
	p.redeem(p.link("key-of-ada", build))
}

// A build whose command has failed can return its app too, for whoever looks for the mistake.
// Nobody gets it onto an iPhone, whatever they call it.
func TestInstalls_NotFromAFailedBuild(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	app := string(demoApp("org.example.demo", "1.0")["Demo.xcarchive.zip"])
	for _, end := range []string{`"status":"failed","exit_code":65`, `"status":"timed_out","exit_code":124`} {
		raw, _ := expect(t, p.pods[0], 202, "POST", "/v1/builds", "key-of-ada", `{"git_url":"https://example.org/app.git","git_ref":"main",
			"build_command":"make","artifact_paths":["build/*"],"artifact_paths_on_failure":["build/*"]}`, nil)
		var order struct {
			ID string `json:"build_id"`
		}
		if err := json.Unmarshal([]byte(raw), &order); err != nil {
			t.Fatal(err)
		}
		in := "/internal/v1/builds/" + order.ID
		expect(t, p.pods[0], 200, "POST", in+"/status", "", `{"status":"running","provider_id":"`+mac+`"}`, internalHeaders())
		expect(t, p.pods[0], 201, "PUT", in+"/artifacts-on-failure/Demo.xcarchive.zip", "", app, internalHeaders("X-Iogrid-Sha256", sumOf(app),
			"X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", mac, "X-Iogrid-Attempt-Id", "attempt-1"))
		expect(t, p.pods[0], 200, "POST", in+"/status", "", `{"provider_id":"`+mac+`",`+end+`}`, internalHeaders())
		expect(t, p.pods[0], 200, "GET", "/v1/builds/"+order.ID+"/artifacts-on-failure/Demo.xcarchive.zip", "key-of-ada", "", nil)
		for _, body := range []string{"", `{"file":"Demo.xcarchive.zip"}`, `{"file":"../artifacts-on-failure/Demo.xcarchive.zip"}`} {
			p.wants(end, 409, "build_not_succeeded", "POST", "/v1/builds/"+order.ID+"/install-links", "key-of-ada", body)
		}
	}
	if n := p.count("build_gateway_install_links") + p.count("build_gateway_install_files"); n != 0 {
		t.Errorf("%d links and files", n)
	}
}
