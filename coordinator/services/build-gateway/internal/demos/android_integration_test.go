//go:build integration

package demos

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// From the link to the end: a phone with Android in the machine, and its own program.
func TestDemo_Android(t *testing.T) {
	e := newEnv(t)
	e.android = true
	l, reference := e.linkAndroid()
	if l.App != "Shop" || l.Platform != builds.PlatformAndroid || l.Artifact != "app-release-unsigned.apk" ||
		strings.Contains(l.Note, "Mac") || !strings.Contains(l.Note, "Every server that the app calls") || !strings.Contains(l.Note, "connected straight to") {
		t.Fatalf("%+v", l)
	}
	d := e.start(reference)
	if d.State.State != Waiting || d.Platform != builds.PlatformAndroid || d.App != "Shop" {
		t.Fatalf("%+v", d)
	}
	e.round()
	order := e.order(d.ID)
	b, err := e.builds.Get(bg, maker, order)
	if err != nil {
		t.Fatal(err)
	}
	if b.Platform != builds.PlatformAndroid || b.XcodeVersion != "" || b.BuildCommand != "bash demo/run.sh" || b.DemoID != d.ID || !b.HasSecrets ||
		len(b.ArtifactPaths) != 0 || b.EnvVars["DEMO_APP"] != "app/app.apk" || b.EnvVars["DEMO_URL"] != "wss://builds.example/v1/demos/"+d.ID+"/device" {
		t.Errorf("the order: %+v", b)
	}
	sent := e.macs.Submissions()[len(e.macs.Submissions())-1]
	if sent.BuildID != order || !sent.Demo || !sent.NeedsTrustedMac || sent.Android == nil || sent.Android.MemoryMiB != 4096 {
		t.Errorf("handed over as %+v, %+v", sent, sent.Android)
	}
	_, src, err := e.builds.OpenSource(bg, order)
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(src)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name] = string(body)
	}
	if len(files) != 3 || files["demo/run.sh"] != "echo android" || files["demo/bin/phone"] != "the other program" || files["app/app.apk"] != string(apktest.Shop.Unsigned()) {
		t.Errorf("the source has %d files, run.sh %q", len(files), files["demo/run.sh"])
	}
	epoch := e.running(d)
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Viewer: true}); a.State.State != Running || a.State.Platform != builds.PlatformAndroid {
		t.Errorf("what demo-gateway reads: %+v", a.State)
	}
	links, err := e.pod().Links(bg, maker, l.BuildID)
	if err != nil || len(links) != 1 || links[0].Platform != builds.PlatformAndroid {
		t.Errorf("%+v %v", links, err)
	}

	// Somebody switches Android off. Whoever has his phone keeps it.
	e.android = false
	e.round()
	if st := e.state(d); st.State != Running {
		t.Errorf("he had his phone, and it is %+v", st)
	}
}

func TestLink_OnlyForAnAPKThatThePhoneTakes(t *testing.T) {
	e := newEnv(t)
	e.android = true
	app := func(change func(*apktest.App), processors ...string) string {
		a := apktest.Shop
		if change != nil {
			change(&a)
		}
		var libs []apktest.File
		for _, p := range processors {
			libs = append(libs, apktest.File{Name: "lib/" + p + "/libshop.so", Content: []byte("code")})
		}
		return string(a.Unsigned(libs...))
	}
	whole, foreign := app(nil), app(nil, "x86_64")
	theLib := apktest.File{Name: "lib/arm64-v8a/libprobe.so", Content: []byte("code")}
	lib := string(apktest.Archive(apktest.File{Name: "AndroidManifest.xml", Content: apktest.Shop.Manifest()}, theLib))
	noCode := apktest.Shop
	noCode.NoCode, noCode.NoIcon = true, true
	var crooked []byte
	files := apktest.Shop.Files()
	files[2].At = 0
	for i := 1; ; i++ { // until the table lies crooked
		crooked = apktest.Archive(apktest.File{Name: strings.Repeat("x", i)}, files[0], files[1], files[2])
		if a, err := apk.Read(bytes.NewReader(crooked), int64(len(crooked))); err != nil {
			t.Fatal(err)
		} else if !a.ResourcesPlain {
			break
		}
	}
	make := func(b *builds.Build, artifact string) (string, error) {
		l, err := e.pod().CreateLink(bg, by(maker, "maker"), b.ID, artifact, "", OwnLimits{})
		if err != nil {
			return "", err
		}
		return l.Artifact, nil
	}
	for name, c := range map[string]struct {
		results []string
		pick    string
		want    *Refusal
	}{
		"no result":                         {nil, "", ErrAppGone},
		"a bundle for the Play Store":       {[]string{"app.aab", whole}, "", ErrNoApp},
		"a text":                            {[]string{"a.txt", "x"}, "", ErrNoApp},
		"for the processor of a PC":         {[]string{"app.apk", foreign}, "", ErrWrongProcessor},
		"for a newer Android":               {[]string{"app.apk", app(func(a *apktest.App) { a.MinSDK = 35 })}, "", ErrNeedsNewer},
		"no code, and it does not say so":   {[]string{"app.apk", lib}, "", errNoCode},
		"no icon":                           {[]string{"app.apk", app(func(a *apktest.App) { a.NoIcon = true })}, "", errNoIcon},
		"only code for the processor":       {[]string{"app.apk", string(apktest.Archive(apktest.File{Name: "AndroidManifest.xml", Content: noCode.Manifest()}, theLib))}, "", errNoIcon},
		"resources that are not in place":   {[]string{"app.apk", string(apktest.NewKey("Example").Sign(crooked))}, "", errPacked},
		"two that the phone takes":          {[]string{"a.apk", whole, "b.apk", whole}, "", ErrNoApp},
		"a name that is not there":          {[]string{"a.apk", whole}, "b.apk", ErrNoApp},
		"the one that he names is not good": {[]string{"a.apk", whole, "b.apk", foreign}, "b.apk", ErrWrongProcessor},
	} {
		_, err := make(e.builtFor(builds.PlatformAndroid, maker, c.results...), c.pick)
		refused(t, name, err, c.want)
		if c.want.Code == ErrNoApp.Code && c.want != ErrNoApp && !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	split := e.builtFor(builds.PlatformAndroid, maker, "app-x86_64-release.apk", foreign, "app-arm64-v8a-release.APK", app(nil, "arm64-v8a"), "app.aab", whole)
	if got, err := make(split, ""); err != nil || got != "app-arm64-v8a-release.APK" {
		t.Errorf("an APK for each processor: %q %v", got, err)
	}
	// Each platform has its own kind of result.
	_, err := make(e.builtFor(builds.PlatformAndroid, maker, "Shop.app.zip", appZip("iPhoneSimulator")), "")
	refused(t, "an app for the simulator from a build for Android", err, ErrNoApp)
	_, err = make(e.built(maker, "app.apk", whole), "")
	refused(t, "an APK from a build for the iPhone", err, ErrNoApp)
}

// Without the program for it, or without the switch, there are demos of iPhone apps only.
func TestAndroidOff(t *testing.T) {
	e := newEnv(t)
	b := e.builtFor(builds.PlatformAndroid, maker, "app.apk", string(apktest.Shop.Unsigned()))
	_, err := e.pod().CreateLink(bg, by(maker, "maker"), b.ID, "", "", OwnLimits{})
	refused(t, "a link", err, ErrOff)
	e.android = true
	_, first := e.linkAndroid()
	l, second := e.linkAndroid()
	waits := e.start(first)
	e.android = false
	_, err = e.pod().Start(bg, second)
	refused(t, "a start", err, ErrOff)
	if left := one[int](e, `SELECT starts_left FROM build_gateway_demo_links WHERE id = $1`, l.ID); left != manyStarts {
		t.Errorf("%d starts left of %d", left, manyStarts)
	}
	_, iphone := e.linkBy("somebody else", other)
	goesOn := e.start(iphone)
	e.round()
	e.ended(waits, SwitchedOff)
	if st := e.state(goesOn); st.State != Waiting || st.Platform != builds.PlatformIOS || !st.Machine {
		t.Errorf("the demo of an iPhone app: %+v", st)
	}
	// A pod that has not the program sends no order without it, whatever it finds in the line.
	c := claimed{platform: builds.PlatformAndroid, id: waits.ID, workspace: maker, build: b.ID, artifact: "app.apk"}
	refused(t, "an order", e.pod().order(bg, c), ErrOff)
}

// How long the other phone takes says nothing about this one.
func TestStarts_OfEachPlatform(t *testing.T) {
	e := newEnv(t)
	e.android = true
	_, a := e.linkAndroid()
	_, i := e.linkBy("somebody else", other)
	android, iphone := e.start(a), e.start(i)
	for n := range 12 {
		e.sql(`INSERT INTO build_gateway_demos (id, link_id, workspace_id, person, viewer_key_sha256, status, order_done, ordered_at, begun_at, picture_at)
SELECT 'old' || $1::int, link_id, workspace_id, person, '', 'ended', TRUE, now(), now() - interval '50 seconds', now() FROM build_gateway_demos WHERE id = $2`, n, android.ID)
	}
	if got := e.state(android).UpTo; got != 50 {
		t.Errorf("Android: %d s", got)
	}
	if got := e.state(iphone).UpTo; got != freshStart {
		t.Errorf("the iPhone: %d s", got)
	}
}

// The tables are there already, from the release before, and its pods go on.
func TestEnsureSchema_OfTheReleaseBefore(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	e.sql(`ALTER TABLE build_gateway_demo_links DROP COLUMN platform`)
	for range 2 {
		if err := e.pod().EnsureSchema(bg); err != nil {
			t.Fatal(err)
		}
	}
	if d := e.start(reference); d.Platform != builds.PlatformIOS {
		t.Errorf("%+v", d)
	}
	e.sql(`INSERT INTO build_gateway_demo_links (id, reference_sha256, build_id, workspace_id, made_by, artifact, app, expires_at, starts_left)
SELECT 'of the release before', 'x', build_id, workspace_id, made_by, artifact, app, expires_at, starts_left FROM build_gateway_demo_links WHERE id = $1`, l.ID)
	links, err := e.pod().Links(bg, maker, l.BuildID)
	if err != nil || slices.ContainsFunc(links, func(l Link) bool { return l.Platform != builds.PlatformIOS }) || len(links) != 2 {
		t.Errorf("%+v %v", links, err)
	}
}

func TestHTTP_Android(t *testing.T) {
	e := newEnv(t)
	e.android = true
	h := e.api()
	good := e.builtFor(builds.PlatformAndroid, maker, "app.apk", string(apktest.Shop.Unsigned()))
	bad := e.builtFor(builds.PlatformAndroid, maker, "app.apk", string(apktest.Shop.Unsigned(apktest.File{Name: "lib/x86/libshop.so", Content: []byte("code")})))
	if code, got, _ := (call{"POST", "/v1/builds/" + bad.ID + "/demo-links", "", bearer("key-of-maker")}).to(h); code != 422 || got["error"] != "app_wrong_processor" {
		t.Errorf("%d %v", code, got)
	}
	code, link, _ := call{"POST", "/v1/builds/" + good.ID + "/demo-links", "", bearer("key-of-maker")}.to(h)
	if code != 201 || link["platform"] != "android" {
		t.Fatalf("%d %v", code, link)
	}
	_, reference, _ := strings.Cut(link["url"].(string), "#")
	code, demo, _ := call{"POST", "/v1/demos", `{"reference":"` + reference + `"}`, nil}.to(h)
	if code != 201 || demo["platform"] != "android" {
		t.Fatalf("%d %v", code, demo)
	}
	if code, got, _ := (call{"POST", "/v1/demos/" + demo["id"].(string) + "/state", "", bearer(demo["viewer_key"].(string))}).to(h); code != 200 || got["platform"] != "android" {
		t.Errorf("%d %v", code, got)
	}
}
