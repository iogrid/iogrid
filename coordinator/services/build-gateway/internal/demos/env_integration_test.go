//go:build integration

package demos

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// These tests need PostgreSQL in BUILD_GATEWAY_TEST_DATABASE_URL and empty the tables
// build_gateway_* there. Under the demos is the real builds.Service on the same database;
// only workloads-svc and the object store are stand-ins.

var bg = context.Background()

const (
	maker = "11111111-1111-4111-8111-111111111111"
	other = "22222222-2222-4222-8222-222222222222"
)

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	builds *builds.Service
	macs   *workloadclient.InMemory
	files  *s3artifact.InMemory
	credit *credittest.Ledger
	limits Limits
	off    bool
	// android: there are demos of apps for Android too.
	android bool
	// owner is whose Mac has a phone, "" when nobody asks for him: then its slices are only reserved.
	owner string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:55434/build_gateway_test?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(bg, 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err == nil {
		t.Cleanup(pool.Close)
		err = pool.Ping(ctx)
	}
	if err != nil {
		t.Skipf("no PostgreSQL: %v", err)
	}
	pg := store.NewPostgres(pool, nil)
	sealer, err := builds.NewSealer("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, pool: pool, macs: workloadclient.NewInMemory(nil), files: s3artifact.NewInMemory(), credit: credittest.New(),
		limits: Limits{settle: -1}} // each pod of a test has just started, and what is over ends at once all the same
	e.builds = builds.NewService(builds.Options{Android: true, Store: pg, Dispatcher: e.macs, Storage: e.files, Sealer: sealer, Credit: e.credit, Logger: slog.New(slog.DiscardHandler),
		Owner: func(context.Context, string) (string, error) { return e.owner, nil }})
	if err := errors.Join(pg.EnsureSchema(ctx), e.pod().EnsureSchema(ctx)); err != nil {
		t.Fatal(err)
	}
	e.sql(`TRUNCATE build_gateway_builds, build_gateway_files, build_gateway_demo_links, build_gateway_closed_workspaces CASCADE`)
	e.builds.AskAboutPhones(e.pod())
	return e
}

// pod is a build-gateway that has just started: it remembers nothing.
func (e *env) pod() *Service {
	e.t.Helper()
	var kitAndroid []byte
	if e.android {
		kitAndroid = kitOf(e.t, "run.sh", "echo android", "bin/phone", "the other program")
	}
	s, err := New(Options{
		Pool: e.pool, Builds: e.builds, On: !e.off, PageURL: "https://site.example/demo", DeviceURL: "wss://builds.example/",
		Kit: kitOf(e.t, "run.sh", "echo run", "bin/device", "the program"), KitAndroid: kitAndroid, Limits: e.limits, Logger: slog.New(slog.DiscardHandler),
		Direct: true, Stun: []string{"stun.example:3478"},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) sql(query string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(bg, query, args...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

func one[T any](e *env, query string, args ...any) (v T) {
	e.t.Helper()
	if err := e.pool.QueryRow(bg, query, args...).Scan(&v); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	return v
}

// ago makes the demo older: every time in its row moves back.
func (e *env) ago(id string, d time.Duration) {
	e.t.Helper()
	e.sql(`UPDATE build_gateway_demos SET created_at = created_at - $2::interval, claimed_until = claimed_until - $2::interval,
  ordered_at = ordered_at - $2::interval, begun_at = begun_at - $2::interval, device_at = device_at - $2::interval,
  picture_at = picture_at - $2::interval, viewer_seen_at = viewer_seen_at - $2::interval, lease_until = lease_until - $2::interval,
  none_at = none_at - $2::interval
 WHERE id = $1`, id, d)
}

// appZip is what a Mac returns for a simulator build.
func appZip(platform string, extra ...string) string {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	files := append([]string{"Shop.app/Info.plist", "<plist><array><string>" + platform + "</string></array></plist>", "Shop.app/Shop", strings.Repeat("code", 5000)}, extra...)
	for i := 0; i < len(files); i += 2 {
		w, _ := z.Create(files[i])
		_, _ = io.WriteString(w, files[i+1])
	}
	_ = z.Close()
	return b.String()
}

// built returns a build of the workspace that has succeeded with these results.
func (e *env) built(workspace string, results ...string) *builds.Build {
	e.t.Helper()
	return e.builtFor("", workspace, results...)
}

func (e *env) builtFor(platform, workspace string, results ...string) *builds.Build {
	e.t.Helper()
	b, err := e.builds.Submit(bg, workspace, "maker", "", builds.SubmitRequest{Platform: platform,
		GitURL: "https://example.com/app.git", GitRef: "main", BuildCommand: "make", ArtifactPaths: []string{"build/**"}})
	if err != nil {
		e.t.Fatal(err)
	}
	e.mac(b.ID, builds.StatusRunning)
	for i := 0; i < len(results); i += 2 {
		sum := sha256.Sum256([]byte(results[i+1]))
		if _, err := e.builds.PutResult(bg, b.ID, results[i], hex.EncodeToString(sum[:]), -1, builds.Origin{}, strings.NewReader(results[i+1])); err != nil {
			e.t.Fatal(err)
		}
	}
	return e.mac(b.ID, builds.StatusSucceeded)
}

// mac reports a status, as workloads-svc does on behalf of a Mac.
func (e *env) mac(id string, st builds.Status) *builds.Build {
	e.t.Helper()
	b, err := e.builds.UpdateStatus(bg, id, st, "", "mac-1", 0)
	if err != nil {
		e.t.Fatal(err)
	}
	now := time.Now()
	e.macs.SetState(id, workloadclient.State{Status: string(st), StartedAt: now})
	return b
}

// linkAndroid makes a link to an app for Android, in the workspace of the maker.
func (e *env) linkAndroid() (*Link, string) {
	e.t.Helper()
	b := e.builtFor(builds.PlatformAndroid, maker, "app-release-unsigned.apk", string(apktest.Shop.Unsigned()))
	l, err := e.pod().CreateLink(bg, by(maker, "maker"), b.ID, "", "", OwnLimits{})
	if err != nil {
		e.t.Fatal(err)
	}
	_, reference, _ := strings.Cut(l.URL, "#")
	return l, reference
}

// link makes a link and returns its reference. Each workspace is that of another person.
func (e *env) link(workspace string) (*Link, string) {
	e.t.Helper()
	return e.linkBy("somebody in "+workspace, workspace)
}

func (e *env) linkBy(person, workspace string) (*Link, string) {
	e.t.Helper()
	l, err := e.pod().CreateLink(bg, by(workspace, person), e.built(workspace, "Shop.app.zip", appZip("iPhoneSimulator")).ID, "", "", OwnLimits{})
	if err != nil {
		e.t.Fatal(err)
	}
	page, reference, _ := strings.Cut(l.URL, "#")
	if page != "https://site.example/demo" || !isKey(reference) {
		e.t.Fatalf("link %q", l.URL)
	}
	return l, reference
}

func (e *env) start(reference string) *Started {
	e.t.Helper()
	d, err := e.pod().Start(bg, reference)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

// round is one round of a new pod, with the order that it sends.
func (e *env) round() {
	e.t.Helper()
	s := e.pod()
	if err := s.Round(bg); err != nil {
		e.t.Fatal(err)
	}
	e.eventually("the order is sent", func() bool { return s.sending.Load() == 0 })
}

func (e *env) eventually(what string, ok func() bool) {
	e.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			e.t.Fatalf("waited 10 s: %s", what)
		}
	}
}

func (e *env) order(demo string) string {
	return one[string](e, `SELECT COALESCE(order_id, '') FROM build_gateway_demos WHERE id = $1`, demo)
}

func (e *env) state(d *Started) State {
	e.t.Helper()
	st, err := e.pod().StateFor(bg, d.ID, d.ViewerKey)
	if err != nil {
		e.t.Fatal(err)
	}
	return *st
}

func (e *env) ended(d *Started, want Reason) {
	e.t.Helper()
	if st := e.state(d); st.State != Ended || st.Reason != want {
		e.t.Fatalf("%s %s, want ended %s", st.State, st.Reason, want)
	}
}

// deviceKey is what the order carries as its secret.
func (e *env) deviceKey(demo string) string {
	e.t.Helper()
	job, err := e.builds.Job(bg, e.order(demo))
	if err != nil {
		e.t.Fatal(err)
	}
	return job.Secrets[secretKey]
}

func hexHash(key string) string { return hex.EncodeToString(hashOf(key)) }

func (e *env) hold(id string, req HoldRequest) *HoldAnswer {
	e.t.Helper()
	a, err := e.pod().Hold(bg, id, req)
	if err != nil {
		e.t.Fatalf("hold %+v: %v", req, err)
	}
	return a
}

// running brings a demo to its first picture, held by the pod "a:1". It returns the number
// of the lease.
func (e *env) running(d *Started) int64 {
	e.t.Helper()
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
	if !a.Mine {
		e.t.Fatalf("not mine: %+v", a)
	}
	e.round()
	e.mac(e.order(d.ID), builds.StatusRunning)
	e.round()
	if st := e.state(d); st.State != Starting {
		e.t.Fatalf("%+v", st)
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))})
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true, Picture: true})
	return a.Epoch
}

func refused(t *testing.T, what string, err error, want *Refusal) {
	t.Helper()
	var no *Refusal
	if !errors.As(err, &no) || no.Code != want.Code {
		t.Errorf("%s: %v, want %s", what, err, want.Code)
	}
}

// by is somebody with a key of a workspace.
func by(workspace, user string) auth.Identity {
	return auth.Identity{WorkspaceID: workspace, UserID: user, KeyName: "key of " + user}
}
