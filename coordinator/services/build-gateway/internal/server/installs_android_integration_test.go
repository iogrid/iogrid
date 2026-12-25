//go:build integration

// The way of an app to an Android phone (docs/contracts/builds-v1), through the routes and
// against a real PostgreSQL.

package server_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
)

const publicBase = "https://build.example.org"

// androidBuild is a build for Android that a trusted machine has finished, with these results.
func (p *phones) androidBuild(key string, results map[string][]byte) string {
	p.Helper()
	return p.finished(mac, key, `{"platform":"android","git_url":"https://example.org/app.git","git_ref":"main","build_command":"./gradlew assembleRelease"}`, results)
}

// unsigned is what a project returns whose build knows no key.
func unsigned(app apktest.App) map[string][]byte {
	return map[string][]byte{"app-release-unsigned.apk": app.Unsigned()}
}

const signedPath = "/signed/app-release-unsigned.apk"

// sendSigned sends a signed app back.
func (p *phones) sendSigned(build, path, key string, app []byte, headers ...string) (int, string, []byte) {
	p.Helper()
	status, why, raw, _ := p.ask(0, "PUT", "/v1/builds/"+build+path, key, string(app), append([]string{"X-Iogrid-Sha256", sumOf(string(app))}, headers...)...)
	return status, why, raw
}

func (p *phones) signed(build string, app []byte) {
	p.Helper()
	if status, _, raw := p.sendSigned(build, signedPath, "key-of-ada", app); status != 201 {
		p.Fatalf("the signed app: %d %s", status, raw)
	}
}

type addressBody struct {
	URL       string
	Size      int64
	SHA256    string
	ExpiresAt time.Time `json:"expires_at"`
}

// address returns the path of a new address of the file of a link.
func (p *phones) address(ref string) string {
	p.Helper()
	var a addressBody
	if err := json.Unmarshal(p.wants("an address", 201, "", "POST", "/v1/install-links/download", "", refBody(ref)), &a); err != nil {
		p.Fatal(err)
	}
	path, ok := strings.CutPrefix(a.URL, publicBase)
	if !ok || !strings.HasPrefix(path, "/v1/install-files/") {
		p.Fatalf("the address is %q", a.URL)
	}
	return path
}

func TestAndroid_FromTheBuildToThePhone(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	key := apktest.NewKey("Ada")
	cert := key.Certificate()
	build := p.androidBuild("key-of-ada", unsigned(apktest.Shop))
	links := "/v1/builds/" + build + "/install-links"
	for range 2 { // the second answer comes from what is stored
		p.wants("before it is signed", 409, "not_signed", "POST", links, "key-of-ada", "")
	}
	app := key.Sign(apktest.Shop.Unsigned())
	status, _, raw := p.sendSigned(build, signedPath, "key-of-ada", app)
	var back struct{ App map[string]any }
	if err := json.Unmarshal(raw, &back); err != nil || status != 201 {
		t.Fatalf("%d %s, %v", status, raw, err)
	}
	l := p.linkAnswer("key-of-ada", build, "")
	for name, want := range map[string]any{
		"platform": "android", "name": "Shop", "bundle_id": "com.example.shop", "package_name": "com.example.shop", "version": "1.4.0", "build": "57",
		"minimum_ios": "", "minimum_android": "8.0", "size": float64(len(app)), "sha256": sumOf(string(app)), "certificate_sha256": hex.EncodeToString(cert[:]), "registered": "unknown",
	} {
		if back.App[name] != want || l.App[name] != want {
			t.Errorf("%s: %v and %v, want %v", name, back.App[name], l.App[name], want)
		}
	}
	if len(back.App) != 14 || len(l.App) != 14 || l.Rights.Known {
		t.Errorf("app: %v, rights %+v", l.App, l.Rights)
	}

	ref := l.reference(t)
	var look map[string]any
	if err := json.Unmarshal(p.wants("look", 200, "", "POST", "/v1/install-links/lookup", "", refBody(ref)), &look); err != nil {
		t.Fatal(err)
	}
	if ps, _ := look["permissions"].([]any); look["platform"] != "android" || look["package_name"] != "com.example.shop" || len(ps) != 2 || len(look) != 14 {
		t.Errorf("the page reads %v", look)
	}
	p.wants("the helper of an iPhone", 409, "other_platform", "POST", "/v1/installs", "", refBody(ref))

	var a addressBody
	if err := json.Unmarshal(p.wants("an address", 201, "", "POST", "/v1/install-links/download", "", refBody(ref)), &a); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(a.URL, "/Shop.apk") || a.Size != int64(len(app)) || a.SHA256 != sumOf(string(app)) || time.Until(a.ExpiresAt) > 10*time.Minute || strings.Contains(a.URL, ref[:20]) {
		t.Errorf("address: %+v", a)
	}
	path := strings.TrimPrefix(a.URL, publicBase)
	for pod := range p.pods {
		status, _, got, h := p.ask(pod, "GET", path, "", "")
		if status != 200 || !bytes.Equal(got, app) {
			t.Fatalf("pod %d: %d, %d bytes of %d", pod, status, len(got), len(app))
		}
		for name, want := range map[string]string{"Content-Type": "application/vnd.android.package-archive", "Content-Disposition": `attachment; filename="Shop.apk"`,
			"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Accept-Ranges": "bytes"} {
			if h.Get(name) != want {
				t.Errorf("%s: %q", name, h.Get(name))
			}
		}
	}
	if status, _, got, _ := p.ask(1, "GET", path, "", "", "Range", "bytes=100-"); status != 206 || !bytes.Equal(got, app[100:]) {
		t.Errorf("the rest of a download: %d, %d bytes", status, len(got))
	}
	if status, _, got, h := p.ask(0, "HEAD", path, "", ""); status != 200 || len(got) != 0 || h.Get("Content-Length") != "" && h.Get("Content-Length") == "0" {
		t.Errorf("HEAD: %d, %v", status, h)
	}
	p.later(10*time.Minute + time.Second)
	p.wants("ten minutes later", 410, "link_expired", "GET", path, "", "")
	p.wants("no address", 404, "link_unknown", "GET", "/v1/install-files/"+install.NewSecret().Reveal()+"/Shop.apk", "", "")
	p.wants("half an address", 404, "link_unknown", "GET", path[:40]+"/Shop.apk", "", "")
	// The link is good for a day, and its reference is no address.
	p.wants("the reference", 404, "link_unknown", "GET", "/v1/install-files/"+ref+"/Shop.apk", "", "")
	p.wants("again", 200, "", "GET", p.address(ref), "", "")
}

func TestAndroid_FiveAddressesForALink(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.androidBuild("key-of-ada", map[string][]byte{"app-release.apk": apktest.NewKey("Ada").Sign(apktest.Shop.Unsigned())})
	l := p.linkAnswer("key-of-ada", build, "") // the build has signed it itself
	ref := l.reference(t)
	var got, used atomic.Int64
	var last atomic.Value
	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() {
			switch status, why, raw, _ := p.ask(i%2, "POST", "/v1/install-links/download", "", refBody(ref)); {
			case status == 201:
				got.Add(1)
				last.Store(string(raw))
			case status == 410 && why == "link_used":
				used.Add(1)
			default:
				t.Errorf("%d %s", status, raw)
			}
		})
	}
	all.Wait()
	if got.Load() != install.Addresses || used.Load() != 20-install.Addresses {
		t.Fatalf("%d addresses, %d times used", got.Load(), used.Load())
	}
	p.wants("look", 410, "link_used", "POST", "/v1/install-links/lookup", "", refBody(ref))
	p.wants("the helper of an iPhone", 410, "link_used", "POST", "/v1/installs", "", refBody(ref))
	if raw := p.wants("the list", 200, "", "GET", "/v1/builds/"+build+"/install-links", "key-of-ada", ""); !strings.Contains(string(raw), `"state":"used"`) {
		t.Errorf("its maker reads %s", raw)
	}
	// The last address is good for its ten minutes, also if nobody else needs the file.
	var a addressBody
	_ = json.Unmarshal([]byte(last.Load().(string)), &a)
	path := strings.TrimPrefix(a.URL, publicBase)
	p.wants("the last address", 200, "", "GET", path, "", "")
	links := "/v1/builds/" + build + "/install-links/" + l.ID
	p.wants("withdraw it", 204, "", "DELETE", links, "key-of-ada", "")
	p.wants("after that", 410, "link_expired", "GET", path, "", "")
}

func TestAndroid_ADebugVariantIsForItsMaker(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	app := apktest.Shop
	app.Debuggable = true
	// Beside the app a build can return its tests, a bundle for the store and pictures.
	results := func(key apktest.Key) map[string][]byte {
		return map[string][]byte{"app-debug.apk": key.Sign(app.Unsigned()), "app-debug-androidTest.apk": key.Sign(apktest.App{Package: "com.example.shop.test", MinSDK: 26, TargetSDK: 36}.Unsigned()),
			"app-release.aab": apktest.Shop.Unsigned(), "phone.mp4": []byte("film")}
	}
	key := apktest.NewKey("Android Debug")
	warnings := func(key apktest.Key) string {
		t.Helper()
		var words []string
		all, _ := p.linkAnswer("key-of-ada", p.androidBuild("key-of-ada", results(key)), "").App["warnings"].([]any)
		for _, w := range all {
			words = append(words, w.(string))
		}
		return strings.Join(words, " ")
	}
	for i, c := range []struct {
		key  apktest.Key
		want string
	}{{key, "debug_key debuggable"}, {key, "debug_key debuggable"},
		// Each machine makes such a key of its own.
		{apktest.NewKey("Android Debug"), "debug_key debuggable key_changed"}, {apktest.NewKey("Ada"), "debuggable key_changed"}} {
		if got := warnings(c.key); got != c.want {
			t.Errorf("%d: %q, want %q", i, got, c.want)
		}
	}
}

func TestAndroid_WhatIsNotTakenBack(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	key := apktest.NewKey("Ada")
	good := key.Sign(apktest.Shop.Unsigned())
	results := unsigned(apktest.Shop)
	results["app-release.aab"] = apktest.Shop.Unsigned()
	build := p.androidBuild("key-of-ada", results)
	p.signed(build, good)
	ref := p.link("key-of-ada", build)

	older, other, split := apktest.Shop, apktest.Shop, apktest.Shop
	older.TargetSDK, other.Build, split.Split = 23, 58, "config.de"
	unalignedFiles := apktest.Shop.Files()
	unalignedFiles[2].At, unalignedFiles[1].Name = 0, "classes.dex"
	unaligned := apktest.Archive(append(unalignedFiles[:2:2], apktest.File{Name: strings.Repeat("a", 1+(3-len(apktest.Archive(unalignedFiles[:2]...))%4+4)%4)}, unalignedFiles[2])...)
	oldest := apktest.Shop.Unsigned(apktest.File{Name: "META-INF/MANIFEST.MF"}, apktest.File{Name: "META-INF/A.SF"}, apktest.File{Name: "META-INF/A.RSA"})
	iPhone := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	of := func(result []byte) string {
		return p.androidBuild("key-of-ada", map[string][]byte{"app-release-unsigned.apk": result})
	}

	for what, c := range map[string]struct {
		build, path, key string
		app              []byte
		status           int
		reason           string
		headers          []string
	}{
		"the app of another build":    {build, signedPath, "key-of-ada", key.Sign(other.Unsigned()), 422, "package_not_the_build", nil},
		"something new in it":         {build, signedPath, "key-of-ada", key.Sign(apktest.Shop.Unsigned(apktest.File{Name: "assets/x"})), 422, "package_not_the_build", nil},
		"not signed":                  {build, signedPath, "key-of-ada", apktest.Shop.Unsigned(), 422, "package_not_signed", nil},
		"only the oldest signature":   {build, signedPath, "key-of-ada", oldest, 422, "package_signature_too_old", nil},
		"no app":                      {build, signedPath, "key-of-ada", []byte("no app"), 422, "package_not_an_app", nil},
		"for an old Android":          {of(older.Unsigned()), signedPath, "key-of-ada", key.Sign(older.Unsigned()), 422, "package_target_too_old", nil},
		"a part of an app":            {of(split.Unsigned()), signedPath, "key-of-ada", key.Sign(split.Unsigned()), 422, "package_split", nil},
		"resources at another place":  {of(unaligned), signedPath, "key-of-ada", key.Sign(unaligned), 422, "package_resources_compressed", nil},
		"a bundle":                    {build, "/signed/app-release.aab", "key-of-ada", good, 422, "package_is_bundle", nil},
		"no such result":              {build, "/signed/app.apk", "key-of-ada", good, 404, "no_such_file", nil},
		"a build for the iPhone":      {iPhone, "/signed/Demo.xcarchive.zip", "key-of-ada", good, 422, "package_not_an_app", nil},
		"the build of somebody else":  {build, signedPath, "key-of-bob", good, 404, "not_found", nil},
		"without a key":               {build, signedPath, "", good, 401, "missing_api_key", nil},
		"another file than it says":   {build, signedPath, "key-of-ada", good, 400, "checksum_mismatch", []string{"X-Iogrid-Sha256", sumOf("x")}},
		"without a checksum":          {build, signedPath, "key-of-ada", good, 400, "validation_failed", []string{"X-Iogrid-Sha256", ""}},
		"much larger than the result": {build, signedPath, "key-of-ada", make([]byte, 34<<20), 413, "too_large", nil},
	} {
		if status, why, raw := p.sendSigned(c.build, c.path, c.key, c.app, c.headers...); status != c.status || why != c.reason {
			t.Errorf("%s: %d %q, want %d %q: %s", what, status, why, c.status, c.reason, raw)
		}
	}
	// None of them has taken the place of the good one, and none is still there.
	p.wants("the link from before", 200, "", "GET", p.address(ref), "", "")
	p.sweep()
	if n := len(p.files.Keys("installs/")); n != 1 {
		t.Errorf("%d files", n)
	}

	p.trust(mac, time.Time{})
	if status, why, _ := p.sendSigned(build, signedPath, "key-of-ada", good); status != 422 || why != "mac_not_trusted" {
		t.Errorf("from a machine that is not trusted: %d %q", status, why)
	}
	p.wants("a link from before", 410, "link_expired", "POST", "/v1/install-links/download", "", refBody(ref))
	p.trust(mac, time.Now().Add(-time.Hour))

	if _, _, raw, _ := p.ask(0, "POST", "/v1/builds/"+p.androidBuild("key-of-ada", map[string][]byte{"app-release.aab": apktest.Shop.Unsigned()})+"/install-links", "key-of-ada", ""); !strings.Contains(string(raw), "package_is_bundle") {
		t.Errorf("only a bundle: %s", raw)
	}
	p.wants("no app at all", 422, "no_app", "POST", "/v1/builds/"+p.androidBuild("key-of-ada", map[string][]byte{"report.html": nil})+"/install-links", "key-of-ada", "")
	p.wants("two apps", 409, "several_apps", "POST", "/v1/builds/"+p.androidBuild("key-of-ada", map[string][]byte{"a.apk": good, "b.apk": good})+"/install-links", "key-of-ada", "")
}

func TestAndroid_AnotherSignedAppTakesItsPlace(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.androidBuild("key-of-ada", unsigned(apktest.Shop))
	p.wants("before it is signed", 409, "not_signed", "POST", "/v1/builds/"+build+"/install-links", "key-of-ada", "")
	first, second := apktest.NewKey("One").Sign(apktest.Shop.Unsigned()), apktest.NewKey("Two").Sign(apktest.Shop.Unsigned())
	p.signed(build, first)
	old := p.link("key-of-ada", build)
	address := p.address(old)
	p.signed(build, second)
	p.wants("the old link", 410, "link_replaced", "POST", "/v1/install-links/lookup", "", refBody(old))
	p.wants("its address", 410, "link_replaced", "GET", address, "", "")
	if got := p.wants("the new link", 200, "", "GET", p.address(p.link("key-of-ada", build)), "", ""); !bytes.Equal(got, second) {
		t.Error("the new link brings another file")
	}
	if n := len(p.files.Keys("installs/")); n != 1 {
		t.Errorf("%d files", n)
	}
	// The app for the iPhone with the same name is another one.
	iPhone := p.link("key-of-ada", p.build("key-of-ada", demoApp("com.example.shop", "1.0")))
	p.wants("the one for the iPhone", 409, "other_platform", "POST", "/v1/install-links/download", "", refBody(iPhone))
	again := p.link("key-of-ada", build)
	p.redeem(iPhone)
	p.wants("the one for Android", 200, "", "POST", "/v1/install-links/lookup", "", refBody(again))

	p.wants("take all back", 204, "", "DELETE", "/v1/builds/"+build+"/install-links", "key-of-ada", "")
	p.wants("after that", 410, "link_withdrawn", "POST", "/v1/install-links/download", "", refBody(again))
	p.wants("and it is not signed any more", 409, "not_signed", "POST", "/v1/builds/"+build+"/install-links", "key-of-ada", "")
}

// Whoever signs at home needs some time between the file and the link, and may want another link
// two days later.
func TestAndroid_ASignedAppStays(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.androidBuild("key-of-ada", unsigned(apktest.Shop))
	p.signed(build, apktest.NewKey("Ada").Sign(apktest.Shop.Unsigned()))
	kept := func(when string, want int) {
		t.Helper()
		p.sweep()
		if n := len(p.files.Keys("installs/")); n != want {
			t.Fatalf("%s: %d files, want %d", when, n, want)
		}
	}
	p.later(2 * time.Hour)
	kept("two hours without a link", 1)
	p.link("key-of-ada", build)
	p.later(48 * time.Hour)
	kept("after the link", 1)
	ref := p.link("key-of-ada", build)
	p.later(23*time.Hour + 58*time.Minute)
	path := p.address(ref)
	p.later(4 * time.Minute) // the link has ended, its address has not
	if err := p.installs[0].Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.wants("a download at the end of the day", 200, "", "GET", path, "", "")
	p.later(10 * time.Minute)
	kept("when nobody needs it", 0)
}

func TestAndroid_OnlyOurPageReadsTheAnswer(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ref := p.link("key-of-ada", p.androidBuild("key-of-ada", map[string][]byte{"app-release.apk": apktest.NewKey("Ada").Sign(apktest.Shop.Unsigned())}))
	const path = "/v1/install-links/download"
	for origin, allowed := range map[string]string{"https://example.org": "https://example.org", "https://example.com": "", "null": ""} {
		if status, _, _, h := p.ask(0, "POST", path, "", refBody(ref), "Origin", origin); status != 201 || h.Get("Access-Control-Allow-Origin") != allowed {
			t.Errorf("%s: %d %q", origin, status, h.Get("Access-Control-Allow-Origin"))
		}
	}
	if status, _, _, h := p.ask(0, http.MethodOptions, path, "", "", "Origin", "https://example.org", "Access-Control-Request-Method", "POST"); status != 204 || h.Get("Access-Control-Allow-Methods") != "POST" {
		t.Errorf("the question before: %d %v", status, h)
	}
	if _, _, _, h := p.ask(0, "GET", p.address(ref), "", "", "Origin", "https://example.org"); h.Get("Access-Control-Allow-Origin") != "" {
		t.Error("a page may read the file")
	}
}

// Who sends slowly, or goes away, leaves nothing behind, and his next try is not refused.
func TestAndroid_ASenderWhoGoesAway(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.androidBuild("key-of-ada", unsigned(apktest.Shop))
	app := apktest.NewKey("Ada").Sign(apktest.Shop.Unsigned())
	r, w := io.Pipe()
	req, _ := http.NewRequest("PUT", p.pods[0].URL+"/v1/builds/"+build+signedPath, r)
	req.Header.Set("Authorization", "Bearer key-of-ada")
	req.Header.Set("X-Iogrid-Sha256", sumOf(string(app)))
	req.ContentLength = int64(len(app))
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	_, _ = w.Write(app[:100])
	for deadline := time.Now().Add(10 * time.Second); p.count(`build_gateway_install_files WHERE state = 'making'`) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it does not begin")
		}
	}
	if status, why, _ := p.sendSigned(build, signedPath, "key-of-ada", app); status != 503 || why != "busy" {
		t.Errorf("a second one at the same time: %d %q", status, why)
	}
	_ = w.CloseWithError(io.ErrClosedPipe)
	<-done
	for deadline := time.Now().Add(10 * time.Second); p.count(`build_gateway_install_files WHERE state = 'making'`) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it does not end")
		}
	}
	if keys := p.files.Keys("installs/"); len(keys) != 0 {
		t.Errorf("there is still %v", keys)
	}
	p.signed(build, app)
	if got := p.wants("the file", 200, "", "GET", p.address(p.link("key-of-ada", build)), "", ""); !slices.Equal(got, app) {
		t.Error("it is another file")
	}
}
