//go:build integration

package builds

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const noAndroidYet = "no trusted machine for Android is connected; private code and secrets go to trusted machines only"

// androidMac is a Mac whose owner has said yes to Android builds too, with the image for them
// as if it had made it. What each machine fetches from Google is made up: no test accepts
// Google's licence.
func (w *world) androidMac(t *testing.T, builds int) *mac {
	t.Helper()
	m := w.mac(t, builds)
	if err := os.Symlink(w.standIn, filepath.Join(m.dir, "arch")); err != nil {
		t.Fatal(err)
	}
	m.run(t, "--android-builds", "true", "configure")
	source, err := os.ReadFile("../../../daemon/crates/workload-ios/src/android.rs")
	if err != nil {
		t.Fatal(err)
	}
	find := func(what string) []string {
		t.Helper()
		found := regexp.MustCompile(what).FindStringSubmatch(string(source))
		if found == nil {
			t.Fatalf("iogridd has no %s any more", what)
		}
		return found
	}

	// The image: what the stand-in for Tart makes of a Debian, and the settings of the recipe.
	recipe := find(`const RECIPE: u32 = (\d+);`)[1]
	name := "iogridd-image-android-" + recipe + "-one"
	home := filepath.Join(".iogrid", "tart")
	for _, file := range []string{"config.json", "disk.img", "nvram.bin"} {
		write(t, m.dir, filepath.Join(home, "vms", "base", file), "example.org/debian@sha256:0")
	}
	tart := exec.Command(filepath.Join(m.dir, "tart"), "clone", "base", name)
	tart.Env = append(os.Environ(), "TART_HOME="+filepath.Join(m.dir, home), "TART_NO_AUTO_PRUNE=1")
	if out, err := tart.CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	write(t, m.dir, "calls", "")
	for _, gone := range []string{filepath.Join(home, "vms", "base"), filepath.Join("vms", name)} {
		if err := os.RemoveAll(filepath.Join(m.dir, gone)); err != nil {
			t.Fatal(err)
		}
	}
	image := filepath.Join(home, "vms", name)
	base := find(`const BASE: &str = "([^"\\]+)\\\s+([0-9a-f]{64})";`)
	write(t, m.dir, filepath.Join(image, "iogrid.json"),
		`{"platform":"android","recipe":1,"android_recipe":`+recipe+`,"from":"`+base[1]+base[2]+`"}`)
	write(t, m.dir, filepath.Join(image, "home/root/etc/profile.d/iogrid.sh"),
		"export ANDROID_HOME=\"$HOME/root/opt/android-kit\" ANDROID_SDK_ROOT=\"$HOME/root/opt/android-kit\"\n")
	if err := os.MkdirAll(filepath.Join(m.dir, image, "home/root/opt/android-kit"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Google's kit. The machine compares the sums, so the made-up files get those of the real ones.
	const licence = "made up"
	sums := fmt.Sprintf("%x %s\n", sha1.Sum([]byte(licence)), find(`licence: "([0-9a-f]{40})"`)[1])
	write(t, m.dir, "internet/"+find(`list: google\("([^"]+)"\)`)[1], `<license id="android-sdk-license" type="text">`+licence+`</license>`)
	parts := regexp.MustCompile(`archive\(\s*"([^"]+)",\s*"([0-9a-f]{64})",\s*&google\("([^"]+)"\)`).FindAllStringSubmatch(string(source), -1)
	if len(parts) < 3 {
		t.Fatalf("parts of the kit: %v", parts)
	}
	for _, part := range parts {
		packed := program(t, "it/aapt2", "#!/bin/bash\necho 'made up, for "+part[1]+"'\n")
		sums += fmt.Sprintf("%x %s\n", sha256.Sum256(packed), part[2])
		write(t, m.dir, "internet/"+part[3], string(packed))
	}
	write(t, m.dir, filepath.Join(image, "home/sums"), sums)
	for _, name := range []string{"sha1sum", "sha256sum"} {
		file := filepath.Join(m.dir, image, "home/bin", name)
		if err := os.WriteFile(file, []byte(`#!/bin/bash
out="$(/usr/bin/`+name+` "$@")" || exit
while read -r ours real; do out="${out/#$ours/$real}"; done < "$HOME/sums"
printf '%s\n' "$out"
`), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// program packs a file that may be executed into an archive.
func program(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: name, Method: zip.Deflate}
	h.SetMode(fs.FileMode(0o755))
	f, err := z.CreateHeader(h)
	if err == nil {
		_, err = f.Write([]byte(content))
	}
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// newApp is a project for Android, and builds is the command for it. The app that comes out is
// one that nobody has signed, as from any build without a key.
func (w *world) newApp(t *testing.T) (p *project, builds string) {
	t.Helper()
	p = &project{dir: t.TempDir(), code: "private code " + random(), secret: "s3cr3t-" + random()}
	write(t, p.dir, "app/src/Main.kt", p.code)
	if out, err := exec.Command(filepath.Join(w.bin, "make-apk"), p.dir, "Shop", "com.example.shop", "1.4.0", "0").CombinedOutput(); err != nil {
		t.Fatalf("make-apk: %v\n%s", err, out)
	}
	return p, "mkdir -p app/build/outputs/apk/debug app/build/tmp\n" +
		"cp unsigned.apk app/build/outputs/apk/debug/app-debug.apk\ncp unsigned.apk app/build/tmp/other.apk\n"
}

// An order for Android goes the way of one for the iPhone, but only to a Mac whose owner has
// said yes to Android too. With the switch off nothing new comes in, and what was taken goes on.
func androidApp(t *testing.T, w *world) {
	iPhones, both := w.mac(t, 2), w.androidMac(t, 1)
	iPhones.trust(t)
	iPhones.start(t)
	both.start(t)
	p, builds := w.newApp(t)
	p.tool = w.tool(t, p.dir, []string{"PASSWORD=" + p.secret}, "--platform", "android", "--secret", "PASSWORD", "--timeout", "5m",
		"--command", `echo "for $IOGRID_PLATFORM: $PASSWORD"
"$ANDROID_HOME/build-tools/36.0.0/aapt2"
`+waits+builds)
	p.id = p.tool.id(t)
	p.says(t, noAndroidYet)
	if v := w.build(t, p.id); v.Status != "queued" || v.Platform != "android" || v.QueuePosition != 1 {
		t.Fatalf("build = %+v", v)
	}
	both.trust(t)
	p.vm, p.attempt = both.vm(t, "app/src/Main.kt", p.code)
	eventually(t, "the log", func() bool { return strings.Contains(p.log.String(), "begun\n") })

	settings := w.gateway.env
	w.gateway.kill()
	w.gateway.env = append(settings[:len(settings):len(settings)], "BUILD_GATEWAY_ANDROID=off")
	w.gateway.start(t, w.bin)
	refused := w.tool(t, p.dir, nil, "--platform", "android", "--command", "true")
	refused.exits(t, 125)
	if !strings.Contains(refused.say.String(), "Android") {
		t.Errorf("with the switch off the tool says %q", &refused.say)
	}
	write(t, p.vm, "go", "")
	p.exits(t, 0)
	w.gateway.kill()
	w.gateway.env = settings
	w.gateway.start(t, w.bin)

	for _, line := range []string{"for android: ***\n", "made up, for build-tools/36.0.0\n"} {
		if !strings.Contains(p.log.String(), line) {
			t.Errorf("%q is not in the log %q", line, strings.ReplaceAll(p.log.String(), p.secret, "THE SECRET"))
		}
	}
	// Without a word about results the order returns the app, and nothing that lies around.
	result := filepath.Join(p.dir, "iogrid-results", "app-debug.apk")
	want := artifact{Name: "app-debug.apk", SHA256: sum(t, result), BuildID: p.id, ProviderID: both.id, AttemptID: p.attempt}
	if v := w.build(t, p.id); v.Status != "succeeded" || len(v.Artifacts) != 1 || v.Artifacts[0] != want {
		t.Errorf("build = %+v, want the result %+v", v, want)
	}
	if came, made := sum(t, result), sum(t, filepath.Join(p.dir, "unsigned.apk")); came != made {
		t.Errorf("the app came back with the sum %s, it had %s", came, made)
	}
	w.paid(t, p.id, both)
	if n := iPhones.begun(t); n != 0 {
		t.Errorf("a Mac without a yes to Android began %d builds", n)
	}
	both.nothingLeft(t, p.code, p.secret)
	iPhones.nothingLeft(t, p.code, p.secret)
	for _, s := range w.services() {
		s.nothingLeft(t, p.code, p.secret)
	}
}

// When the tests of an Android app fail, their reports come back without a word of the customer,
// for the tool names them, and never the app. The Mac signs what it returns as that of a build
// for Android. An order of the tool from before names no reports and gets none.
func androidTestsFail(t *testing.T, w *world) {
	m := w.androidMac(t, 1)
	m.trust(t)
	m.start(t)
	p, builds := w.newApp(t)
	by := m.publicKey(t)
	tests := `mkdir -p app/build/reports/tests app/build/test-results/debug
echo it-broke > app/build/reports/tests/index.html
echo '<testsuite/>' > app/build/test-results/debug/TEST-Shop.xml
`
	red := w.tool(t, p.dir, nil, "--platform", "android", "--signed-by", by, "--command", builds+tests+"exit 1")
	red.exits(t, 1)
	red.says(t, `exit code 1, failure "command"`)
	red.says(t, ", as files of a failed build\n")
	red.says(t, "platform      Android\n")
	v := w.build(t, red.id(t))
	var names []string
	for _, a := range v.OnFailure {
		names = append(names, a.Name)
	}
	slices.Sort(names)
	if v.Status != "failed" || v.Failure != "command" || len(v.Artifacts) != 0 || !slices.Equal(names, []string{"TEST-Shop.xml", "tests.zip"}) {
		t.Errorf("build = %+v", v)
	}
	if v.Measured.Xcode != "" || v.Measured.MacOS != "" || !strings.Contains(v.Measured.Image, "/debian@sha256:") || len(v.Measured.SourceSHA256) != 64 {
		t.Errorf("made with %+v", v.Measured)
	}
	if got, err := os.ReadFile(filepath.Join(p.dir, "iogrid-results-on-failure", "TEST-Shop.xml")); err != nil || string(got) != "<testsuite/>\n" {
		t.Errorf("the result of the tests: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(p.dir, "iogrid-results", "app-debug.apk")); !os.IsNotExist(err) {
		t.Errorf("the app of a failed build is a result: %v", err)
	}

	const onFailure = "iogrid-results-on-failure"
	plain := t.TempDir()
	write(t, plain, "a", "a")
	w.tool(t, plain, nil, "--platform", "android", "--command", tests+"exit 1").exits(t, 1)
	for _, name := range []string{"TEST-Shop.xml", "tests.zip"} {
		if _, err := os.Stat(filepath.Join(plain, onFailure, name)); err != nil {
			t.Errorf("without --signed-by: %v", err)
		}
	}

	// What v0.1.5-cli sends for the same command, and the way it brings the source.
	source, err := exec.Command("tar", "-cz", "-C", plain, "a").Output()
	if err != nil {
		t.Fatal(err)
	}
	old := w.submit(t, fmt.Sprintf(`{"platform":"android","source":"upload","build_command":%q,"artifact_paths":null}`, tests+"exit 1"))
	req, err := http.NewRequest("PUT", w.front.build+"/v1/builds/"+old+"/source", bytes.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+w.apiKey)
	req.Header.Set("X-Iogrid-Sha256", fmt.Sprintf("%x", sha256.Sum256(source)))
	resp, err := w.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("the source: %s", resp.Status)
	}
	before := t.TempDir()
	attached := w.tool(t, before, nil, "--attach", old)
	attached.exits(t, 1)
	if v := w.build(t, old); v.Status != "failed" || v.Failure != "command" || len(v.Artifacts)+len(v.OnFailure) != 0 || v.ResultsNote != "" {
		t.Errorf("an order of v0.1.5-cli: %+v", v)
	}
	if strings.Contains(attached.log.String(), "TEST-Shop.xml") {
		t.Errorf("an order of v0.1.5-cli has files in its log: %q", &attached.log)
	}
	if _, err := os.Stat(filepath.Join(before, onFailure)); !os.IsNotExist(err) {
		t.Errorf("an order of v0.1.5-cli brought files: %v", err)
	}

	green := w.tool(t, p.dir, nil, "--platform", "android", "--signed-by", by, "--command", builds)
	green.exits(t, 0)
	green.says(t, "platform      Android\n")
	app := filepath.Join(p.dir, "iogrid-results", "app-debug.apk")
	if came, made := sum(t, app), sum(t, filepath.Join(p.dir, "unsigned.apk")); came != made {
		t.Errorf("the app came back with the sum %s, it had %s", came, made)
	}
	verify := func(want int, says string, args ...string) {
		t.Helper()
		got := w.tool(t, p.dir, []string{"IOGRID_API_KEY=", "IOGRID_BUILD_URL=http://127.0.0.1:1"}, append([]string{"verify", "--signed-by", by}, args...)...)
		got.exits(t, want)
		got.says(t, says)
	}
	verify(0, "platform      Android\n", "--build", green.id(t))
	verify(0, "as files of a failed build", "--failed", "--build", red.id(t))
	verify(123, "these are no results", "iogrid-results-on-failure")
	// The customer signs his app himself, and then it is another file than the Mac has built.
	write(t, p.dir, "iogrid-results/app-debug.apk", "signed by the customer")
	verify(123, "app-debug.apk")
}

// A maker's Android app in the browser of a stranger.
func androidDemo(t *testing.T, w *world) {
	m := w.androidMac(t, 1)
	m.trust(t)
	m.start(t)
	p, builds := w.newApp(t)
	p.tool = w.tool(t, p.dir, nil, "--platform", "android", "--command", builds)
	p.exits(t, 0)
	shows(t, w, m, p.tool.id(t), "android")
	calls, err := os.ReadFile(filepath.Join(m.dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	// The app is small, and so is the machine for its demo.
	if !strings.Contains(string(calls), " --memory 4096 ") {
		t.Errorf("no machine of 4096 MiB: %s", calls)
	}
}
