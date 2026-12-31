//go:build integration

package builds

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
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

// parts are the cases of TestBuilds. Each part has services of its own and takes eight to twelve minutes,
// and .github/workflows/ios-builds-ci.yml runs all of them at once.
var parts = [][]struct {
	name string
	test func(*testing.T, *world)
}{
	{
		// These two first, because a Mac counts as connected for a minute after its end.
		{"OldProgramOnTheMac", oldProgram},
		{"PrivateProjects", privateProjects},
		{"MacSwitchedOff", macSwitchedOff},
		{"QueueAndCancel", queueAndCancel},
		{"MacThatCannotGivesItBack", givenBack},
		{"FailedCommand", failedCommand},
		{"BuildsAloneOnBothSides", buildsAloneOnBothSides},
		{"OrderedTwice", orderedTwice},
		{"CustomerGone", customerGone},
		{"SignedResults", signedResults},
		{"GitHubAction", action},
		{"StoppedInTheMiddleOfAFile", stoppedInTheMiddle},
		{"PhoneOnOwnMac", phoneOnOwnMac},
		{"PhoneEarnsWhileItRuns", phoneEarns},
	},
	{
		{"DemoInTheBrowser", demo},
		{"AndroidApp", androidApp},
		{"AndroidTestsThatFail", androidTestsFail},
		{"AndroidDemoInTheBrowser", androidDemo},
		{"PhoneKeepsItsData", phoneKeepsItsData},
		{"PhoneWithSeveralApps", phoneWithSeveralApps},
		{"PhoneOfAProgram", phoneOfAProgram},
	},
	{
		{"NoCredit", noCredit}, // before anybody gives the foreign workspace credit
		{"LargeFiles", largeFiles},
		{"BillingAway", billingAway},
		{"HandedOutWithoutBilling", handedOut},
		{"OwnMac", ownMac},
		{"OwnerRemovesHisMacDuringAPhone", ownerRemovesDuringPhone},
		{"OwnerRemovesHisMacDuringABuild", ownerRemovesDuringBuild},
		{"NewVersion", newVersion},
		{"VersionThatMust", versionThatMust},
		{"PhoneUsesUpItsCredit", phoneUsesUp},
	},
	{
		{"PhoneWhileBillingIsAway", phoneWhileBillingIsAway},
		{"Programs", programs},
		{"ProgramThatNobodyCanRun", programNobodyCanRun},
		{"ProgramAllTheWay", wholeWay},
		{"AIAllTheWay", wholeWayAI},
		{"ProgramsOfAnAccountThatGoes", programsOfAnAccountThatGoes}, // the last: the foreign workspace is closed then
	},
}

func TestBuilds(t *testing.T) {
	for i, cases := range parts {
		t.Run(strconv.Itoa(i+1), func(t *testing.T) {
			w := newWorld(t)
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) { c.test(t, w) })
			}
			t.Run("Books", func(t *testing.T) { books(t, w) })
			w.end(t)
		})
	}
}

// TestParts fails for a case that is in no part, and for a part that nobody runs: without it both
// would be green.
func TestParts(t *testing.T) {
	in := map[string]int{"books": 1} // in each part
	var want []int
	for i, cases := range parts {
		want = append(want, i+1)
		for _, c := range cases {
			name := runtime.FuncForPC(reflect.ValueOf(c.test).Pointer()).Name()
			in[name[strings.LastIndex(name, ".")+1:]]++
		}
	}
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range regexp.MustCompile(`(?m)^func (\w+)\(t \*testing\.T, w \*world\) {$`).FindAllSubmatch(source, -1) {
			if n := in[string(f[1])]; n != 1 {
				t.Errorf("%s: %s is in %d parts, want one", file, f[1], n)
			}
		}
	}

	var workflow struct {
		Jobs map[string]struct {
			Strategy struct{ Matrix struct{ Part []int } }
		}
	}
	source, err := os.ReadFile("../../../.github/workflows/ios-builds-ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	if got := workflow.Jobs["whole-way"].Strategy.Matrix.Part; !slices.Equal(got, want) {
		t.Errorf("ios-builds-ci.yml runs the parts %v, and there are %v", got, want)
	}
}

// end looks at what the cases of a part left behind, and shows what the services wrote if one failed.
func (w *world) end(t *testing.T) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, call := range w.lost {
		// What else a Mac asks for is not started here.
		if strings.Contains(call, "assigned-workloads") || strings.Contains(call, "build.iogrid.org") {
			t.Errorf("the public edge has no way for %s", call)
		}
	}
	if t.Failed() {
		for _, s := range append(w.services(), w.pages, w.lines) {
			out := s.out.String()
			t.Logf("--- %s\n%s", s.name, out[max(0, len(out)-20_000):])
		}
	}
}

// waits is the part of a build command that ends when the test says so. It also ends
// when the virtual machine is deleted: in the stand-in nobody else would end it after
// a power cut.
const waits = "echo begun\nuntil test -e go; do sleep 0.1; test -e \"$PWD\"; done\n"

// project is a private project whose build is running.
type project struct {
	dir, code, secret string
	id, vm, attempt   string
	*tool
}

// The goal of all this: private code and secrets go in, the finished app comes back,
// and nobody but a trusted Mac sees them. Two projects build at the same time on one
// Mac, and all services are restarted meanwhile.
func privateProjects(t *testing.T, w *world) {
	stranger, ours := w.mac(t, 2), w.mac(t, 2)
	stranger.start(t)
	ours.start(t)
	setting := "a setting: 'quoted' \"$HOME\""
	var projects []*project
	for i := range 2 {
		p := &project{dir: t.TempDir(), code: "private code " + random(), secret: "s3cr3t-" + random()}
		write(t, p.dir, ".gitignore", "/junk/\n")
		write(t, p.dir, "junk/big", "not sent")
		write(t, p.dir, "App/main.swift", p.code)
		p.tool = w.tool(t, p.dir, []string{"PASSWORD=" + p.secret, "SETTING=" + setting},
			"--env", "SETTING", "--secret", "PASSWORD", "--timeout", "5m", "--command", `test ! -e junk
echo "password: $PASSWORD"
test "$SETTING" = "`+strings.NewReplacer(`"`, `\"`, `$`, `\$`).Replace(setting)+`"
`+waits+`for i in 1 2 3; do echo "line $i"; done
mkdir -p build/ipa Payload
(cat App/main.swift; echo; echo -n "$PASSWORD" | sha256sum) > Payload/App
python3 -m zipfile -c build/ipa/App.ipa Payload
sha256sum build/ipa/App.ipa
echo not returned > build/other.txt`)
		p.id = p.tool.id(t)
		p.says(t, "no trusted Mac is connected; private code and secrets go to trusted Macs only")
		if v := w.build(t, p.id); v.Status != "queued" || v.QueuePosition != i+1 {
			t.Fatalf("build %d = %+v", i+1, v)
		}
		projects = append(projects, p)
	}
	if n := ours.begun(t) + stranger.begun(t); n != 0 {
		t.Fatalf("%d builds begun on Macs that are not trusted", n)
	}

	// From when it is trusted, a Mac gets the builds, and both run at once.
	ours.trust(t)
	for _, p := range projects {
		p.vm, p.attempt = ours.vm(t, "App/main.swift", p.code)
		eventually(t, "the log", func() bool { return strings.Contains(p.log.String(), "begun\n") })
	}
	if vms := ours.vms(t); len(vms) != 2 {
		t.Fatalf("virtual machines: %v", vms)
	}
	for _, p := range projects {
		foreignKey(t, w, p)
		foreignMac(t, ours, stranger, p)
		if t.Failed() {
			t.FailNow() // others could change the build, so what follows says nothing
		}
		// A Mac that does not mask is not the last one to look.
		raw, err := json.Marshal(map[string]any{"stream": "stdout", "lines": []string{"unmasked: " + p.secret}})
		if err != nil {
			t.Fatal(err)
		}
		if code, body := ours.call(t, "POST", "/"+p.attempt+"/logs", string(raw)); code != 202 {
			t.Fatalf("log: %d %s", code, body)
		}
	}

	// The first build ends while no service is there, the second one after it.
	for _, s := range w.services() {
		s.kill()
	}
	write(t, projects[0].vm, "go", "")
	time.Sleep(3 * time.Second)
	for _, s := range w.services() {
		s.start(t, w.bin)
	}
	for _, p := range projects {
		write(t, p.vm, "go", "")
		p.exits(t, 0)

		result := filepath.Join(p.dir, "iogrid-results", "App.ipa")
		digest := sum(t, result)
		// What the Mac says itself does not count.
		lines := slices.DeleteFunc(strings.SplitAfter(p.log.String(), "\n"), func(l string) bool { return itsLines.MatchString(l) })
		// A line is there twice if a service was killed between storing it and saying so.
		lines = slices.Compact(lines)
		want := "password: ***\nbegun\nunmasked: ***\nline 1\nline 2\nline 3\n" + digest + "  build/ipa/App.ipa\n"
		if got := strings.Join(lines, ""); got != want {
			t.Errorf("log = %q, want %q", strings.ReplaceAll(got, p.secret, "THE SECRET"), want)
		}
		password := sha256.Sum256([]byte(p.secret))
		if got := inZip(t, result, "Payload/App"); got != p.code+"\n"+hex.EncodeToString(password[:])+"  -\n" {
			t.Errorf("result = %q", got)
		}
		want2 := artifact{Name: "App.ipa", SHA256: digest, BuildID: p.id, ProviderID: ours.id, AttemptID: p.attempt}
		if v := w.build(t, p.id); v.Status != "succeeded" || len(v.Artifacts) != 1 || v.Artifacts[0] != want2 {
			t.Errorf("build = %+v, want the result %+v", v, want2)
		}
		if files, _ := os.ReadDir(filepath.Dir(result)); len(files) != 2 { // and .gitignore
			t.Errorf("results: %v", files)
		}
		w.paid(t, p.id, ours)
		if code, body := ours.call(t, "GET", "/"+p.attempt+"/source", ""); code != 409 {
			t.Errorf("the source after the end: %d %s", code, body)
		}
	}
	if n := ours.begun(t); n != 2 {
		t.Errorf("two builds ran in %d virtual machines", n)
	}
	// Nobody has started the program again since the services were. Its next build comes with
	// the poll, whatever became of its stream to workloads-svc.
	next := w.tool(t, projects[0].dir, nil, "--no-results", "--command", "test -s App/main.swift; echo the next build")
	next.exits(t, 0)
	if n := ours.begun(t); n != 3 || !strings.Contains(next.log.String(), "the next build\n") {
		t.Errorf("the build after the restart: %d virtual machines, log %q", n, &next.log)
	}
	if n := stranger.begun(t); n != 0 {
		t.Errorf("a Mac that is not trusted began %d builds", n)
	}
	for _, p := range projects {
		ours.nothingLeft(t, p.code, p.secret)
		stranger.nothingLeft(t, p.code, p.secret)
		for _, s := range w.services() {
			s.nothingLeft(t, p.code, p.secret)
		}
	}
}

// foreignKey tries what the public interface has with the API key of somebody else.
func foreignKey(t *testing.T, w *world, p *project) {
	t.Helper()
	for _, c := range []struct{ method, path string }{
		{"GET", ""}, {"GET", "/logs"}, {"GET", "/source"}, {"PUT", "/source"}, {"GET", "/artifacts/App.ipa"}, {"DELETE", ""},
	} {
		if code, body := w.ask(t, w.foreignKey, c.method, "/"+p.id+c.path, ""); code != 404 && code != 405 || strings.Contains(body, p.id) {
			t.Errorf("%s %s with a foreign API key: %d %s", c.method, c.path, code, body)
		}
		if code, body := w.ask(t, random(), c.method, "/"+p.id+c.path, ""); code != 401 && code != 405 {
			t.Errorf("%s %s with an unknown API key: %d %s", c.method, c.path, code, body)
		}
	}
	if code, body := w.ask(t, w.foreignKey, "GET", "", ""); code != 200 || strings.Contains(body, p.id) {
		t.Errorf("the list with a foreign API key: %d %s", code, body)
	}
	if code, body := w.ask(t, w.apiKey, "GET", "", ""); code != 200 || !strings.Contains(body, p.id) {
		t.Errorf("the list: %d %s", code, body)
	}
}

// foreignMac tries what a Mac may do with the credential of another one.
func foreignMac(t *testing.T, ours, stranger *mac, p *project) {
	t.Helper()
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/source", ""}, {"PUT", "/artifacts/App.ipa", "wrong"},
		{"POST", "/logs", `{"stream":"stdout","text":"wrong"}`}, {"POST", "/status", `{"status":"failed"}`},
	} {
		if code, body := stranger.call(t, c.method, "/"+p.attempt+c.path, c.body); code != 403 {
			t.Errorf("%s %s of another Mac: %d %s", c.method, c.path, code, body)
		}
		address := ours.w.api + "/v1/providers/" + ours.id + "/assigned-workloads/" + p.attempt + c.path
		if code, body := call(t, ours.w.client, c.method, address, stranger.cred, c.body); code != 401 && code != 403 {
			t.Errorf("%s %s in the name of another Mac: %d %s", c.method, c.path, code, body)
		}
	}
}

// nothingLeft checks that none of the texts is in the database of s or in what it
// printed.
func (s *service) nothingLeft(t *testing.T, texts ...string) {
	t.Helper()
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
	for i, text := range texts {
		if strings.Contains(s.out.String(), text) {
			t.Errorf("%s printed text %d", s.name, i)
		}
		for _, table := range tables {
			var n int
			if err := s.db.QueryRow(context.Background(), `SELECT count(*) FROM "`+table+`" x
				WHERE x::text LIKE '%' || $1 || '%' OR x::text LIKE '%' || encode(convert_to($1, 'UTF8'), 'hex') || '%'`, text).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%s: text %d is in %d rows of %s", s.name, i, n, table)
			}
		}
	}
}

// A Mac loses its power in the middle of a build. When it is back it deletes the
// virtual machine and gives the build back, and another Mac builds it.
func macSwitchedOff(t *testing.T, w *world) {
	first, second := w.mac(t, 1), w.mac(t, 1)
	first.trust(t)
	first.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	r := w.tool(t, dir, nil, "--command", waits+"mkdir build; python3 -m zipfile -c build/App.ipa a")
	_, lost := first.vm(t, "a", code)
	eventually(t, "the log", func() bool { return strings.Contains(r.log.String(), "begun\n") })
	first.switchOff()
	if vms := first.vms(t); len(vms) != 1 {
		t.Fatalf("after the power cut: %v", vms)
	}

	second.trust(t)
	second.start(t)
	first.start(t)
	vm, attempt := second.vm(t, "a", code)
	if attempt == lost {
		t.Error("the second Mac has the attempt of the first one")
	}
	first.nothingLeft(t, code)
	write(t, vm, "go", "")
	r.exits(t, 0)
	if got := inZip(t, filepath.Join(dir, "iogrid-results", "App.ipa"), "a"); got != code {
		t.Errorf("result = %q", got)
	}
	if a, b := first.begun(t), second.begun(t); a != 1 || b != 1 {
		t.Errorf("the build began %d times on the first Mac and %d times on the second", a, b)
	}
	w.paid(t, r.id(t), second)
	second.nothingLeft(t, code)
}

func queueAndCancel(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	first := w.tool(t, dir, nil, "--command", waits, "--no-results")
	vm, _ := m.vm(t, "a", code)
	eventually(t, "the log", func() bool { return strings.Contains(first.log.String(), "begun\n") })
	second := w.tool(t, dir, nil, "--command", "echo done", "--no-results")
	second.says(t, "waiting: it waits for a free Mac (place 1 in the queue)")
	third := w.submit(t, `{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"make"}`)
	if v := w.build(t, third); v.Status != "queued" || v.QueuePosition != 2 {
		t.Fatalf("third build = %+v", v)
	}
	if code, body := w.ask(t, w.apiKey, "DELETE", "/"+third, ""); code != 202 {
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
	eventually(t, "the end of the cancelled builds", func() bool {
		return w.build(t, id).Status == "cancelled" && w.build(t, third).Status == "cancelled"
	})
	second.exits(t, 0)
	if _, err := os.Stat(vm); !os.IsNotExist(err) {
		t.Errorf("the virtual machine of the cancelled build is still there: %v", err)
	}
	if n := m.begun(t); n != 2 {
		t.Errorf("%d builds began, want 2", n)
	}
	w.paid(t, id, m) // up to its end
	w.free(t, third)
	m.nothingLeft(t, code)
}

// A Mac on which no virtual machine starts ends none of the builds that wait. Either it takes one and gives it back, or it
// sees by itself that nothing starts, when it looks into its new image, and takes none.
func givenBack(t *testing.T, w *world) {
	broken, healthy := w.mac(t, 1), w.mac(t, 1)
	write(t, broken.dir, "fail-run", "the disk is broken")
	broken.trust(t)
	broken.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	var builds []*tool
	for range 3 {
		r := w.tool(t, dir, nil, "--command", "mkdir build; python3 -m zipfile -c build/App.ipa a")
		r.id(t)
		builds = append(builds, r)
	}
	eventually(t, "the first Mac to give the build back, or to say that it cannot build", func() bool {
		return (broken.begun(t) > 0 || strings.Contains(broken.out.String(), "cannot build: nobody could look into the image")) &&
			w.build(t, builds[0].id(t)).Status == "queued"
	})
	// Long enough for the others, if it still asked for builds: it polls every 10 s.
	time.Sleep(25 * time.Second)
	for i, r := range builds {
		if v := w.build(t, r.id(t)); v.Status != "queued" {
			t.Errorf("build %d = %+v", i+1, v)
		}
	}
	if n := broken.begun(t); n > 1 {
		t.Errorf("%d virtual machines on the broken Mac, want one at most", n)
	}
	healthy.trust(t)
	healthy.start(t)
	for _, r := range builds {
		r.exits(t, 0)
		w.paid(t, r.id(t), healthy)
	}
	if n := healthy.begun(t); n != len(builds) {
		t.Errorf("%d builds ran in %d virtual machines", len(builds), n)
	}
	broken.nothingLeft(t, code)
	healthy.nothingLeft(t, code)
}

// A command that fails: its exit code, its log and the files for that case come back, signed
// as what they are, and nothing of it can be taken for a result. The Mac may do builds and nothing else.
func failedCommand(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.onlyBuilds(t)
	m.trust(t)
	// What is in this folder comes into each new VM: an Xcode that is selected, with a simulator.
	write(t, m.dir, "Xcode.app/Contents/version.plist", "CFBundleShortVersionString=26.5\nProductBuildVersion=17F42\n")
	write(t, m.dir, "Xcode.app/Contents/Developer/empty", "")
	write(t, m.dir, "faults/selected", filepath.Join(m.dir, "Xcode.app/Contents/Developer"))
	write(t, m.dir, "faults/runtime", "")
	m.start(t)
	dir := t.TempDir()
	write(t, dir, "a", "x")
	by := m.publicKey(t)
	r := w.tool(t, dir, nil, "--signed-by", by, "--result", "build/*", "--result-on-failure", "build/*",
		"--result-on-failure", "nothing/*", "--command", `echo out of luck
mkdir build; echo why > build/run.log; python3 -m zipfile -c build/App.ipa a
exit 65`)
	r.exits(t, 65)
	if !strings.Contains(r.log.String(), "out of luck") || !strings.Contains(r.log.String(), `no file matches "nothing/*" of artifact_paths_on_failure`) {
		t.Fatalf("log = %q", &r.log)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "iogrid-results-on-failure", "run.log")); err != nil || string(got) != "why\n" {
		t.Errorf("the file of the failed build: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "iogrid-results", "App.ipa")); !os.IsNotExist(err) {
		t.Errorf("the app of a failed build is a result: %v", err)
	}
	v := w.build(t, r.id(t))
	if v.Status != "failed" || v.Failure != "command" || len(v.OnFailure) != 2 || len(v.Artifacts) != 0 || v.Statement == nil {
		t.Errorf("build = %+v", v)
	}
	r.says(t, ", as files of a failed build\n")
	r.says(t, `exit code 65, failure "command"`)
	other := w.tool(t, dir, nil, "--out", "other", "--result-on-failure", "build/*", "--command", "mkdir build; echo pretty > build/run.log; exit 65")
	other.exits(t, 65)
	verify := func(want int, says string, args ...string) {
		t.Helper()
		got := w.tool(t, dir, []string{"IOGRID_API_KEY=", "IOGRID_BUILD_URL=http://127.0.0.1:1"}, append([]string{"verify", "--signed-by", by}, args...)...)
		got.exits(t, want)
		got.says(t, says)
	}
	verify(0, "as files of a failed build", "--failed", "--build", r.id(t))
	verify(123, "these are no results", "iogrid-results-on-failure")
	verify(123, "another build", "--failed", "--build", other.id(t))
	// The service shows the files of another build that has failed, or calls them results.
	_, raw := w.ask(t, w.apiKey, "GET", "/"+other.id(t), "")
	var ofOther map[string]any
	if err := json.Unmarshal([]byte(raw), &ofOther); err != nil || ofOther["statement"] == nil {
		t.Fatalf("the other build: %s", raw)
	}
	for i, c := range []struct {
		lie  func(v map[string]any)
		want int
		says string
	}{
		{func(map[string]any) {}, 65, "as files of a failed build"},
		{func(v map[string]any) {
			v["statement"], v["artifacts_on_failure"] = ofOther["statement"], ofOther["artifacts_on_failure"]
		}, 65, "are not accepted, so none is fetched: the Mac has signed the files of another build"},
		{func(v map[string]any) { delete(v, "statement") }, 65, "nobody has signed these files"},
		{func(v map[string]any) {
			v["status"], v["exit_code"], v["artifacts"] = "succeeded", 0, v["artifacts_on_failure"]
			delete(v, "artifacts_on_failure")
		}, 123, "these are no results"},
	} {
		srv := httptest.NewServer(liar(t, w, r.id(t), c.lie, nil))
		folder := "seen-" + strconv.Itoa(i)
		got := w.tool(t, dir, []string{"IOGRID_BUILD_URL=" + srv.URL}, "--attach", r.id(t), "--signed-by", by, "--nonce", "none", "--out", folder)
		got.exits(t, c.want)
		srv.Close()
		got.says(t, c.says)
		if _, err := os.Stat(filepath.Join(dir, folder+"-on-failure", "run.log")); (err == nil) != (i == 0) {
			t.Errorf("%d: the file: %v", i, err)
		}
		if _, err := os.Stat(filepath.Join(dir, folder)); err == nil {
			t.Errorf("%d: there are results", i)
		}
	}
	if v.OnFailure[0].ProviderID != m.id || v.OnFailure[0].BuildID != r.id(t) {
		t.Errorf("its files = %+v", v.OnFailure)
	}
	if v.Measured.Xcode != "26.5" || v.Measured.MacOS == "" || v.Measured.Image == "" || len(v.Measured.SourceSHA256) != 64 || len(v.Measured.Simulators) == 0 {
		t.Errorf("made with %+v", v.Measured)
	}
	for _, c := range []struct {
		key, path string
		want      int
	}{
		{w.apiKey, "/artifacts-on-failure/App.ipa", 200},
		{w.apiKey, "/artifacts/App.ipa", 404},
		{w.foreignKey, "/artifacts-on-failure/App.ipa", 404},
		{"", "/artifacts-on-failure/App.ipa", 401},
	} {
		if code, body := w.ask(t, c.key, "GET", "/"+r.id(t)+c.path, ""); code != c.want {
			t.Errorf("GET %s: %d, want %d: %.100q", c.path, code, c.want, body)
		}
	}
	w.paid(t, r.id(t), m)
	// The log is still there, and so is the exit code.
	again := w.tool(t, dir, nil, "--attach", r.id(t))
	again.exits(t, 65)
	if again.log.String() != r.log.String() {
		t.Fatalf("the second time the log is %q", &again.log)
	}
	// What nobody can unpack does not come back either.
	bad := w.tool(t, dir, nil, "--command", "mkdir build; echo x > build/App.ipa")
	bad.exits(t, 1)
	if !strings.Contains(bad.say.String(), "package_not_an_app") || len(w.build(t, bad.id(t)).Artifacts) != 0 {
		t.Fatalf("an .ipa that is no archive: %s", &bad.say)
	}
}

// The answer to an order is lost, and the customer sends it again: at once, and when
// build-gateway has started anew. It is one build all the time.
func orderedTwice(t *testing.T, w *world) {
	key := random()
	order := func(command string) (code int, id, answer string) {
		t.Helper()
		return w.order(t, key, command)
	}
	code, first, answer := order("make")
	if code != 202 || first == "" {
		t.Fatalf("order: %d %s", code, answer)
	}
	if code, id, answer := order("make"); code != 202 || id != first {
		t.Errorf("again: %d %s", code, answer)
	}
	w.gateway.kill()
	w.gateway.start(t, w.bin)
	if code, id, answer := order("make"); code != 202 || id != first {
		t.Errorf("after a restart: %d %s", code, answer)
	}
	if code, _, answer := order("make all"); code != 422 || !strings.Contains(answer, `"idempotency_key_reused"`) {
		t.Errorf("another order with this key: %d %s", code, answer)
	}
	if code, body := w.ask(t, w.apiKey, "DELETE", "/"+first, ""); code != 202 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	w.free(t, first)
}

// order posts a build with an Idempotency-Key.
func (w *world) order(t *testing.T, key, command string) (code int, id, answer string) {
	t.Helper()
	req, err := http.NewRequest("POST", w.front.build+"/v1/builds",
		strings.NewReader(`{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"`+command+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+w.apiKey)
	req.Header.Set("Idempotency-Key", key)
	resp, err := w.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		BuildID string `json:"build_id"`
	}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out.BuildID, string(raw)
}

var itsLines = regexp.MustCompile(`^\d\d:\d\d:\d\d \[iogrid\] `)

// The machine of a customer is switched off while their build runs, so nobody cancels it.
// ioGrid does, and the Mac takes the next build. One that is ordered with --detach needs
// nobody.
func customerGone(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	left := w.tool(t, dir, nil, "--command", waits, "--no-results", "--result-on-failure", "a")
	vm, _ := m.vm(t, "a", code)
	eventually(t, "the log", func() bool { return strings.Contains(left.log.String(), "begun\n") })
	alone := w.tool(t, dir, nil, "--detach", "--command", "mkdir build; python3 -m zipfile -c build/App.ipa a")
	alone.exits(t, 0)
	if got := alone.log.String(); got != alone.id(t)+"\n" {
		t.Errorf("--detach prints %q", got)
	}
	_ = left.cmd.Process.Kill()
	// The test reads the database: a request for the state would be a sign.
	stored := func(id, change string) (secs int, status string) {
		t.Helper()
		if err := w.gateway.db.QueryRow(context.Background(), `UPDATE build_gateway_builds SET job = `+change+
			` WHERE id = $1 RETURNING coalesce((job->>'lease_secs')::int, 0), status`, id).Scan(&secs, &status); err != nil {
			t.Fatal(err)
		}
		return secs, status
	}
	if secs, _ := stored(left.id(t), "job"); secs != 300 {
		t.Errorf("a lease of %d s", secs)
	}
	if secs, _ := stored(alone.id(t), "job"); secs != 0 {
		t.Errorf("--detach: a lease of %d s", secs)
	}
	stored(left.id(t), "jsonb_set(job, '{lease_secs}', '10')") // or the test would take 8 minutes
	eventually(t, "the end of the build that was left", func() bool {
		// PostgreSQL refuses such an id. That is no sign of anybody.
		if code, body := w.ask(t, w.apiKey, "GET", "/%00", ""); code != 404 {
			t.Errorf("an id that cannot be: %d %s", code, body)
		}
		_, status := stored(left.id(t), "job")
		return status == "cancelled"
	})
	if v := w.build(t, left.id(t)); v.StatusNote != "no sign of its customer for 10s" {
		t.Errorf("build = %+v", v)
	}
	if v := w.build(t, left.id(t)); v.Failure != "cancelled" || len(v.OnFailure) != 0 ||
		v.ResultsNote != "no files come back for a build that was cancelled" {
		t.Errorf("build = %+v", v)
	}
	w.paid(t, left.id(t), m) // as one that the customer cancels
	again := w.tool(t, dir, nil, "--attach", alone.id(t))
	again.exits(t, 0)
	if got := inZip(t, filepath.Join(dir, "iogrid-results", "App.ipa"), "a"); got != code {
		t.Errorf("result = %q", got)
	}
	if _, err := os.Stat(vm); !os.IsNotExist(err) {
		t.Errorf("the virtual machine of the build that was left is still there: %v", err)
	}
	m.nothingLeft(t, code)
}

// A Mac whose program does not know ADR 0003 gets no build, and the customer reads why
// theirs waits. That program is not here any more, so the test asks itself.
func oldProgram(t *testing.T, w *world) {
	m := w.mac(t, 1)
	id := w.submit(t, `{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"make"}`)
	eventually(t, "the reason why it waits", func() bool {
		if code, raw := m.call(t, "GET", "", ""); code != 200 || !strings.Contains(raw, `"assignments":[]`) {
			t.Fatalf("poll: %d %s", code, raw)
		}
		return strings.Contains(w.build(t, id).WaitingReason, "is too old")
	})
	if code, body := w.ask(t, w.apiKey, "DELETE", "/"+id, ""); code != 202 {
		t.Fatalf("cancel: %d %s", code, body)
	}
}

// The action fetches the tool from a release, checks it, and runs the build with
// what the workflow gave it.
func action(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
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
	bin := t.TempDir()
	for _, name := range []string{"uname", "curl", "sha256sum", "git"} { // each says what it could read
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		more := ""
		if name == "git" { // which the tool starts, and it was started with the key
			more = "cat /proc/$PPID/environ; "
		}
		write(t, bin, name, "#!/bin/sh\n{ echo '"+name+":'; env; "+more+"} >> '"+bin+"/seen' 2>/dev/null\nexec '"+path+"' \"$@\"\n")
		if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, dir, "app/a", "x")
	// What an ordinary React Native project has in Git.
	write(t, dir, "app/android/app/debug.keystore", "public")
	write(t, dir, "app/.env.production", "API=https://api.example.com\n")
	env := []string{
		"PATH=" + bin + ":" + os.Getenv("PATH"), "RUNNER_TEMP=" + t.TempDir(), "RELEASES_URL=" + release.URL, "TOOL_VERSION=v9.9.9",
		"IOGRID_BUILD_COMMAND=mkdir out\nprintf '%s %s' \"$A\" \"$B\" > App\npython3 -m zipfile -c out/App.ipa App\necho \"$B\"", "IOGRID_BUILD_RESULTS=out/*.ipa\n",
		"IOGRID_BUILD_ENV=A=one two\n", "IOGRID_BUILD_SECRETS=B=" + strings.Repeat("x", 20) + "\n",
		"PLATFORM=ios", "PROJECT_DIR=app", "OUTPUT_DIR=results", "TIMEOUT=10m", "GITHUB_ACTIONS=true", "SIGNED_BY=" + m.publicKey(t),
	}
	bad := w.program(t, dir, append(env, "TOOL_SHA256="+strings.Repeat("0", 64)), "bash", script)
	bad.exits(t, 125)
	if m.begun(t) != 0 || !strings.Contains(bad.log.String()+bad.say.String(), "checksum") {
		t.Fatalf("with a wrong checksum: %s %s", &bad.log, &bad.say)
	}
	env = append(env, "TOOL_SHA256="+good)
	stopped := w.program(t, dir, env, "bash", script)
	stopped.exits(t, 2)
	if said := stopped.say.String(); m.begun(t) != 0 || strings.Contains(said, "debug.keystore") ||
		!strings.Contains(said, "    .env.production: ") || !strings.Contains(said, "allow-key-files") {
		t.Fatalf("with a file that looks like a key: %s %s", &stopped.log, &stopped.say)
	}
	r := w.program(t, dir, append(env, "IOGRID_BUILD_ALLOW_KEY_FILES=.env.production\n"), "bash", script)
	r.id(t)
	// Another step of the same job, while the tool of this one runs.
	w.program(t, dir, env, "bash", script).exits(t, 2)
	r.exits(t, 0)
	if got := inZip(t, filepath.Join(dir, "results", "App.ipa"), "App"); got != "one two "+strings.Repeat("x", 20) {
		t.Fatalf("result = %q", got)
	}
	log, off := strings.CutPrefix(r.log.String(), "::stop-commands::")
	word, output, _ := strings.Cut(log, "\n")
	if !off || len(word) < 20 || !strings.Contains(output, "***\n") || !strings.HasSuffix(output, "\n::"+word+"::\n") {
		t.Fatalf("log = %q", &r.log)
	}
	if !strings.Contains(r.say.String(), "signed by the Mac") {
		t.Fatalf("said %q", &r.say)
	}
	seen, err := os.ReadFile(filepath.Join(bin, "seen"))
	if err != nil || !bytes.Contains(seen, []byte("curl:\n")) || !bytes.Contains(seen, []byte("git:\n")) {
		t.Fatalf("the action started: %v\n%s", err, seen)
	}
	if bytes.Contains(seen, []byte(w.apiKey)) || bytes.Contains(seen, []byte(strings.Repeat("x", 20))) {
		t.Error("a program that the action starts gets the API key or a secret")
	}
	// What the test sets here, a workflow can only set with an input.
	for _, name := range []string{"ios-build", "build"} {
		inputs, err := os.ReadFile(filepath.Join(filepath.Dir(script), "..", name, "action.yml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, set := range []string{"IOGRID_BUILD_COMMAND: ${{ inputs.command }}", "IOGRID_BUILD_RESULTS: ${{ inputs.results }}",
			"IOGRID_BUILD_RESULTS_ON_FAILURE: ${{ inputs.results-on-failure }}", "IOGRID_BUILD_ENV: ${{ inputs.env }}",
			"IOGRID_BUILD_SECRETS: ${{ inputs.secrets }}", "IOGRID_BUILD_ALLOW_KEY_FILES: ${{ inputs.allow-key-files }}",
			"PROJECT_DIR: ${{ inputs.project-directory }}", "OUTPUT_DIR: ${{ inputs.output-directory }}", "XCODE_VERSION: ${{ inputs.xcode-version }}",
			"TIMEOUT: ${{ inputs.timeout }}", "MAX_WAIT: ${{ inputs.max-wait }}", "SIGNED_BY: ${{ inputs.signed-by }}",
			"TOOL_VERSION: ${{ inputs.version }}", "TOOL_SHA256: ${{ inputs.sha256 }}"} {
			if !strings.Contains(string(inputs), " "+set+"\n") {
				t.Errorf("the action %s does not set %s", name, set)
			}
		}
		if (name == "build") != strings.Contains(string(inputs), " PLATFORM: ${{ inputs.platform }}\n") {
			t.Errorf("the action %s and the platform", name)
		}
	}
}

// build-gateway is stopped, and then killed, while a result is on its way. The customer has
// room for one such result and not for two, and the Mac's next try is taken all the same.
func stoppedInTheMiddle(t *testing.T, w *world) {
	kept := func(where string, args ...any) (mb int64) {
		t.Helper()
		if err := w.gateway.db.QueryRow(context.Background(),
			`SELECT coalesce(sum(bytes), 0)::bigint >> 20 FROM build_gateway_files WHERE `+where, args...).Scan(&mb); err != nil {
			t.Fatal(err)
		}
		return mb
	}
	const result = 400
	before := w.gateway.env
	w.gateway.kill()
	w.gateway.env = append(slices.Clone(before), fmt.Sprintf("BUILD_GATEWAY_MAX_RESULT_MB=%d", result),
		fmt.Sprintf("BUILD_GATEWAY_MAX_CUSTOMER_MB=%d", kept("true")+result+2))
	w.gateway.start(t, w.bin)
	t.Cleanup(func() {
		w.gateway.kill()
		w.gateway.env = before
		w.gateway.start(t, w.bin)
	})

	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	r := w.tool(t, dir, nil, "--command", waits+"mkdir build; head -c 3000000 /dev/urandom > App; python3 -m zipfile -c build/App.ipa App")
	r.says(t, " MB are left for the files of your builds")
	id := r.id(t)
	vm, attempt := m.vm(t, "a", code)
	eventually(t, "the log", func() bool { return strings.Contains(r.log.String(), "begun\n") })
	ours := func() int64 { return kept("build_id = $1 AND place = 'results/App.ipa'", id) }
	for _, c := range []struct {
		signal syscall.Signal
		left   int64
	}{{syscall.SIGTERM, 0}, {syscall.SIGKILL, result}} {
		// The Mac's program would be too quick, so the test sends a file that never ends.
		rest, sender := io.Pipe()
		req, err := http.NewRequest("PUT", w.api+"/v1/providers/"+m.id+"/assigned-workloads/"+attempt+"/artifacts/App.ipa",
			io.MultiReader(strings.NewReader(strings.Repeat("x", 20<<20)), rest))
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = result << 20
		req.Header.Set("Authorization", "Bearer "+m.cred)
		req.Header.Set("X-Iogrid-Sha256", strings.Repeat("0", 64))
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			if resp, err := w.client.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}()
		eventually(t, "the file to be on its way", func() bool { return ours() == result })
		if err := w.gateway.cmd.Process.Signal(c.signal); err != nil {
			t.Fatal(err)
		}
		late := time.AfterFunc(30*time.Second, func() { _ = w.gateway.cmd.Process.Kill() }) // as Kubernetes does
		_ = w.gateway.cmd.Wait()
		if !late.Stop() {
			t.Errorf("%s: build-gateway did not end within 30 s", c.signal)
		}
		if mb := ours(); mb != c.left {
			t.Errorf("%s: %d MB of the broken transfer are still counted, want %d", c.signal, mb, c.left)
		}
		w.gateway.start(t, w.bin)
		_ = sender.Close()
		<-ended
	}
	write(t, vm, "go", "")
	r.exits(t, 0)
	if v := w.build(t, id); v.Status != "succeeded" || len(v.Artifacts) != 1 {
		t.Errorf("build = %+v", v)
	}
	w.paid(t, id, m)
}

// Files of the size that real projects have go through the services and iogridd
// without being held in their memory. LOAD_SOURCE_MB and LOAD_RESULT_MB set the sizes.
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
	m := w.mac(t, 1)
	m.trust(t)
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
	r := w.tool(t, dir, nil, "--command", fmt.Sprintf("sha256sum assets.bin; mkdir build; head -c %d assets.bin > App; python3 -m zipfile -c build/App.ipa App; sha256sum build/App.ipa", result<<20))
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
				if code, body := w.ask(t, w.apiKey, "GET", "", ""); code != 200 {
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
	for _, p := range []struct {
		name string
		pid  int
		most int // MB
	}{
		{"build-gateway", w.gateway.cmd.Process.Pid, 400}, // the limit in infra/k8s is 512Mi
		{"workloads-svc", w.workloads.cmd.Process.Pid, 400},
		{"iogridd", m.cmd.Process.Pid, 200},
	} {
		mb := peak(t, p.pid)
		t.Logf("%s: at most %d MB of memory", p.name, mb)
		if mb > p.most {
			t.Errorf("%s took %d MB of memory", p.name, mb)
		}
	}
	m.nothingLeft(t)
}
