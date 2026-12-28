//go:build integration

package phones

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// These tests need PostgreSQL in BUILD_GATEWAY_TEST_DATABASE_URL and empty the tables build_gateway_* there.
// Under the phones are the real demos and builds on the same database; only workloads-svc, the object store and
// billing-svc are stand-ins.

var bg = context.Background()

const (
	ours   = "11111111-1111-4111-8111-111111111111" // whose iPhones may stay
	theirs = "22222222-2222-4222-8222-222222222222"
	secret = "the keys of the viewers come from this text"
)

type env struct {
	t          *testing.T
	pool       *pgxpool.Pool
	builds     *builds.Service
	macs       *workloadclient.InMemory
	files      *s3artifact.InMemory
	credit     *credittest.Ledger
	off        bool // demos are switched off
	noAndroid  bool
	places     int // for phones at a time; 0 is the default, one
	whole      []string
	appsMost   int64              // of all apps of a phone together
	noKeep     bool               // the results of a build cannot be kept
	free       bool               // nothing is charged for data
	resizeKept bool               // the size of a phone that stays may change (the Mac trial has passed)
	looks      func(build string) // before the service looks for a build

	data    *s3artifact.InMemory // of the phones
	real    s3artifact.Storage   // in its place
	dataKey string
	most    int64    // of the data of all phones
	share   int64    // of one workspace
	kept    []string // the platforms whose data is kept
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
		data: s3artifact.NewInMemory(), dataKey: "the keys of the data are wrapped with this text", kept: []string{builds.PlatformAndroid, builds.PlatformIOS},
		whole: []string{builds.PlatformAndroid, builds.PlatformIOS}}
	e.builds = builds.NewService(builds.Options{Android: true, Store: pg, Dispatcher: e.macs, Storage: e.files, Sealer: sealer, Credit: e.credit, Logger: slog.New(slog.DiscardHandler)})
	if err := errors.Join(pg.EnsureSchema(ctx), e.demos().EnsureSchema(ctx), e.pod().EnsureSchema(ctx), e.pod().EnsureSchema(ctx)); err != nil {
		t.Fatal(err)
	}
	e.sql(`TRUNCATE build_gateway_phones, build_gateway_phone_openings, build_gateway_phone_files, build_gateway_builds, build_gateway_files, build_gateway_demo_links, build_gateway_closed_workspaces CASCADE`)
	return e
}

func (e *env) demos() *demos.Service {
	e.t.Helper()
	o := demos.Options{
		Pool: e.pool, Builds: keeper{e.builds, e.noKeep, e.looks}, On: !e.off, Whole: e.whole, PageURL: "https://site.example/demo", DeviceURL: "wss://builds.example/",
		Kit: kit(e.t), KitAndroid: kit(e.t), Logger: slog.New(slog.DiscardHandler), Limits: demos.Limits{Orders: e.places, Apps: e.appsMost},
	}
	if e.noAndroid {
		o.KitAndroid = nil
	}
	s, err := demos.New(o)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// pod is a build-gateway that has just started: it remembers nothing.
func (e *env) pod() *Service { return e.podWith(e.demos(), secret) }

func (e *env) podWith(d Demos, secret string) *Service {
	e.t.Helper()
	o := Options{Pool: e.pool, Demos: d, Builds: e.builds, Secret: secret, IPhones: []string{ours}, ResizeKept: e.resizeKept, Logger: slog.New(slog.DiscardHandler)}
	if e.dataKey != "" {
		var store s3artifact.Storage = e.data
		if e.real != nil {
			store = e.real
		}
		o.Data = &Data{Storage: store, Secret: e.dataKey, URL: "https://builds.example/", Platforms: e.kept, Most: e.most, Share: e.share}
	}
	if !e.free {
		o.Ledger = e.credit
	}
	s, err := New(o)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func kit(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	err := w.WriteHeader(&tar.Header{Name: "./run.sh", Mode: 0o755, Size: 4, Typeflag: tar.TypeReg})
	if err == nil {
		_, err = io.WriteString(w, "echo")
	}
	if err := errors.Join(err, w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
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

func iosApp() string {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range map[string]string{"Shop.app/Info.plist": "<plist><dict><key>CFBundleIdentifier</key><string>com.example.shop</string><key>CFBundleSupportedPlatforms</key><array><string>iPhoneSimulator</string></array></dict></plist>", "Shop.app/Shop": strings.Repeat("code", 5000)} {
		w, _ := z.Create(name)
		_, _ = io.WriteString(w, text)
	}
	_ = z.Close()
	return b.String()
}

// built is a build of the workspace that has succeeded with the app and these other results.
func (e *env) built(platform, workspace string, others ...string) string {
	e.t.Helper()
	b, err := e.builds.Submit(bg, workspace, "maker", "", builds.SubmitRequest{Platform: platform,
		GitURL: "https://example.com/app.git", GitRef: "main", BuildCommand: "make", ArtifactPaths: []string{"build/**"}})
	if err != nil {
		e.t.Fatal(err)
	}
	e.mac(b.ID, builds.StatusRunning)
	results := map[string]string{"Shop.app.zip": iosApp()}
	if platform == builds.PlatformAndroid {
		results = map[string]string{"app-release-unsigned.apk": string(apktest.Shop.Unsigned())}
	}
	for _, name := range others {
		results[name] = "text"
		if strings.HasSuffix(strings.ToLower(name), ".zip") {
			results[name] = iosApp()
		}
	}
	for name, body := range results {
		sum := sha256.Sum256([]byte(body))
		if _, err := e.builds.PutResult(bg, b.ID, name, hex.EncodeToString(sum[:]), -1, builds.Origin{}, strings.NewReader(body)); err != nil {
			e.t.Fatal(err)
		}
	}
	e.mac(b.ID, builds.StatusSucceeded)
	return b.ID
}

// mac reports a status, as workloads-svc does on behalf of a Mac.
func (e *env) mac(id string, st builds.Status) {
	e.t.Helper()
	if _, err := e.builds.UpdateStatus(bg, id, st, "", "mac-1", 0); err != nil {
		e.t.Fatal(err)
	}
	e.macs.SetState(id, workloadclient.State{Status: string(st), StartedAt: time.Now()})
}

func (e *env) make(workspace, build string, n NewPhone) *Phone {
	e.t.Helper()
	n.BuildID = build
	n.User = "somebody"
	p, err := e.pod().Make(bg, workspace, n)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// android makes a phone that stays, in our workspace.
func (e *env) android() *Phone {
	e.t.Helper()
	return e.make(ours, e.built(builds.PlatformAndroid, ours), NewPhone{})
}

func (e *env) open(p *Phone) *demos.Started {
	e.t.Helper()
	d, fresh, err := e.pod().Open(bg, ours, p.ID, Choice{})
	if err != nil || !fresh {
		e.t.Fatalf("fresh %v, %v", fresh, err)
	}
	return d
}

func (e *env) get(p *Phone) *Phone {
	e.t.Helper()
	now, err := e.pod().Get(bg, ours, p.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return now
}

func (e *env) list(workspace string) []Phone {
	e.t.Helper()
	all, err := e.pod().List(bg, workspace)
	if err != nil {
		e.t.Fatal(err)
	}
	return all
}

func (e *env) sweep() {
	e.t.Helper()
	if err := e.pod().Sweep(bg); err != nil {
		e.t.Fatal(err)
	}
}

// round is one round of the demos, with the order that it sends.
func (e *env) round(d *demos.Started) {
	e.t.Helper()
	if err := e.demos().Round(bg); err != nil {
		e.t.Fatal(err)
	}
	e.eventually("the order is sent, or the demo ended", func() bool {
		return one[bool](e, `SELECT order_id IS NOT NULL OR status = 'ended' FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
}

func (e *env) eventually(what string, ok func() bool) {
	e.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			e.t.Fatalf("waited 10 s: %s", what)
		}
	}
}

func (e *env) hold(d *demos.Started, req demos.HoldRequest) *demos.HoldAnswer {
	e.t.Helper()
	req.Relay = "a:1"
	a, err := e.demos().Hold(bg, d.ID, req)
	if err != nil {
		e.t.Fatalf("hold %+v: %v", req, err)
	}
	return a
}

func hashOf(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// picture brings an opening to its first picture, with its owner and his machine at the relay "a:1".
func (e *env) picture(d *demos.Started) (order string, epoch int64) {
	e.t.Helper()
	a := e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	e.round(d)
	order = one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID)
	e.mac(order, builds.StatusRunning)
	e.round(d)
	job, err := e.builds.Job(bg, order)
	if err != nil {
		e.t.Fatal(err)
	}
	e.hold(d, demos.HoldRequest{As: demos.AsDevice, KeySHA256: hashOf(job.Secrets["DEMO_DEVICE_KEY"])})
	e.hold(d, demos.HoldRequest{Epoch: a.Epoch, Viewer: true, Device: true, Picture: true, AgainSHA256: hashOf("again")})
	return order, a.Epoch
}

func refused(t *testing.T, what string, err error, want *demos.Refusal) {
	t.Helper()
	var no *demos.Refusal
	if !errors.As(err, &no) || no.Code != want.Code {
		t.Errorf("%s: %v, want %s", what, err, want.Code)
	}
}

// The whole life of a phone, as its owner goes through it.
func TestPhone_IsThereUntilItsOwnerDeletesIt(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	if p.Name != "My Android phone" || !p.Stays || p.State != Paused || p.Opening != nil || p.Platform != builds.PlatformAndroid {
		t.Fatalf("a new phone: %+v", p)
	}
	keys := map[string]bool{}
	for number := int64(1); number <= 4; number++ {
		d := e.open(p)
		keys[d.ViewerKey] = true
		if d.State.State != demos.Waiting || len(d.ViewerKey) != 43 {
			t.Fatalf("opened: %+v", d)
		}
		now := e.get(p)
		if now.State != Running || now.Opening.Number != number || now.Opening.State.State != demos.Waiting {
			t.Fatalf("opening %d: %+v", number, now)
		}
		order, _ := e.picture(d)
		if now = e.get(p); now.Opening.State.State != demos.Running || now.Opening.PictureAt == nil {
			t.Errorf("with a picture: %+v", now.Opening)
		}
		if err := e.pod().Pause(bg, ours, p.ID); err != nil {
			t.Fatal(err)
		}
		if now = e.get(p); now.State != Paused || now.Opening != nil || now.Last == nil || now.Last.Reason != demos.Paused {
			t.Errorf("paused: %+v %+v", now, now.Last)
		}
		e.round(d)
		if b, err := e.builds.Get(bg, ours, order); err != nil || !strings.Contains(b.StatusNote, "cancel requested") {
			t.Errorf("the machine of a paused phone goes on: %+v %v", b, err)
		}
		e.mac(order, builds.StatusCancelled)
	}
	if len(keys) != 4 {
		t.Errorf("%d keys in 4 openings", len(keys))
	}
	e.sql(`UPDATE build_gateway_phones SET created_at = created_at - interval '300 days', opened_at = opened_at - interval '290 days'`)
	e.sweep()
	if now := e.get(p); now.State != Paused {
		t.Errorf("after 300 days: %+v", now)
	}
}

// Two windows, two people of the workspace, two pods: one opening, and the same key for all.
func TestOpen_AtOnceIsOneOpening(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	var wait sync.WaitGroup
	got, fresh := make([]*demos.Started, 6), make([]bool, 6)
	for i := range got {
		pod := e.pod()
		wait.Go(func() {
			var err error
			if got[i], fresh[i], err = pod.Open(bg, ours, p.ID, Choice{}); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	first := 0
	for i, d := range got {
		if d == nil || d.ID != got[0].ID || d.ViewerKey != got[0].ViewerKey {
			t.Fatalf("%+v and %+v", d, got[0])
		}
		if fresh[i] {
			first++
		}
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demos`); n != 1 || first != 1 || e.get(p).Opening.Number != 1 {
		t.Errorf("%d demos, %d times a new one, number %d", n, first, e.get(p).Opening.Number)
	}
	if _, err := e.demos().StateFor(bg, got[0].ID, got[0].ViewerKey); err != nil {
		t.Errorf("the key of the page: %v", err)
	}
	// The key for the secrets was changed while a phone was open: its owner still gets in.
	d, again, err := e.podWith(e.demos(), secret+" is new").Open(bg, ours, p.ID, Choice{})
	if err != nil || again || d.ID != got[0].ID || d.ViewerKey == got[0].ViewerKey {
		t.Fatalf("%+v %v %v", d, again, err)
	}
	if _, err := e.demos().StateFor(bg, d.ID, d.ViewerKey); err != nil {
		t.Errorf("the key after the change: %v", err)
	}
}

// Opening and deleting at the same time: never a machine for a phone that is deleted.
func TestOpen_WhileItIsDeleted(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformAndroid, ours)
	for range 15 {
		p := e.make(ours, build, NewPhone{})
		opener, deleter := e.pod(), e.pod()
		var wait sync.WaitGroup
		var opened, deleted error
		wait.Go(func() { _, _, opened = opener.Open(bg, ours, p.ID, Choice{}) })
		wait.Go(func() { deleted = deleter.Delete(bg, ours, p.ID) })
		wait.Wait()
		if deleted != nil {
			t.Fatal(deleted)
		}
		if opened != nil && !errors.As(opened, new(*demos.Refusal)) {
			t.Errorf("open: %v", opened)
		}
		if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demos WHERE status <> 'ended'`); n != 0 {
			t.Fatalf("%d machines for a deleted phone", n)
		}
		if now := e.get(p); now.State != Deleted {
			t.Fatalf("%+v", now)
		}
	}
	// It was deleted between the look at the phone and the opening.
	p := e.make(ours, build, NewPhone{})
	late := e.podWith(meanwhile{e.demos(), func() { _ = e.pod().Delete(bg, ours, p.ID) }}, secret)
	_, _, err := late.Open(bg, ours, p.ID, Choice{})
	refused(t, "deleted a moment ago", err, ErrNoPhone)
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demos WHERE status <> 'ended'`); n != 0 {
		t.Errorf("%d machines", n)
	}
}

// meanwhile does something right before an opening.
type meanwhile struct {
	*demos.Service
	first func()
}

func (m meanwhile) StartOwned(ctx context.Context, link string, o demos.Opening) (*demos.Started, bool, error) {
	m.first()
	return m.Service.StartOwned(ctx, link, o)
}

func nothing(pgx.Tx) error { return nil }

// Nobody of another workspace hears that there is such a phone.
func TestPhone_OfAnotherWorkspace(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	s := e.pod()
	_, err := s.Get(bg, theirs, p.ID)
	refused(t, "get", err, ErrNoPhone)
	_, _, err = s.Open(bg, theirs, p.ID, Choice{})
	refused(t, "open", err, ErrNoPhone)
	refused(t, "pause", s.Pause(bg, theirs, p.ID), ErrNoPhone)
	refused(t, "delete", s.Delete(bg, theirs, p.ID), ErrNoPhone)
	_, err = s.Change(bg, theirs, p.ID, "Mine now", "")
	refused(t, "rename", err, ErrNoPhone)
	if err := s.Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	_, err = s.BringBack(bg, theirs, p.ID)
	refused(t, "bring back", err, ErrNoPhone)
	if now := e.get(p); now.Name != p.Name || now.State != Deleted {
		t.Errorf("%+v", now)
	}
	if all := e.list(theirs); len(all) != 0 {
		t.Errorf("their list: %+v", all)
	}
	// And nobody makes a phone with the app of another one.
	_, err = s.Make(bg, theirs, NewPhone{BuildID: p.BuildID})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("made with the build of another workspace: %v", err)
	}
}

// Deleted: seven days to bring it back, then it is gone with all that belongs to it.
func TestDelete_SevenDaysToBringItBack(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	d := e.open(p)
	s := e.pod()
	for range 2 {
		if err := s.Delete(bg, ours, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	now := e.get(p)
	if now.State != Deleted || now.Opening != nil || now.GoneAt == nil || time.Until(*now.GoneAt).Round(time.Hour) != 7*24*time.Hour {
		t.Fatalf("%+v", now)
	}
	if st, err := e.demos().StateFor(bg, d.ID, d.ViewerKey); err != nil || st.State != demos.Ended {
		t.Errorf("its machine: %+v %v", st, err)
	}
	_, _, err := s.Open(bg, ours, p.ID, Choice{})
	refused(t, "open a deleted one", err, ErrDeleted)
	_, err = s.Change(bg, ours, p.ID, "Another", "")
	refused(t, "rename a deleted one", err, ErrDeleted)
	e.sql(`UPDATE build_gateway_phones SET deleted_at = now() - interval '6 days 23 hours'`)
	e.sweep()
	back, err := s.BringBack(bg, ours, p.ID)
	if err != nil || back.State != Paused || back.Name != p.Name || back.GoneAt != nil {
		t.Fatalf("brought back: %+v %v", back, err)
	}
	if d := e.open(p); d.State.State != demos.Waiting || e.get(p).Opening.Number != 2 {
		t.Errorf("opened after it came back: %+v", d)
	}
	if err := s.Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE build_gateway_phones SET deleted_at = now() - interval '7 days 1 minute'`)
	_, err = s.BringBack(bg, ours, p.ID)
	refused(t, "after seven days, before the sweep", err, ErrNoPhone)
	if all := e.list(ours); len(all) != 0 {
		t.Errorf("listed: %+v", all)
	}
	e.sweep()
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phones`); n != 0 {
		t.Error("the row is still there")
	}
	if one[bool](e, `SELECT ended_at IS NULL FROM build_gateway_demo_links`) {
		t.Error("its hidden link goes on")
	}
}

// Its owner stops it while its machine has no line and no pod has it. That time is no more his than with a demo.
func TestPause_WithoutALine(t *testing.T) {
	for name, stop := range map[string]func(*Service, context.Context, string, string) error{"pause": (*Service).Pause, "delete": (*Service).Delete} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			p := e.android()
			d := e.open(p)
			order, _ := e.picture(d)
			e.sql(`UPDATE build_gateway_demos SET device_at = now() - interval '20 minutes', lease_until = now() - interval '5 minutes'`)
			if err := stop(e.pod(), bg, ours, p.ID); err != nil {
				t.Fatal(err)
			}
			if st, err := e.demos().StateFor(bg, d.ID, d.ViewerKey); err != nil || st.State != demos.Ended {
				t.Errorf("its machine: %+v %v", st, err)
			}
			now := time.Now()
			if away, err := e.demos().Away(bg, order, now.Add(-time.Hour), now); err != nil || away < 5*time.Minute || away > 6*time.Minute {
				t.Errorf("without a line for %s, %v", away, err)
			}
		})
	}
}

// Somebody brings it back in the moment in which the sweep wants to remove it.
func TestSweep_LeavesWhatIsBack(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	if err := e.pod().erase(bg, p.ID, one[string](e, `SELECT link_id FROM build_gateway_phones`), longGone); err != nil {
		t.Fatal(err)
	}
	e.open(p) // it is there, and its link too
}

// A temporary phone is there for one opening, and then it is gone.
func TestTemporary_IsGoneAfterItsOpening(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformIOS, ours)
	p := e.make(ours, build, NewPhone{Temporary: true, Name: "Just a look"})
	if p.Stays {
		t.Fatalf("%+v", p)
	}
	e.sweep()
	d := e.open(p)
	e.sweep()
	if all := e.list(ours); len(all) != 1 || all[0].State != Running {
		t.Fatalf("while it is open: %+v", all)
	}
	_, epoch := e.picture(d)
	e.hold(d, demos.HoldRequest{Epoch: epoch, End: demos.EndedByVisitor})
	if all := e.list(ours); len(all) != 0 {
		t.Errorf("after its opening: %+v", all)
	}
	_, _, err := e.pod().Open(bg, ours, p.ID, Choice{})
	refused(t, "a second opening", err, ErrNoPhone)
	e.sweep()
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phones`); n != 0 {
		t.Error("the row is still there")
	}
	// One that nobody ever opened.
	p = e.make(ours, build, NewPhone{Temporary: true})
	e.sql(`UPDATE build_gateway_phones SET created_at = now() - interval '8 days'`)
	e.sweep()
	_, err = e.pod().Get(bg, ours, p.ID)
	refused(t, "never opened for 8 days", err, ErrNoPhone)
	// And one that is deleted: nobody wants that back.
	p = e.make(ours, build, NewPhone{Temporary: true})
	e.open(p)
	if err := e.pod().Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phones`); n != 0 || len(e.list(ours)) != 0 {
		t.Error("a deleted temporary phone is still there")
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demos WHERE status <> 'ended'`); n != 0 {
		t.Error("and its machine too")
	}
}

// The second opening of a temporary phone begins while the first one ends.
func TestTemporary_NeverTwice(t *testing.T) {
	e := newEnv(t)
	p := e.make(ours, e.built(builds.PlatformAndroid, ours), NewPhone{Temporary: true})
	e.open(p)
	late := e.podWith(meanwhile{e.demos(), func() { e.sql(`UPDATE build_gateway_demos SET status = 'ended', reason = 'left', ended_at = now()`) }}, secret)
	_, _, err := late.Open(bg, ours, p.ID, Choice{})
	refused(t, "opened again", err, ErrNoPhone)
}

// The Mac vanishes, there is none, or the app does not start: the phone is paused and can be opened again, however
// often that happens.
func TestOpening_EndsByItselfAndThePhoneStays(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	for i := range 5 {
		d := e.open(p)
		order, epoch := e.picture(d)
		e.hold(d, demos.HoldRequest{Epoch: epoch, Viewer: true, End: demos.DeviceLost})
		now := e.get(p)
		if now.State != Paused || now.Last.Reason != demos.DeviceLost {
			t.Fatalf("round %d, the Mac is gone: %+v", i, now)
		}
		e.mac(order, builds.StatusFailed)
	}
	for i := range 5 {
		d := e.open(p)
		e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
		e.round(d)
		order := one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID)
		e.mac(order, builds.StatusRunning)
		e.round(d)
		e.mac(order, builds.StatusFailed)
		e.round(d)
		if now := e.get(p); now.State != Paused || now.Last.Reason != demos.StartFailed && now.Last.Reason != demos.DeviceLost {
			t.Fatalf("round %d, the app does not start: %+v %+v", i, now, now.Last)
		}
	}
	if d := e.open(p); d.State.State != demos.Waiting || e.get(p).Opening.Number != 11 {
		t.Errorf("%+v", d)
	}
}

// Who has no credit gets no machine, and his phone stays. billing-svc away is no reason to end anything.
func TestCredit_NoneOrBillingAway(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	e.credit.Grant(ours, 1)
	d := e.open(p)
	e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	e.round(d)
	if now := e.get(p); now.State != Paused || now.Last.Reason != demos.NoCredit {
		t.Fatalf("without credit: %+v %+v", now, now.Last)
	}
	e.credit.Grant(ours, 100*credit.Grid)
	e.credit.Away(true)
	d = e.open(p)
	e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	if err := e.demos().Round(bg); err != nil {
		t.Fatal(err)
	}
	// The order goes beside the round. Its refusal puts the next one 10 s ahead, where the claim had 5 minutes.
	e.eventually("the order was refused", func() bool {
		return one[bool](e, `SELECT claimed_until BETWEEN now() AND now() + interval '1 minute' FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	if now := e.get(p); now.State != Running {
		t.Fatalf("billing-svc is away: %+v %+v", now, now.Last)
	}
	e.credit.Away(false)
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second' WHERE claimed_until > now()`)
	e.round(d)
	order := one[string](e, `SELECT COALESCE(order_id, '') FROM build_gateway_demos WHERE id = $1`, d.ID)
	h := e.credit.Hold(order)
	if h == nil || !h.Open || h.WorkspaceID != ours || h.APIKey != "phones:"+ours {
		t.Errorf("who pays: %+v", h)
	}
}

// The app of a phone is kept as long as the phone, and its build's other phones do not change that.
func TestApp_IsKeptAsLongAsThePhone(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformAndroid, ours)
	first, second := e.make(ours, build, NewPhone{}), e.make(ours, build, NewPhone{})
	kept := func() *string {
		return one[*string](e, `SELECT job->>'keep_until' FROM build_gateway_builds WHERE id = $1`, build)
	}
	if k := kept(); k == nil || !strings.HasPrefix(*k, "9999") {
		t.Fatalf("kept until %v", k)
	}
	gone := func(p *Phone) {
		if err := e.pod().Delete(bg, ours, p.ID); err != nil {
			t.Fatal(err)
		}
		e.sweep()
		if k := kept(); k == nil {
			t.Fatal("the app is gone while the phone can still be brought back")
		}
		e.sql(`UPDATE build_gateway_phones SET deleted_at = now() - interval '8 days' WHERE id = $1`, p.ID)
		e.sweep()
	}
	gone(first)
	if k := kept(); k == nil {
		t.Fatal("the other phone still needs the app")
	}
	gone(second)
	if k := kept(); k != nil {
		t.Errorf("nobody needs the app, it is kept until %s", *k)
	}
}

// failing does not keep the app.
type failing struct {
	*demos.Service
	why error
}

func (f failing) KeepApps(ctx context.Context, link string) (seen []string, err error) {
	if f.why == demos.ErrAppGone {
		seen, _ = f.Service.KeepApps(ctx, link)
	}
	return seen, f.why
}

// The app cannot be kept: then there is no phone that would be broken tomorrow.
func TestMake_WithoutItsApp(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformAndroid, ours)
	_, err := e.podWith(failing{e.demos(), errors.New("the store is away")}, secret).Make(bg, ours, NewPhone{BuildID: build})
	if err == nil {
		t.Fatal("made")
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phones`); n != 0 {
		t.Error("the phone is there")
	}
	// The pod died between the two steps: the sweep makes up for it.
	p := e.make(ours, build, NewPhone{})
	e.sql(`UPDATE build_gateway_phones SET app_kept = FALSE, created_at = now() - interval '2 minutes'`)
	if err := e.podWith(failing{e.demos(), errors.New("the store is away")}, secret).Sweep(bg); err == nil {
		t.Error("nobody hears that the app is not kept")
	}
	if e.get(p); one[bool](e, `SELECT app_kept FROM build_gateway_phones`) {
		t.Error("it says that the app is kept")
	}
	e.sweep()
	if !one[bool](e, `SELECT app_kept FROM build_gateway_phones`) {
		t.Error("the app is not kept yet")
	}
	e.sql(`UPDATE build_gateway_phones SET app_kept = FALSE, created_at = now() - interval '2 minutes'`)
	// The file is gone meanwhile. The phone stays, and the next sweep does not look for it again.
	for range 2 {
		if err := e.podWith(failing{e.demos(), demos.ErrAppGone}, secret).Sweep(bg); err != nil {
			t.Fatal(err)
		}
	}
	if e.get(p); !one[bool](e, `SELECT app_kept FROM build_gateway_phones`) {
		t.Error("each sweep looks for a file that is gone")
	}
}

// opens is the service of a phone that somebody opens in another window while it is still being made.
type opens struct {
	*demos.Service
	open func()
}

func (o opens) KeepApps(context.Context, string) ([]string, error) {
	o.open()
	return nil, errors.New("the store is away")
}

// Making it says that it did not work, and yet he uses it already: it is not taken away from him.
func TestMake_OpenedMeanwhile(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformAndroid, ours)
	_, err := e.podWith(opens{e.demos(), func() { e.open(&e.list(ours)[0]) }}, secret).Make(bg, ours, NewPhone{BuildID: build})
	if err == nil {
		t.Fatal("made")
	}
	if all := e.list(ours); len(all) != 1 || all[0].State != Running {
		t.Errorf("%+v", all)
	}
}

// What a phone can be made with, and what not.
func TestMake_Refusals(t *testing.T) {
	e := newEnv(t)
	s := e.pod()
	ios, foreign := e.built(builds.PlatformIOS, ours), e.built(builds.PlatformIOS, theirs)
	e.make(ours, ios, NewPhone{Name: "ours"})
	_, err := s.Make(bg, theirs, NewPhone{BuildID: foreign})
	refused(t, "an iPhone for others", err, ErrIPhone)
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demo_links WHERE workspace_id = $1`, theirs); n != 0 {
		t.Error("its link was made all the same")
	}
	_, err = s.Make(bg, theirs, NewPhone{BuildID: foreign, Temporary: true})
	refused(t, "a temporary iPhone for others", err, ErrIPhone)
	if a, b := s.Platforms(theirs), s.Platforms(ours); len(a) != 1 || a[0] != builds.PlatformAndroid || len(b) != 2 {
		t.Errorf("the page would offer %v and %v", a, b)
	}
	if apps, err := s.Apps(bg, theirs); err != nil || len(apps) != 0 {
		t.Errorf("and an app that they cannot open: %+v %v", apps, err)
	}
	_, err = s.Make(bg, ours, NewPhone{BuildID: ios, Artifact: "Other.app.zip"})
	refused(t, "a result that is not there", err, demos.ErrNoApp)
	for _, name := range []string{" \n ", strings.Repeat("a", 61), "\u202e", "a\xff"} {
		_, err = s.Make(bg, ours, NewPhone{BuildID: ios, Name: name})
		refused(t, "the name "+name, err, ErrName)
	}
	e.sql(`INSERT INTO build_gateway_phones (id, workspace_id, name, app, platform, build_id, link_id, stays)
 SELECT 'p' || n, $1, 'n', 'a', 'android', 'b', 'l' || n, TRUE FROM generate_series(1, 200) n`, theirs)
	_, err = s.Make(bg, theirs, NewPhone{BuildID: e.built(builds.PlatformAndroid, theirs)})
	refused(t, "too many", err, ErrMany)
	// "Delete one first" has to help at once. Then there is no room for that one any more.
	if err := s.Delete(bg, theirs, "p7"); err != nil {
		t.Fatal(err)
	}
	e.make(theirs, e.built(builds.PlatformAndroid, theirs), NewPhone{})
	_, err = s.BringBack(bg, theirs, "p7")
	refused(t, "bring one back too many", err, ErrMany)
	if p, err := s.Get(bg, theirs, "p7"); err != nil || p.State != Deleted {
		t.Errorf("it is %+v, %v", p, err)
	}
	e.sql(`INSERT INTO build_gateway_phones (id, workspace_id, name, app, platform, build_id, link_id, stays, deleted_at)
 SELECT 'd' || n, $1, 'n', 'a', 'android', 'b', 'd' || n, TRUE, now() FROM generate_series(1, 800) n`, theirs)
	e.sql(`UPDATE build_gateway_phones SET deleted_at = now() WHERE id = 'p8'`)
	_, err = s.Make(bg, theirs, NewPhone{BuildID: e.built(builds.PlatformAndroid, theirs)})
	refused(t, "too many deleted ones", err, ErrMany)
	e.off = true
	_, err = e.pod().Make(bg, ours, NewPhone{BuildID: ios})
	refused(t, "switched off", err, demos.ErrOff)
}

// The order names who opens a phone, not who has made it: his own Mac costs him nothing and earns him nothing, and his open
// phones are counted for him.
func TestOpen_ByAnotherPerson(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	of := func(d *demos.Started) string {
		t.Helper()
		e.eventually("the order", func() bool {
			return one[*string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID) != nil
		})
		b, err := e.builds.Get(bg, ours, one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID))
		if err != nil {
			t.Fatal(err)
		}
		return b.SubmittedByUserID
	}
	begin := func(p *Phone, c Choice) *demos.Started {
		t.Helper()
		d, _, err := e.pod().Open(bg, ours, p.ID, c)
		if err != nil {
			t.Fatal(err)
		}
		e.round(d)
		return d
	}
	made := func() *Phone {
		return e.make(ours, e.built(builds.PlatformAndroid, ours), NewPhone{})
	}
	p := made()
	d := begin(p, Choice{User: "opener"})
	if who := of(d); who != "opener" {
		t.Errorf("the order is for %q", who)
	}
	if again, fresh, err := e.pod().Open(bg, ours, p.ID, Choice{User: "third"}); err != nil || fresh || again.ID != d.ID || of(d) != "opener" {
		t.Errorf("somebody comes to the open phone: %v %v, for %q", fresh, err, of(d))
	}
	if who := of(begin(made(), Choice{})); who != "somebody" {
		t.Errorf("without a word the order is for %q", who)
	}
	if who := one[string](e, `SELECT person FROM build_gateway_demos WHERE id = $1`, d.ID); who != "opener" {
		t.Errorf("it is counted for %q", who)
	}
}

// Switched off, a phone cannot be opened, but its owner can do all the rest.
func TestSwitchedOff(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	e.open(p)
	e.off = true
	if err := e.pod().Pause(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.pod().Open(bg, ours, p.ID, Choice{})
	refused(t, "open", err, demos.ErrOff)
	if err := e.pod().Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pod().BringBack(bg, ours, p.ID); err != nil || e.get(p).State != Paused {
		t.Errorf("%v", err)
	}
}

// An iPhone that was allowed to stay is not opened after the workspace was taken from the setting; what is open stays.
func TestIPhone_TheSettingChanges(t *testing.T) {
	e := newEnv(t)
	p := e.make(ours, e.built(builds.PlatformIOS, ours), NewPhone{})
	e.open(p)
	s := e.pod()
	s.iphones = map[string]bool{}
	if _, fresh, err := s.Open(bg, ours, p.ID, Choice{}); err != nil || fresh {
		t.Errorf("the open one: %v %v", fresh, err)
	}
	if err := s.Pause(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.Open(bg, ours, p.ID, Choice{})
	refused(t, "open", err, ErrIPhone)
}

// The maker of links hears nothing of the hidden ones: not in his list, not in his limits, and he cannot end one.
func TestHiddenLink(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformAndroid, ours)
	e.places = 4
	var p *Phone
	for i := range 6 { // a build has 5 links at the most
		p = e.make(ours, build, NewPhone{})
		if i >= 3 {
			e.open(p) // and 2 demos of a workspace run at a time
		}
	}
	d := e.demos()
	links, err := d.Links(bg, ours, build)
	if err != nil || len(links) != 0 {
		t.Errorf("%+v %v", links, err)
	}
	link := one[string](e, `SELECT link_id FROM build_gateway_phones WHERE id = $1`, p.ID)
	if err := d.EndLink(bg, ours, build, link); err == nil {
		t.Error("the hidden link was ended")
	}
	if e.get(p).State != Running {
		t.Error("its phone was closed")
	}
}

// The page asks which apps there are: finished builds with an app that is still there, the newest first.
func TestApps(t *testing.T) {
	e := newEnv(t)
	ios := e.built(builds.PlatformIOS, ours, "report.txt", "Second.ZIP")
	android := e.built(builds.PlatformAndroid, ours, "mapping.zip")
	e.built(builds.PlatformAndroid, theirs)
	gone := e.built(builds.PlatformAndroid, ours)
	e.sql(`UPDATE build_gateway_builds SET job = jsonb_set(job, '{purged_at}', to_jsonb(now())) WHERE id = $1`, gone)
	e.open(e.make(ours, android, NewPhone{})) // the order of a phone is no build of its owner
	apps, err := e.pod().Apps(bg, ours)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range apps {
		got[a.BuildID+"/"+a.Artifact] = a.Platform
		if a.GitRef != "main" || time.Since(a.BuiltAt) > time.Minute {
			t.Errorf("%+v", a)
		}
	}
	if len(got) != 3 || got[android+"/app-release-unsigned.apk"] != "android" || got[ios+"/Shop.app.zip"] != "ios" || got[ios+"/Second.ZIP"] != "ios" {
		t.Errorf("%+v", apps)
	}
	if len(apps) > 0 && apps[0].BuildID != android {
		t.Error("the newest is not the first")
	}
}

// The list: running and paused ones by their age, the deleted ones behind them.
func TestList_Order(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformAndroid, ours)
	var ids []string
	for i, name := range []string{"oldest", "deleted", "newest"} {
		p := e.make(ours, build, NewPhone{Name: name})
		e.sql(`UPDATE build_gateway_phones SET created_at = now() - $2::interval WHERE id = $1`, p.ID, time.Duration(10-i)*time.Hour)
		ids = append(ids, p.ID)
	}
	if err := e.pod().Delete(bg, ours, ids[1]); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range e.list(ours) {
		names = append(names, p.Name)
	}
	if got := strings.Join(names, " "); got != "newest oldest deleted" {
		t.Error(got)
	}
	p, err := e.pod().Change(bg, ours, ids[0], "  Emma's \t phone\u200b ", "")
	if err != nil || p.Name != "Emma's phone" {
		t.Errorf("%+v %v", p, err)
	}
	_, err = e.pod().Change(bg, ours, ids[0], "", "")
	refused(t, "no name", err, ErrName)
}

// The demo of an opening is forgotten after 90 days. The phone is not.
func TestPhone_OutlivesItsDemo(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	e.open(p)
	if err := e.pod().Pause(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	e.sql(`DELETE FROM build_gateway_demos`)
	e.sweep()
	if now := e.get(p); now.State != Paused || now.Last != nil {
		t.Errorf("%+v", now)
	}
	if e.open(p); e.get(p).Opening.Number != 2 {
		t.Errorf("number %d", e.get(p).Opening.Number)
	}
}
