//go:build integration

package builds

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func sum(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestBuilds(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		name string
		test func(*testing.T, *world)
	}{
		{"PrivateProject", privateProject},
		{"FailedCommand", failedCommand},
		{"OldProgramOnTheMac", oldProgram},
		{"RestartOfTheServices", restart},
		{"QueueAndCancel", queueAndCancel},
		{"MacThatCannotGivesItBack", givenBack},
		{"GitHubAction", action},
		{"LargeFiles", largeFiles},
	} {
		t.Run(c.name, func(t *testing.T) { c.test(t, w) })
	}
	if t.Failed() {
		for _, s := range []*service{w.providers, w.workloads, w.gateway} {
			out := s.out.String()
			t.Logf("--- %s\n%s", s.name, out[max(0, len(out)-20_000):])
		}
	}
}

// The goal of all this: private code and secrets go in, the finished app comes
// back, and nobody but a trusted Mac sees them.
func privateProject(t *testing.T, w *world) {
	secret, setting := "s3cr3t-"+random(), "a setting: 'quoted' \"$HOME\""
	dir := t.TempDir()
	write(t, dir, ".gitignore", "/junk/\n")
	write(t, dir, "junk/big", "not sent")
	write(t, dir, "App/main.swift", "private code")
	command := `test ! -e junk
echo "password: $PASSWORD"
test "$SETTING" = "` + strings.NewReplacer(`"`, `\"`, `$`, `\$`).Replace(setting) + `"
mkdir -p build/ipa
(cat App/main.swift; echo; echo -n "$PASSWORD" | sha256sum) > build/ipa/App.ipa
echo not returned > build/other.txt`

	stranger := w.pair(t, "stranger")
	stranger.start(t)
	r := w.tool(t, dir, []string{"PASSWORD=" + secret, "SETTING=" + setting},
		"--command", command, "--env", "SETTING", "--secret", "PASSWORD", "--timeout", "5m")
	id := r.id(t)
	r.says(t, "no trusted Mac is connected; private code and secrets go to trusted Macs only")
	if v := w.build(t, id); v.Status != "queued" || v.QueuePosition != 1 {
		t.Fatalf("build = %+v", v)
	}

	// From when it is trusted, a Mac gets the build.
	m := w.pair(t, "ours")
	m.start(t)
	time.Sleep(time.Second)
	if n := len(m.got()) + len(stranger.got()); n != 0 {
		t.Fatalf("%d Macs that are not trusted got the build", n)
	}
	w.trust(t, m, true)
	r.exits(t, 0)
	if log := r.log.String(); !strings.Contains(log, "password: ***\n") || strings.Contains(log, secret) {
		t.Fatalf("log = %q", log)
	}
	got, err := os.ReadFile(filepath.Join(dir, "iogrid-results", "App.ipa"))
	digest := sha256.Sum256([]byte(secret))
	if err != nil || string(got) != "private code\n"+hex.EncodeToString(digest[:])+"  -\n" {
		t.Fatalf("result = %q, %v", got, err)
	}
	if files, _ := os.ReadDir(filepath.Join(dir, "iogrid-results")); len(files) != 1 {
		t.Fatalf("results: %v", files)
	}
	a := m.got()[0]
	if a.Protocol != 2 || a.Source != "upload" || a.TimeoutSecs != 300 || a.XcodeVersion == "" || a.XcodeVersion == "latest" || a.TartImage == "" ||
		strings.Contains(a.raw, w.serviceToken) {
		t.Fatalf("assignment = %s", strings.ReplaceAll(a.raw, secret, "***"))
	}

	// The secret is nowhere any more, and the source is deleted.
	for _, s := range []*service{w.providers, w.workloads, w.gateway} {
		if strings.Contains(s.out.String(), secret) {
			t.Errorf("%s printed the secret", s.name)
		}
		rows, err := s.db.Query(context.Background(),
			`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
		if err != nil {
			t.Fatal(err)
		}
		var tables []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			tables = append(tables, name)
		}
		for _, table := range tables {
			var n int
			if err := s.db.QueryRow(context.Background(), `SELECT count(*) FROM "`+table+`" x
				WHERE x::text LIKE '%' || $1 || '%' OR x::text LIKE '%' || encode(convert_to($1, 'UTF8'), 'hex') || '%'`, secret).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%s: the secret is in %d rows of %s", s.name, n, table)
			}
		}
	}
	if code, body := call(t, "GET", m.base+"/"+a.AttemptID+"/source", m.cred, ""); code != 409 {
		t.Errorf("the source after the end: %d %s", code, body)
	}
	w.trust(t, m, false)
}

func failedCommand(t *testing.T, w *world) {
	m := w.pair(t, "ours")
	w.trust(t, m, true)
	m.start(t)
	dir := t.TempDir()
	write(t, dir, "a", "x")
	r := w.tool(t, dir, nil, "--command", "echo out of luck\nexit 65", "--result", "nothing/*")
	r.exits(t, 65)
	if !strings.Contains(r.log.String(), "out of luck") {
		t.Fatalf("log = %q", &r.log)
	}
	// The log is still there, and so is the exit code.
	again := w.tool(t, dir, nil, "--attach", r.id(t))
	again.exits(t, 65)
	if again.log.String() != r.log.String() {
		t.Fatalf("the second time the log is %q", &again.log)
	}
	w.trust(t, m, false)
}

// A Mac whose program does not know the new fields gets what it got before, and no
// build that needs more.
func oldProgram(t *testing.T, w *world) {
	m := w.pair(t, "old")
	w.trust(t, m, true)
	m.query = ""
	newer := w.submit(t, `{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"make","env_vars":{"A":"b"}}`)
	plain := w.submit(t, `{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"make"}`)
	eventually(t, "the reason why it waits", func() bool {
		_, _, _ = m.poll(context.Background())
		return strings.Contains(w.build(t, newer).WaitingReason, "too old for this build")
	})
	jobs, _, err := m.poll(context.Background())
	if err != nil || len(jobs) != 1 || jobs[0].RepoURL != "https://example.com/app.git" || jobs[0].GitRef != "main" || jobs[0].BuildCommand != "make" {
		t.Fatalf("assignments = %+v, %v", jobs, err)
	}
	for _, field := range []string{"protocol", "secrets", "artifact_paths", "source", "env"} {
		if strings.Contains(jobs[0].raw, `"`+field+`"`) {
			t.Errorf("an old program gets %q: %s", field, jobs[0].raw)
		}
	}
	if code, err := m.post(context.Background(), jobs[0], "status", report{Status: "running"}); err != nil {
		t.Fatal(code, err)
	}
	if code, err := m.post(context.Background(), jobs[0], "status", report{Status: "succeeded"}); err != nil {
		t.Fatal(code, err)
	}
	if v := w.build(t, plain); v.Status != "succeeded" {
		t.Fatalf("build = %+v", v)
	}
	if code, body := call(t, "DELETE", w.gateway.url()+"/v1/builds/"+newer, w.apiKey, ""); code != 202 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	w.trust(t, m, false)
}

// Every service is killed and comes back while a build runs. The customer, the Mac
// and the log do not lose anything.
func restart(t *testing.T, w *world) {
	m := w.pair(t, "ours")
	w.trust(t, m, true)
	m.start(t)
	dir := t.TempDir()
	write(t, dir, "a", "x")
	r := w.tool(t, dir, nil, "--command", `mkdir build; for i in $(seq 40); do echo "line $i"; sleep 0.2; done; echo app > build/App.ipa`)
	eventually(t, "the first line", func() bool { return strings.Contains(r.log.String(), "line 1\n") })
	w.gateway.kill()
	time.Sleep(500 * time.Millisecond)
	w.gateway.start(t, w.bin)
	w.workloads.kill()
	w.workloads.start(t, w.bin)
	w.providers.kill()
	w.providers.start(t, w.bin)
	r.exits(t, 0)
	var want strings.Builder
	for i := range 40 {
		fmt.Fprintf(&want, "line %d\n", i+1)
	}
	// A line is there twice if a service was killed between storing it and saying so.
	if got := slices.Compact(strings.SplitAfter(r.log.String(), "\n")); strings.Join(got, "") != want.String() {
		t.Fatalf("log = %q\ntool:\n%s", &r.log, &r.say)
	}
	if n := len(m.got()); n != 1 {
		t.Fatalf("the build ran %d times", n)
	}
	w.trust(t, m, false)
}

func queueAndCancel(t *testing.T, w *world) {
	m := w.pair(t, "ours")
	w.trust(t, m, true)
	m.start(t)
	dir := t.TempDir()
	write(t, dir, "a", "x")
	first := w.tool(t, dir, nil, "--command", "echo begun; exec sleep 60", "--no-results")
	eventually(t, "the first build", func() bool { return strings.Contains(first.log.String(), "begun") })
	second := w.tool(t, dir, nil, "--command", "echo done", "--no-results")
	second.says(t, "waiting: it waits for a free Mac (place 1 in the queue)")
	third := w.submit(t, `{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"make"}`)
	if v := w.build(t, third); v.Status != "queued" || v.QueuePosition != 2 {
		t.Fatalf("third build = %+v", v)
	}
	if code, body := call(t, "DELETE", w.gateway.url()+"/v1/builds/"+third, w.apiKey, ""); code != 202 {
		t.Fatalf("cancel: %d %s", code, body)
	}

	// Ctrl-C ends the build on the Mac too, which then takes the next one.
	id := first.id(t)
	if err := first.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	first.exits(t, 130)
	if v := w.build(t, id); v.Status != "cancelled" && !strings.HasPrefix(v.StatusNote, "cancel requested") {
		t.Fatalf("first build = %+v", v)
	}
	if jobs, active, err := m.poll(context.Background()); err != nil || strings.Contains(fmt.Sprint(active), m.got()[0].AttemptID) {
		t.Fatalf("the Mac still has the cancelled build: %v %v %v", jobs, active, err)
	}
	eventually(t, "the end of the cancelled builds", func() bool {
		return w.build(t, id).Status == "cancelled" && w.build(t, third).Status == "cancelled"
	})
	second.exits(t, 0)
	w.trust(t, m, false)
}

func givenBack(t *testing.T, w *world) {
	broken, healthy := w.pair(t, "broken"), w.pair(t, "healthy")
	broken.before = func(*assignment) error { return errors.New("the VM did not start") }
	w.trust(t, broken, true)
	broken.start(t)
	dir := t.TempDir()
	write(t, dir, "a", "x")
	r := w.tool(t, dir, nil, "--command", "mkdir build; echo app > build/App.ipa")
	eventually(t, "the first Mac", func() bool { return len(broken.got()) == 1 && w.build(t, r.id(t)).Status == "queued" })
	w.trust(t, healthy, true)
	healthy.start(t)
	r.exits(t, 0)
	if len(broken.got()) != 1 || len(healthy.got()) != 1 {
		t.Fatalf("%d and %d attempts", len(broken.got()), len(healthy.got()))
	}
	w.trust(t, broken, false)
	w.trust(t, healthy, false)
}

// The action fetches the tool from a release, checks it, and runs the build with
// what the workflow gave it.
func action(t *testing.T, w *world) {
	m := w.pair(t, "ours")
	w.trust(t, m, true)
	m.start(t)
	release := httptest.NewServer(http.StripPrefix("/v9.9.9", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/iogrid-linux-amd64" {
			t.Errorf("the action asks for %s", r.URL.Path)
		}
		http.ServeFile(rw, r, filepath.Join(w.bin, "iogrid"))
	})))
	defer release.Close()
	script, err := filepath.Abs("../../../.github/actions/ios-build/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir, good := t.TempDir(), sum(t, filepath.Join(w.bin, "iogrid"))
	write(t, dir, "app/a", "x")
	env := []string{
		"RUNNER_TEMP=" + t.TempDir(), "RELEASES_URL=" + release.URL, "TOOL_VERSION=v9.9.9",
		"IOGRID_BUILD_COMMAND=mkdir out\nprintf '%s %s' \"$A\" \"$B\" > out/App.ipa\necho \"$B\"", "IOGRID_BUILD_RESULTS=out/*.ipa\n",
		"IOGRID_BUILD_ENV=A=one two\n", "IOGRID_BUILD_SECRETS=B=" + strings.Repeat("x", 20) + "\n",
		"PROJECT_DIR=app", "OUTPUT_DIR=results", "TIMEOUT=10m",
	}
	bad := w.program(t, dir, append(env, "TOOL_SHA256="+strings.Repeat("0", 64)), "bash", script)
	bad.exits(t, 125)
	if len(m.got()) != 0 || !strings.Contains(bad.log.String()+bad.say.String(), "checksum") {
		t.Fatalf("with a wrong checksum: %s %s", &bad.log, &bad.say)
	}
	r := w.program(t, dir, append(env, "TOOL_SHA256="+good), "bash", script)
	r.exits(t, 0)
	got, err := os.ReadFile(filepath.Join(dir, "results", "App.ipa"))
	if err != nil || string(got) != "one two "+strings.Repeat("x", 20) {
		t.Fatalf("result = %q, %v", got, err)
	}
	if !strings.Contains(r.log.String(), "***\n") {
		t.Fatalf("log = %q", &r.log)
	}
	w.trust(t, m, false)
}

// Files of the size that real projects have go through the services without being
// held in their memory. LOAD_SOURCE_MB and LOAD_RESULT_MB set the sizes.
func largeFiles(t *testing.T, w *world) {
	size := func(name string, def int) int {
		if v := os.Getenv(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		return def
	}
	source, result := size("LOAD_SOURCE_MB", 200), size("LOAD_RESULT_MB", 100)
	m := w.pair(t, "ours")
	w.trust(t, m, true)
	m.start(t)
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "assets.bin")) // random, so it does not get smaller
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(f, rand.Reader, int64(source)<<20); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	r := w.tool(t, dir, nil, "--command", fmt.Sprintf("sha256sum assets.bin; mkdir build; head -c %d assets.bin > build/App.ipa; sha256sum build/App.ipa", result<<20))
	// Others use the service meanwhile.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(500 * time.Millisecond):
				if code, body := call(t, "GET", w.gateway.url()+"/v1/builds", w.apiKey, ""); code != 200 {
					t.Errorf("list: %d %s", code, body)
				}
			}
		}
	}()
	r.exits(t, 0)
	close(stop)
	wg.Wait()
	log := r.log.String()
	if !strings.Contains(log, sum(t, filepath.Join(dir, "assets.bin"))+"  assets.bin") ||
		!strings.Contains(log, sum(t, filepath.Join(dir, "iogrid-results", "App.ipa"))+"  build/App.ipa") {
		t.Fatalf("a file changed on its way:\n%s", log)
	}
	t.Logf("%d MB source and %d MB result in %s", source, result, time.Since(began).Round(time.Second))
	for _, s := range []*service{w.gateway, w.workloads} {
		mb := s.peak(t)
		t.Logf("%s: at most %d MB of memory", s.name, mb)
		if mb > 400 { // the limit in infra/k8s is 512Mi
			t.Errorf("%s took %d MB of memory", s.name, mb)
		}
	}
	w.trust(t, m, false)
}
