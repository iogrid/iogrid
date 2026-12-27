//go:build integration

package phones

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// apkOf is another app than apktest.Shop.
func apkOf(name, more string) string {
	a := apktest.Shop
	a.Package, a.Label = "com.example."+strings.ToLower(name), name
	return string(a.Unsigned(apktest.File{Name: "assets/more", Content: []byte(more)}))
}

func iosNamed(name, id string) string {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create(name + ".app/Info.plist")
	identifier := ""
	if id != "" {
		identifier = "<key>CFBundleIdentifier</key><string>" + id + "</string>"
	}
	_, _ = io.WriteString(w, `<plist version="1.0"><dict>`+identifier+`<key>CFBundleSupportedPlatforms</key><array><string>iPhoneSimulator</string></array></dict></plist>`)
	w, _ = z.Create(name + ".app/" + name)
	_, _ = io.WriteString(w, "code")
	_ = z.Close()
	return b.String()
}

// add sends a file from his device and puts the app on the phone.
func (e *env) add(p *Phone, file, body string) (*Phone, error) {
	e.t.Helper()
	sent, err := e.send(ours, file, body)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.pod().AddApp(bg, ours, p.ID, NewApp{BuildID: sent.BuildID, Artifact: sent.Artifact})
}

func (e *env) added(p *Phone, file, body string) *Phone {
	e.t.Helper()
	p, err := e.add(p, file, body)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// sent is the environment of the order of this demo, and the files in its source.
func (e *env) sent(d *demos.Started) (env map[string]string, files map[string]string) {
	e.t.Helper()
	e.eventually("the files of the order", func() bool {
		return one[bool](e, `SELECT ordered_at IS NOT NULL FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	env, _ = e.job(d)
	_, src, err := e.builds.OpenSource(bg, one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	z, err := gzip.NewReader(src)
	if err != nil {
		e.t.Fatal(err)
	}
	files = map[string]string{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return env, files
		}
		if err != nil {
			e.t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		files[h.Name] = string(b)
	}
}

func names(p *Phone) (all []string) {
	for _, a := range p.Apps {
		all = append(all, a.App)
	}
	return all
}

func (e *env) refusedAs(err error, code string) {
	e.t.Helper()
	var no *demos.Refusal
	if !errors.As(err, &no) || no.Code != code {
		e.t.Errorf("%v, want %s", err, code)
	}
}

// The phone of its owner has all his apps, and its order says so.
func TestWhole_HisApps(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	if !slices.Equal(names(p), []string{"Shop"}) || p.Apps[0].Bytes == 0 {
		t.Fatalf("a new phone: %+v", p.Apps)
	}
	cinema, chess := apkOf("Cinema", "1"), apkOf("Chess", "1")
	e.added(p, "cinema.apk", cinema)
	p = e.added(p, "chess.apk", chess)
	if !slices.Equal(names(p), []string{"Shop", "Cinema", "Chess"}) || p.App != "Shop" {
		t.Fatalf("%+v", p)
	}
	d := e.open(p)
	e.come(d)
	e.round(d)
	env, files := e.sent(d)
	if env["DEMO_HOME"] != "1" || env["DEMO_APPS"] != "app/apps.json" || env["DEMO_APP"] != "app/1.apk" {
		t.Errorf("the order: %v", env)
	}
	if files["app/1.apk"] != string(apktest.Shop.Unsigned()) || files["app/2.apk"] != cinema || files["app/3.apk"] != chess || len(files) != 5 {
		t.Errorf("%d files", len(files))
	}
	want := `[{"file":"app/1.apk","id":"com.example.shop","name":"Shop"},{"file":"app/2.apk","id":"com.example.cinema","name":"Cinema"},{"file":"app/3.apk","id":"com.example.chess","name":"Chess"}]`
	if files["app/apps.json"] != want {
		t.Errorf("the list: %s", files["app/apps.json"])
	}
	// One that he adds now is there at the next opening, and he can read that.
	p = e.added(p, "notes.apk", apkOf("Notes", "1"))
	for i, waits := range []bool{false, false, false, true} {
		if p.Apps[i].Waits != waits {
			t.Errorf("%s waits: %v", p.Apps[i].App, p.Apps[i].Waits)
		}
	}
}

// come is the page of the owner: without it his phone has no place in the line.
func (e *env) come(d *demos.Started) {
	e.t.Helper()
	e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
}

// A link of a build shows one app, whatever the phones of the workspace have. The order says nothing of a home screen.
func TestWhole_AVisitorGetsOneApp(t *testing.T) {
	e := newEnv(t)
	build := e.built(builds.PlatformAndroid, ours)
	p := e.make(ours, build, NewPhone{})
	e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	l, err := e.demos().CreateLink(bg, auth.Identity{WorkspaceID: ours, UserID: "maker"}, build, "", "", demos.OwnLimits{})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing gives such a link a list. If something ever did, its visitors would still have no way out of the one app.
	e.sql(`INSERT INTO build_gateway_demo_link_apps (id, link_id, build_id, artifact, app, app_id, bytes) SELECT 'by mistake', id, build_id, artifact, app, 'com.example.shop', 1 FROM build_gateway_demo_links WHERE id = $1`, l.ID)
	_, reference, _ := strings.Cut(l.URL, "#")
	d, err := e.demos().Start(bg, reference)
	if err != nil {
		t.Fatal(err)
	}
	e.come(d)
	e.round(d)
	env, files := e.sent(d)
	for name := range env {
		if strings.HasPrefix(name, "DEMO_HOME") || strings.HasPrefix(name, "DEMO_APPS") {
			t.Errorf("the order of a visitor has %s", name)
		}
	}
	if env["DEMO_APP"] != "app/app.apk" || len(files) != 2 || files["app/app.apk"] == "" {
		t.Errorf("%v, %d files", env, len(files))
	}
}

// A newer build of an app that is there takes its place, and nothing keeps the old one any more.
func TestWhole_ANewerBuild(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	was := e.get(p).Apps[1]
	p = e.added(p, "cinema-2.apk", apkOf("Cinema", "2"))
	if len(p.Apps) != 2 || p.Apps[1].ID != was.ID || p.Apps[1].BuildID == was.BuildID || p.Apps[1].Artifact != "cinema-2.apk" {
		t.Fatalf("%+v, it was %+v", p.Apps, was)
	}
	if e.keptUntil(was.BuildID) || !e.keptUntil(p.Apps[1].BuildID) || !e.keptUntil(p.Apps[0].BuildID) {
		t.Error("the wrong files are kept")
	}
	// The oldest too, and the phone goes on with its own name.
	p = e.added(p, "shop.apk", string(apktest.Shop.Unsigned(apktest.File{Name: "assets/new", Content: []byte("x")})))
	if len(p.Apps) != 2 || p.BuildID != p.Apps[0].BuildID {
		t.Errorf("%+v", p)
	}
}

// It is his phone, and has the name of one. That of an app would be wrong as soon as there are two.
func TestWhole_Name(t *testing.T) {
	e := newEnv(t)
	android, ios := e.built(builds.PlatformAndroid, ours), e.built(builds.PlatformIOS, ours)
	foreign := e.built(builds.PlatformAndroid, theirs)
	first := e.make(ours, android, NewPhone{})
	if err := e.pod().Delete(bg, ours, first.ID); err != nil {
		t.Fatal(err)
	}
	got := []string{first.Name}
	for _, n := range []struct{ workspace, build, name string }{
		{ours, android, ""}, {ours, ios, ""}, {ours, android, "For Ada"}, {ours, android, ""}, {theirs, foreign, ""},
	} {
		got = append(got, e.make(n.workspace, n.build, NewPhone{Name: n.name}).Name)
	}
	if want := []string{"My Android phone", "My Android phone 2", "My iPhone", "For Ada", "My Android phone 3", "My Android phone"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	e.whole = nil
	if p := e.make(ours, android, NewPhone{}); p.Name != "Shop" {
		t.Errorf("a phone with one app and nothing else is called %q", p.Name)
	}
}

// keptUntil says whether the results of a build stay longer than those of every other one.
func (e *env) keptUntil(build string) bool {
	e.t.Helper()
	return one[*string](e, `SELECT job->>'keep_until' FROM build_gateway_builds WHERE id = $1`, build) != nil
}

func TestWhole_RemoveAnApp(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	p = e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	shop, cinema := p.Apps[0], p.Apps[1]
	now, err := e.pod().RemoveApp(bg, ours, p.ID, shop.ID)
	if err != nil || !slices.Equal(names(now), []string{"Cinema"}) || now.App != "Cinema" || now.BuildID != cinema.BuildID {
		t.Fatalf("%+v, %v", now, err)
	}
	if e.keptUntil(shop.BuildID) || !e.keptUntil(cinema.BuildID) {
		t.Error("the wrong files are kept")
	}
	_, err = e.pod().RemoveApp(bg, ours, p.ID, shop.ID)
	e.refusedAs(err, "no_such_app")
	if now, err = e.pod().RemoveApp(bg, ours, p.ID, cinema.ID); err != nil || len(now.Apps) != 0 || now.App != "" || e.keptUntil(cinema.BuildID) {
		t.Errorf("the last one: %+v, %v", now, err)
	}
	// Not that of another phone, nor by another workspace.
	other := e.android()
	other = e.added(other, "chess.apk", apkOf("Chess", "1"))
	_, err = e.pod().RemoveApp(bg, ours, p.ID, other.Apps[0].ID)
	e.refusedAs(err, "no_such_app")
	_, err = e.pod().RemoveApp(bg, theirs, other.ID, other.Apps[0].ID)
	e.refusedAs(err, "not_found")
	if got := names(e.get(other)); len(got) != 2 {
		t.Errorf("%v", got)
	}
	// Deleted for good, nothing is kept for it.
	for _, p := range []*Phone{p, other} {
		if err := e.pod().EraseWorkspace(bg, ours); err != nil {
			t.Fatal(err)
		}
		for _, a := range append(p.Apps, cinema) {
			if e.keptUntil(a.BuildID) {
				t.Errorf("%s is kept for nobody", a.App)
			}
		}
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demo_links WHERE ended_at IS NULL`); n != 0 {
		t.Errorf("%d links go on", n)
	}
}

func TestWhole_AppsThatDoNotFit(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	stays := func(what string, err error, code string) {
		t.Helper()
		e.refusedAs(err, code)
		if now := e.get(p); !slices.Equal(names(now), names(p)) {
			t.Errorf("%s: %v", what, names(now))
		}
	}
	iphone, err := e.send(ours, "Cinema.zip", iosNamed("Cinema", "com.example.cinema"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.pod().AddApp(bg, ours, p.ID, NewApp{BuildID: iphone.BuildID})
	stays("for an iPhone", err, "other_phone")

	ios := e.make(ours, e.built(builds.PlatformIOS, ours), NewPhone{})
	_, err = e.add(ios, "Nameless.zip", iosNamed("Nameless", ""))
	e.refusedAs(err, "no_app")
	if now := e.added(ios, "Cinema.zip", iosNamed("Cinema", "com.example.cinema")); !slices.Equal(names(now), []string{"Shop", "Cinema"}) {
		t.Errorf("%v", names(now))
	}

	size := e.get(p).Apps[0].Bytes
	e.appsMost = size / 2
	p = e.added(p, "shop.apk", string(apktest.Shop.Unsigned(apktest.File{Name: "assets/new", Content: []byte("y")}))) // one app alone may be as large as ever
	e.appsMost = size + 100
	_, err = e.add(p, "cinema.apk", apkOf("Cinema", "1"))
	stays("too large", err, "apps_too_large")
	// A newer build counts instead of the old one.
	e.appsMost = size * 3 / 2
	p = e.added(p, "shop.apk", string(apktest.Shop.Unsigned(apktest.File{Name: "assets/new", Content: []byte("x")})))
	e.appsMost = 0

	e.sql(`INSERT INTO build_gateway_demo_link_apps (id, link_id, build_id, artifact, app, app_id, bytes)
SELECT md5(n::text), link_id, 'b', 'a', 'App ' || n, 'com.example.n' || n, 1 FROM build_gateway_phones, generate_series(2, 20) n WHERE id = $1`, p.ID)
	p = e.get(p)
	_, err = e.add(p, "cinema.apk", apkOf("Cinema", "1"))
	stays("the 21st", err, "too_many_apps")
	if err := e.pod().Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.add(p, "cinema.apk", apkOf("Cinema", "1"))
	e.refusedAs(err, "phone_deleted")
}

// keeper is the builds, and when it fails nothing can be kept.
type keeper struct {
	*builds.Service
	fails bool
	looks func(build string)
}

func (k keeper) Get(ctx context.Context, workspace, id string) (*builds.Build, error) {
	if k.looks != nil {
		k.looks(id)
	}
	return k.Service.Get(ctx, workspace, id)
}

func (k keeper) Keep(ctx context.Context, id string, until *time.Time) error {
	if k.fails && until != nil {
		return errors.New("the database is away")
	}
	return k.Service.Keep(ctx, id, until)
}

// The file cannot be kept: the phone stays as it was, and with a newer build of an app the old one is there.
func TestWhole_AnAppThatCannotBeKept(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	p = e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	for what, body := range map[string]string{"a new app": apkOf("Chess", "1"), "a newer build": apkOf("Cinema", "2")} {
		sent, err := e.send(ours, "app.apk", body)
		if err != nil {
			t.Fatal(err)
		}
		e.noKeep = true
		_, err = e.pod().AddApp(bg, ours, p.ID, NewApp{BuildID: sent.BuildID})
		e.noKeep = false
		if err == nil {
			t.Errorf("%s: added", what)
		}
		now := e.get(p)
		if len(now.Apps) != 2 || now.Apps[0].BuildID != p.Apps[0].BuildID || now.Apps[1].BuildID != p.Apps[1].BuildID {
			t.Errorf("%s: %+v", what, now.Apps)
		}
	}
	e.sql(`UPDATE build_gateway_phones SET created_at = now() - interval '2 minutes'`)
	if err := e.pod().Sweep(bg); err != nil || !one[bool](e, `SELECT app_kept FROM build_gateway_phones`) || !e.keptUntil(p.Apps[1].BuildID) {
		t.Errorf("the sweep does not make up for it: %v", err)
	}
}

// lost is a build whose files are not there any more.
func (e *env) lost(build string) {
	e.t.Helper()
	e.sql(`UPDATE build_gateway_builds SET job = jsonb_set(jsonb_set(job, '{purged_at}', to_jsonb(now())), '{artifacts}', '[]') WHERE id = $1`, build)
}

// The file of one app is gone. Nothing takes it off the list, or the next opening would delete what is saved of it. The phone does
// not open, says why, and its card names the app: its owner adds it again, or takes it off himself.
func TestWhole_AFileThatIsGone(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	p = e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	e.closed(p, base, "what was done in both")
	cinema := p.Apps[1]
	e.lost(cinema.BuildID)
	named := func(what string, want ...string) {
		t.Helper()
		var missing []string
		now := e.get(p)
		for _, a := range now.Apps {
			if a.NotInstalled {
				missing = append(missing, a.App)
			}
		}
		if !slices.Equal(names(now), want) || !slices.Equal(missing, []string{"Cinema"}) {
			t.Errorf("%s: %v, and missing are %v", what, names(now), missing)
		}
	}
	d := e.open(p)
	e.come(d)
	e.round(d)
	e.eventually("the end of the opening", func() bool {
		return one[bool](e, `SELECT status = 'ended' FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	if why := one[string](e, `SELECT reason FROM build_gateway_demos WHERE id = $1`, d.ID); why != "app_gone" {
		t.Errorf("it ended with %q", why)
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demos WHERE id = $1 AND order_id IS NOT NULL`, d.ID); n != 0 {
		t.Error("a Mac was asked for it")
	}
	named("after the opening", "Shop", "Cinema")
	e.added(p, "chess.apk", apkOf("Chess", "1"))
	named("after another app", "Shop", "Cinema", "Chess")
	e.sql(`UPDATE build_gateway_phones SET app_kept = FALSE, created_at = now() - interval '2 minutes'`)
	e.sweep()
	named("after the sweep", "Shop", "Cinema", "Chess")

	now := e.added(p, "cinema.apk", apkOf("Cinema", "2"))
	if now.Apps[1].ID != cinema.ID || now.Apps[1].NotInstalled {
		t.Errorf("%+v", now.Apps[1])
	}
	m := e.opened(p, base, Choice{})
	if _, files := e.sent(m.demo); len(files) != 5 {
		t.Errorf("it opens with %d files", len(files))
	}
}

// Nothing but its owner deletes a phone that stays. The file of its only app is gone, he does what its card says, and just then the
// new file cannot be kept: his phone is there afterwards, with all that he had saved, and it opens as soon as he has added the app.
func TestWhole_AddsTheGoneAppAgain(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	e.closed(p, base, "what he has done in it")
	old := func() {
		e.sql(`UPDATE build_gateway_phones SET created_at = now() - interval '9 days'`)
		e.sweep()
	}
	was := e.get(p).Data
	e.lost(p.Apps[0].BuildID)
	old()
	sent, err := e.send(ours, "shop.apk", apkOf("Shop", "2"))
	if err != nil {
		t.Fatal(err)
	}
	e.noKeep = true
	_, err = e.pod().AddApp(bg, ours, p.ID, NewApp{BuildID: sent.BuildID})
	if e.noKeep = false; err == nil {
		t.Fatal("added")
	}
	for _, what := range []string{"after the sweep", "after the next one"} {
		old()
		if len(e.list(ours)) != 1 {
			t.Fatalf("%s: the phone is gone, with all that he had saved", what)
		}
		now := e.get(p)
		if now.Data == nil || *now.Data != *was || len(now.Apps) != 1 || !now.Apps[0].NotInstalled {
			t.Errorf("%s: %+v, saved is %+v", what, now.Apps, now.Data)
		}
		if !one[bool](e, `SELECT app_kept FROM build_gateway_phones`) {
			t.Errorf("%s: each sweep looks for the file that is gone", what)
		}
	}
	if now := e.added(p, "shop.apk", apkOf("Shop", "3")); now.Apps[0].ID != p.Apps[0].ID || now.Apps[0].NotInstalled {
		t.Errorf("%+v", now.Apps)
	}
	if got := e.opened(p, base, Choice{}).fetch(); got.status != 200 || got.body != "what he has done in it" {
		t.Errorf("it opens with %d %q", got.status, got.body)
	}
}

// adds is the service of a phone that gets another app just when the files of all others have been looked after.
type adds struct {
	*demos.Service
	app func()
}

func (a adds) KeepApps(ctx context.Context, link string) ([]string, error) {
	seen, err := a.Service.KeepApps(ctx, link)
	a.app()
	return seen, err
}

// Another pod puts an app on the phone and dies before it has kept the file. Whoever looks after the files of the others at that
// moment has not seen this one, and must not say that all are kept: the file would go with its build.
func TestWhole_AnotherAppMeanwhile(t *testing.T) {
	for what, lost := range map[string]bool{"the others are there": false, "their files are gone": true} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t)
			p := e.android()
			if lost {
				e.lost(p.Apps[0].BuildID)
			}
			sent, err := e.send(ours, "cinema.apk", apkOf("Cinema", "1"))
			if err != nil {
				t.Fatal(err)
			}
			due := func() {
				e.sql(`UPDATE build_gateway_phones SET app_kept = FALSE, created_at = now() - interval '2 minutes'`)
			}
			due()
			s := e.podWith(adds{e.demos(), func() {
				e.sql(`INSERT INTO build_gateway_demo_link_apps (id, link_id, build_id, artifact, app, app_id, bytes)
SELECT 'another', link_id, $1, 'cinema.apk', 'Cinema', 'com.example.cinema', 1 FROM build_gateway_phones`, sent.BuildID)
				e.sql(`UPDATE build_gateway_phones SET app_kept = FALSE`)
			}}, secret)
			if err := s.Sweep(bg); err != nil {
				t.Fatal(err)
			}
			if one[bool](e, `SELECT app_kept FROM build_gateway_phones`) {
				t.Error("it says that all files are kept")
			}
			e.sweep()
			if !one[bool](e, `SELECT app_kept FROM build_gateway_phones`) || !e.keptUntil(sent.BuildID) {
				t.Error("the file of the other app is not kept")
			}
		})
	}
}

// The page reads here whether this phone takes another app, and says so only then.
func TestWhole_TakesAnotherApp(t *testing.T) {
	e := newEnv(t)
	e.whole = []string{builds.PlatformAndroid}
	android := e.built(builds.PlatformAndroid, ours)
	stays, iphone, temporary := e.make(ours, android, NewPhone{}), e.make(ours, e.built(builds.PlatformIOS, ours), NewPhone{}), e.make(ours, android, NewPhone{Temporary: true})
	if !stays.Whole || iphone.Whole || temporary.Whole {
		t.Errorf("one that stays %v, an iPhone %v, a temporary one %v", stays.Whole, iphone.Whole, temporary.Whole)
	}
	e.whole = nil
	if e.get(stays).Whole {
		t.Error("it is switched off")
	}
}

// Its owner has added a newer version of the app before the service says that the file of the old one is gone.
func TestWhole_ANewerOneIsNotMissing(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	d := e.open(p)
	e.come(d)
	e.lost(p.Apps[0].BuildID)
	var once sync.Once
	e.looks = func(build string) {
		if build == p.Apps[0].BuildID {
			once.Do(func() { e.added(p, "shop.apk", apkOf("Shop", "2")) })
		}
	}
	e.round(d)
	e.eventually("the end of the opening", func() bool {
		return one[bool](e, `SELECT status = 'ended' FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	if now := e.get(p); now.Apps[0].BuildID == p.Apps[0].BuildID || now.Apps[0].NotInstalled {
		t.Errorf("%+v", now.Apps)
	}
}

// A temporary phone has one opening, and what is added is there at the next one.
func TestWhole_ATemporaryOneTakesNoOtherApp(t *testing.T) {
	e := newEnv(t)
	p := e.make(ours, e.built(builds.PlatformAndroid, ours), NewPhone{Temporary: true})
	_, err := e.add(p, "cinema.apk", apkOf("Cinema", "1"))
	e.refusedAs(err, "phone_temporary")
	if now := e.get(p); !slices.Equal(names(now), []string{"Shop"}) {
		t.Errorf("%v", names(now))
	}
}

// An app that nobody can name is the only one of its phone. The order could name just the other one, and the first would lose its data.
func TestWhole_AnAppWithoutAName(t *testing.T) {
	e := newEnv(t)
	for i, platform := range []string{builds.PlatformAndroid, builds.PlatformIOS} {
		p := e.make(ours, e.built(platform, ours), NewPhone{})
		e.sql(`TRUNCATE build_gateway_demo_link_apps`)
		e.lost(p.BuildID)
		add := func(what string) {
			t.Helper()
			_, err := e.add(p, []string{"cinema.apk", "Cinema.zip"}[i], []string{apkOf("Cinema", "1"), iosNamed("Cinema", "com.example.cinema")}[i])
			e.refusedAs(err, "app_without_name")
			if now := e.get(p); len(now.Apps) != 1 {
				t.Errorf("%s, %s: %v", platform, what, names(now))
			}
		}
		add("before it has its list")
		if err := e.demos().Round(bg); err != nil {
			t.Fatal(err)
		}
		if !one[bool](e, `SELECT app_id = '' FROM build_gateway_demo_link_apps a JOIN build_gateway_phones p USING (link_id) WHERE p.id = $1`, p.ID) {
			t.Fatal("it has a name")
		}
		add("with its list")
	}
	// Its file is there, and has no name in it.
	sent, err := e.send(ours, "Nameless.zip", iosNamed("Nameless", ""))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.add(e.make(ours, sent.BuildID, NewPhone{}), "Cinema.zip", iosNamed("Cinema", "com.example.cinema"))
	e.refusedAs(err, "app_without_name")
}

// What the machine says of the apps at the end.
func TestWhole_TheWordOfTheMachine(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	e.added(p, "chess.apk", apkOf("Chess", "1"))
	p = e.added(p, "notes.apk", apkOf("Notes", "1"))
	m := e.opened(p, base, Choice{})
	m.save(1, "all of it").must(t, "save", 200, "")
	// While it is open he gives it a newer Chess, and one more app.
	e.added(p, "chess-2.apk", apkOf("Chess", "2"))
	e.added(p, "maps.apk", apkOf("Maps", "1"))
	e.pause(p)
	said := `{"last_save":1,"apps":{"com.example.shop":"removed","com.example.chess":"removed","com.example.notes":"not_installed","com.example.maps":"removed","com.example.nothing":"removed","com.example.cinema":"a word of tomorrow"}}`
	m.post("/done", "another key", said).must(t, "done with another key", 401, "bad_key")
	if got := names(e.get(p)); len(got) != 5 {
		t.Fatalf("somebody without the key has changed the phone: %v", got)
	}
	m.post("/done", m.own, said).must(t, "done", 204, "")
	now := e.get(p)
	if !slices.Equal(names(now), []string{"Cinema", "Chess", "Notes", "Maps"}) || now.App != "Cinema" {
		t.Fatalf("%v", names(now))
	}
	for i, missing := range []bool{false, false, true, false} {
		if now.Apps[i].NotInstalled != missing {
			t.Errorf("%s: not installed: %v", now.Apps[i].App, now.Apps[i].NotInstalled)
		}
	}
	if e.keptUntil(p.Apps[0].BuildID) {
		t.Error("the file of the app that he has removed is still kept")
	}
	// The same word again changes nothing, also when he has put the app back meanwhile.
	e.added(p, "shop.apk", string(apktest.Shop.Unsigned()))
	m.post("/done", m.own, said).must(t, "done again", 204, "")
	if got := names(e.get(p)); !slices.Equal(got, []string{"Cinema", "Chess", "Notes", "Maps", "Shop"}) {
		t.Errorf("%v", got)
	}
	m.gone()

	// The next time all are there, and the card says no more that one was missing.
	m = e.opened(p, base, Choice{})
	e.pause(p)
	m.done(0, "").must(t, "done", 204, "")
	if now := e.get(p); len(now.Apps) != 5 || slices.ContainsFunc(now.Apps, func(a demos.OwnedApp) bool { return a.NotInstalled }) {
		t.Errorf("%+v", now.Apps)
	}
	m.gone()

	// He removes every one of them: the phone stays, without any.
	m = e.opened(p, base, Choice{})
	e.pause(p)
	m.post("/done", m.own, `{"last_save":0,"apps":{"com.example.shop":"removed","com.example.chess":"removed","com.example.notes":"removed","com.example.maps":"removed","com.example.cinema":"removed"}}`).must(t, "done", 204, "")
	now = e.get(p)
	if len(now.Apps) != 0 || now.App != "" {
		t.Errorf("%+v", now.Apps)
	}
	m.gone()
}

// A phone from before has no list. It gets one, its data stays, and a newer build of its app does not stand beside it.
func TestWhole_APhoneFromBefore(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	broken := e.make(ours, e.built(builds.PlatformAndroid, ours), NewPhone{Name: "Broken"})
	before := func() { e.sql(`TRUNCATE build_gateway_demo_link_apps`) }
	before()
	if now := e.get(p); !slices.Equal(names(now), []string{"Shop"}) {
		t.Fatalf("%+v", now.Apps)
	}
	now := e.added(p, "shop.apk", string(apktest.Shop.Unsigned(apktest.File{Name: "assets/new", Content: []byte("x")})))
	if len(now.Apps) != 1 || now.Apps[0].Artifact != "shop.apk" {
		t.Fatalf("%+v", now.Apps)
	}

	// Nobody has touched it: the next round gives it its list, so it opens with a home screen.
	before()
	e.sql(`DELETE FROM build_gateway_builds WHERE id = $1`, broken.BuildID)
	if err := e.demos().Round(bg); err != nil {
		t.Fatal(err)
	}
	if err := e.demos().Round(bg); err != nil {
		t.Fatal(err)
	}
	m := e.opened(p, base, Choice{})
	env, files := e.sent(m.demo)
	if env["DEMO_HOME"] != "1" || !strings.Contains(files["app/apps.json"], `"com.example.shop"`) {
		t.Errorf("%v", env)
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demo_link_apps`); n != 2 {
		t.Errorf("%d apps have a row: the one whose file is gone is asked for in every round", n)
	}
}

// The switch is the way back, for each platform by itself: the phone opens with its oldest app, as before, and what he has added is still there.
func TestWhole_SwitchedOff(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	p = e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	e.whole = []string{builds.PlatformIOS}
	d := e.open(p)
	e.come(d)
	e.round(d)
	env, files := e.sent(d)
	if _, there := env["DEMO_HOME"]; there || env["DEMO_APP"] != "app/app.apk" || len(files) != 2 || files["app/app.apk"] != string(apktest.Shop.Unsigned()) {
		t.Errorf("%v, %d files", env, len(files))
	}
	_, err := e.add(p, "chess.apk", apkOf("Chess", "1"))
	e.refusedAs(err, "switched_off")
	if now := e.get(p); !slices.Equal(names(now), []string{"Shop", "Cinema"}) || now.Apps[1].Waits {
		t.Errorf("%+v", now.Apps)
	}
	iphone := e.make(ours, e.built(builds.PlatformIOS, ours), NewPhone{})
	if e.added(iphone, "Cinema.zip", iosNamed("Cinema", "com.example.cinema")); iphone.Name != "My iPhone" {
		t.Errorf("a whole iPhone is called %q", iphone.Name)
	}
	e.whole = nil
	_, err = e.add(iphone, "Chess.zip", iosNamed("Chess", "com.example.chess"))
	e.refusedAs(err, "switched_off")
}

// An order that was made, but has not got its files yet, gets those that it has named, whatever happens in between.
func TestWhole_TheListOfAnOrderStays(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	d := e.open(p)
	e.come(d)
	e.files.FailPuts(errors.New("the store is away")) // the order is made, and its source does not get through
	_ = e.demos().Round(bg)
	e.eventually("the order, given back for a second try", func() bool { // that is 10 s later, and a pod that still sends has it for longer
		return one[bool](e, `SELECT order_id IS NOT NULL AND ordered_at IS NULL AND claimed_until < now() + interval '11 seconds' FROM build_gateway_demos`)
	})
	e.files.FailPuts(nil)
	e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second'`)
	e.round(d)
	_, files := e.sent(d)
	var list []map[string]string
	if err := json.Unmarshal([]byte(files["app/apps.json"]), &list); err != nil || len(list) != 1 || len(files) != 3 {
		t.Errorf("%s, %d files, %v", files["app/apps.json"], len(files), err)
	}
	if now := e.get(p); !now.Apps[1].Waits {
		t.Error("the new app does not wait for the next opening")
	}
}
