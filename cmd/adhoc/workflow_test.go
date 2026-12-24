package main

// The job of .github/workflows/adhoc-profiles.yml runs scripts/adhoc-profiles.sh, and everybody
// can read what that prints. Here it runs with this program and the stand-in for Apple, and its
// whole output is compared to the last letter.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	standInAddress = "ADHOC_TEST_APPLE"
	lateEnd        = "ADHOC_TEST_LATE_END" // how long the program is still at work after a signal
)

// TestMain makes this test binary the program itself when the script starts it.
func TestMain(m *testing.M) {
	address := os.Getenv(standInAddress)
	if address == "" {
		os.Exit(m.Run())
	}
	if os.Getenv("ADHOC_PLAN")+os.Getenv("ADHOC_RECIPIENT") != "" {
		os.Exit(99) // the program gets a file, and needs neither
	}
	way := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	ctx, stop := untilEnded()
	p := &program{now: func() time.Time { return now }, getenv: os.Getenv, out: os.Stdout, err: os.Stderr,
		apple: tripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != appleHost {
				return nil, errors.New("a test asked " + r.URL.Host)
			}
			r = r.Clone(r.Context())
			r.URL.Host = address
			r.Header.Set("Process", strconv.Itoa(os.Getpid()))
			return way.RoundTrip(r)
		}),
		sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}
	code := p.run(ctx, os.Args[1:])
	late, _ := time.ParseDuration(os.Getenv(lateEnd))
	time.Sleep(late)
	stop()
	os.Exit(code)
}

// jobRun is one run of the job: a new machine, and the same Apple.
type jobRun struct {
	temp string
	env  []string
	key  string // the folder with key.pem and recipient.pem
}

// newKey does what the guide says.
func newKey(t *testing.T) string { return newKeyOf(t, "rsa:3072") }

func newKeyOf(t *testing.T, kind string) string {
	t.Helper()
	dir := t.TempDir()
	made := exec.Command("openssl", "req", "-x509", "-newkey", kind, "-nodes", "-days", "30", "-subj", "/CN=adhoc", "-keyout", "key.pem", "-out", "recipient.pem")
	made.Dir = dir
	if said, err := made.CombinedOutput(); err != nil {
		t.Fatalf("this test needs openssl: %v %s", err, said)
	}
	return dir
}

// ended is a certificate with a strong key that was good until yesterday.
func ended(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	form := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "adhoc"}, NotBefore: time.Now().Add(-30 * day), NotAfter: time.Now().Add(-day)}
	der, err := x509.CreateCertificate(rand.Reader, form, form, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func newJob(t *testing.T, key string, handler http.Handler, change map[string]string) *jobRun {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	j := &jobRun{temp: t.TempDir(), key: key}
	if err := os.Symlink(self, filepath.Join(j.temp, "adhoc")); err != nil {
		t.Fatal(err)
	}
	recipient, err := os.ReadFile(filepath.Join(key, "recipient.pem"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := json.MarshalIndent(aPlan(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	env := testEnv()
	env["PATH"], env["HOME"], env["RUNNER_TEMP"], env[standInAddress] = os.Getenv("PATH"), j.temp, j.temp, server.Listener.Addr().String()
	env["MAKE"], env["IPHONES"], env["ADHOC_PLAN"], env["ADHOC_RECIPIENT"] = "false", "false", string(plan), string(recipient)
	for k, v := range change {
		env[k] = v
	}
	for k, v := range env {
		j.env = append(j.env, k+"="+v)
	}
	return j
}

func (j *jobRun) command(word string, log io.Writer) *exec.Cmd {
	c := exec.Command("bash", "scripts/adhoc-profiles.sh", word)
	c.Dir, c.Env, c.Stdout, c.Stderr = filepath.Join("..", ".."), j.env, log, log
	return c
}

// says runs one step of the job and wants exactly this log and exit code.
func (j *jobRun) says(t *testing.T, word, want string, code int) {
	t.Helper()
	var log bytes.Buffer
	c := j.command(word, &log)
	if err := c.Run(); err != nil && c.ProcessState == nil {
		t.Fatal(err)
	}
	wantLog(t, word, log.String(), want)
	if c.ProcessState.ExitCode() != code {
		t.Errorf("%s: exit code %d, not %d", word, c.ProcessState.ExitCode(), code)
	}
}

// markers are words of the plan and of Apple's answers. None of them belongs into the log.
var markers = []string{
	"org.example", "Example", "NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS", "Alba", "Bruno", "iPhone", "DEVPHONE", "00008110", "CERTLIVE03", "0CCC03",
	"Some Person", "Some App", "TEAM123456", "MARKER", "ENTITY_ERROR", "Apple answers", "profile \"", testKeyID, testIssuer, "adhoc:",
}

func wantLog(t *testing.T, word, log, want string) {
	t.Helper()
	if log != want {
		t.Errorf("%s says:\n%s\nnot:\n%s", word, log, want)
	}
	for _, m := range markers {
		if strings.Contains(log, m) {
			t.Errorf("%s: the public log holds %q:\n%s", word, m, log)
		}
	}
}

// opened locks what came out, and opens it as the guide says.
func (j *jobRun) opened(t *testing.T) map[string]string {
	t.Helper()
	j.private(t)
	j.says(t, "lock", "", 0)
	j.private(t)
	if left, _ := filepath.Glob(filepath.Join(j.temp, "*")); len(left) != 3 { // the program, the certificate, and the locked file
		t.Errorf("this lies open after it is locked: %v", left)
	}
	locked := filepath.Join(j.temp, "adhoc-profiles.cms")
	raw, err := os.ReadFile(locked)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range markers {
		if bytes.Contains(raw, []byte(m)) {
			t.Errorf("the public artifact holds %q", m)
		}
	}
	plain, err := exec.Command("openssl", "cms", "-decrypt", "-binary", "-inform", "DER", "-in", locked,
		"-inkey", filepath.Join(j.key, "key.pem"), "-recip", filepath.Join(j.key, "recipient.pem")).Output()
	if err != nil {
		t.Fatalf("it cannot be opened: %v", err)
	}
	found := map[string]string{}
	for r := tar.NewReader(bytes.NewReader(plain)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			found[h.Name] = string(content)
		}
		for _, secret := range []string{testKeyID, testIssuer, "PRIVATE KEY"} {
			if bytes.Contains(content, []byte(secret)) {
				t.Errorf("%s holds the key of App Store Connect", h.Name)
			}
		}
	}
	return found
}

// private wants everything that the script has written to be for its owner alone.
func (j *jobRun) private(t *testing.T) {
	t.Helper()
	if err := filepath.WalkDir(j.temp, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == j.temp || d.Type() == fs.ModeSymlink {
			return err
		}
		info, err := d.Info()
		if err == nil && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("others can read %s: %v", d.Name(), info.Mode())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func numbers(identifiers, capabilities, profiles string) string {
	form := func(kind, n string) string {
		var made, there, unknown int
		_, _ = fmt.Sscan(n, &made, &there, &unknown)
		return fmt.Sprintf("%s: %d made, %d there already, %d unknown\n", kind, made, there, unknown)
	}
	return form("identifiers", identifiers) + form("capabilities", capabilities) + form("profiles", profiles)
}

func TestWhatTheJobSays(t *testing.T) {
	key, a := newKey(t), newApple(t)
	const refused = `409 {"errors":[{"code":"ENTITY_ERROR.MARKER","title":"MARKER","detail":"MARKER of Alba's iPhone","source":{"pointer":"/data/MARKER"}}]}`
	for _, c := range []struct {
		name, make string
		before     func()
		want       string
		code       int
		file, text string // in what came out
	}{
		{"look", "false", func() {}, "looked: exit 0\n" + numbers("0 0 0", "0 0 0", "0 0 0"), 0,
			"output.txt", "org.example.app\n  identifier is there with the right capabilities: no"},
		{"Apple does not know the key", "false", func() { a.refuse["GET /v1/certificates"] = []string{"401 MARKER", "401 MARKER"} },
			"looked: exit 1\nno numbers: it did not come that far\n", 1, "profiles/apple-says.txt", "MARKER"},
		{"Apple refuses", "true", func() { a.noScopes, a.refuse["POST /v1/bundleIds"] = false, []string{refused} },
			"made: exit 1\n" + numbers("0 0 0", "0 0 0", "0 0 0"), 1, "errors.txt", "ENTITY_ERROR.MARKER"},
		{"the answer is lost", "true", func() { a.refuse["POST /v1/bundleIds"] = []string{lost} },
			"made: exit 3\n" + numbers("0 0 1", "0 0 0", "0 0 0"), 3, "errors.txt", "Nobody can say whether this run has made it"},
		{"make", "true", func() { a.bundles, a.made = nil, nil },
			"made: exit 0\n" + numbers("2 0 0", "3 0 0", "2 0 0"), 0, "profiles/org.example.app.tunnel.mobileprovision", "a signed profile"},
		{"look again", "false", func() {}, "looked: exit 0\n" + numbers("0 2 0", "0 3 0", "0 2 0"), 0,
			"output.txt", "a profile that fits is there: yes"},
		{"make again", "true", func() {}, "made: exit 0\n" + numbers("0 2 0", "0 3 0", "0 2 0"), 0,
			"profiles/org.example.app.mobileprovision", "a signed profile"},
		{"an identifier of somebody else", "true", func() { a.bundles[0].related["bundleIdCapabilities"] = nil },
			"made: exit 1\nno numbers: it did not come that far\n", 1, "errors.txt", "org.example.app is there with other capabilities"},
	} {
		c.before()
		j := newJob(t, key, a, map[string]string{"MAKE": c.make})
		j.says(t, "run", c.want, c.code)
		if got := j.opened(t); !strings.Contains(got["result/"+c.file], c.text) {
			t.Errorf("%s: %s does not say %q: %v", c.name, c.file, c.text, got)
		}
		if _, err := os.Stat(filepath.Join(j.temp, "adhoc-plan.json")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the plan is still there: %v", c.name, err)
		}
	}
	a.wantMade(t, everything...)
}

// The list of the registered iPhones is a run of its own, before there is a plan.
func TestTheJobListsTheIPhones(t *testing.T) {
	key, a := newKey(t), newApple(t)
	j := newJob(t, key, a, map[string]string{"IPHONES": "true", "ADHOC_PLAN": ""})
	j.says(t, "run", "listed: exit 0\n", 0)
	got := j.opened(t)
	if list := got["result/iphones/apple-says.txt"]; !strings.Contains(list, `  "Alba's iPhone"`+"\n"+`  "Bruno's iPhone"`+"\n") {
		t.Errorf("the list is not there: %v", got)
	}
	for name, content := range got {
		if strings.Contains(content, "00008110") || strings.Contains(content, "DEVPHONE") {
			t.Errorf("%s holds the number of a device", name)
		}
	}
	a.refuse["GET /v1/devices"] = []string{denied, denied}
	j = newJob(t, key, a, map[string]string{"IPHONES": "true"})
	j.says(t, "run", "listed: exit 1\n", 1)
	j.opened(t)
	for _, r := range a.requests {
		if r.Method+" "+r.URL.Path != "GET /v1/devices" {
			t.Errorf("Apple was asked: %s %s", r.Method, r.URL.Path)
		}
	}
	// Not together with make.
	asked := len(a.requests)
	newJob(t, key, a, map[string]string{"IPHONES": "true", "MAKE": "true"}).says(t, "run", "It stopped before the first call to Apple.\n", 2)
	if len(a.requests) != asked {
		t.Error("Apple was asked")
	}
}

// Without a plan, or without somebody who can open the artifact, nobody asks Apple.
func TestTheJobStopsBeforeApple(t *testing.T) {
	key, a := newKey(t), newApple(t)
	good, err := os.ReadFile(filepath.Join(key, "recipient.pem"))
	weak, noWeak := os.ReadFile(filepath.Join(newKeyOf(t, "rsa:1024"), "recipient.pem"))
	signs, noSigns := os.ReadFile(filepath.Join(newKeyOf(t, "ed25519"), "recipient.pem")) // and cannot encrypt
	if err = errors.Join(err, noWeak, noSigns); err != nil {
		t.Fatal(err)
	}
	const stopped, nothing = "It stopped before the first call to Apple.\n", "Nothing is locked, so there is no artifact.\n"
	const none = "The variable ADHOC_RECIPIENT is not one certificate that openssl can encrypt for, still valid, with a strong key.\n"
	block := func(kind string) string {
		return "-----BEGIN " + kind + "-----\nTUFSS0VS\n-----END " + kind + "-----\n"
	}
	for _, c := range []struct{ name, value, want string }{
		{"ADHOC_RECIPIENT", "", "The variable ADHOC_RECIPIENT is missing.\n"},
		{"ADHOC_RECIPIENT", "MARKER", none},
		{"ADHOC_RECIPIENT", block("CERTIFICATE"), none},
		{"ADHOC_RECIPIENT", string(good) + string(good), none},
		{"ADHOC_RECIPIENT", string(weak), none},
		{"ADHOC_RECIPIENT", string(signs), none},
		{"ADHOC_RECIPIENT", ended(t), none},
		{"ADHOC_RECIPIENT", string(good) + block("PRIVATE KEY"), "The variable ADHOC_RECIPIENT holds a private key, and now this log does, too. Make a new pair.\n"},
	} {
		j := newJob(t, key, a, map[string]string{"MAKE": "true", c.name: c.value})
		j.says(t, "run", c.want+stopped, 2)
		j.says(t, "lock", c.want+nothing, 1)
		if _, err := os.Stat(filepath.Join(j.temp, "adhoc-profiles.cms")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("there is an artifact all the same: %v", err)
		}
	}
	for change, want := range map[[2]string]string{
		{"ADHOC_PLAN", ""}: "The secret ADHOC_PLAN is missing.\n" + stopped,
		{"MAKE", ""}:       stopped,
		{"MAKE", "MARKER"}: stopped,
		{"IPHONES", ""}:    stopped,
		{"ADHOC_PLAN", `{"certificate":{"id":"MARKER"},"devices":["Alba's iPhone"]}`}: "looked: exit 2\nno numbers: it did not come that far\n",
		{"ADHOC_PLAN", "MARKER"}: "looked: exit 2\nno numbers: it did not come that far\n",
		{keyName, ""}:            "looked: exit 2\nno numbers: it did not come that far\n",
	} {
		j := newJob(t, key, a, map[string]string{change[0]: change[1]})
		j.says(t, "run", want, 2)
		if got := j.opened(t); strings.HasSuffix(want, stopped) != strings.Contains(got["result/shell.txt"], "The program was not started.") {
			t.Errorf("%v: %v", change, got)
		}
	}
	// A step before it has failed.
	if got := newJob(t, key, a, nil).opened(t); got["result/shell.txt"] != "The program was not started.\n" {
		t.Errorf("%v", got)
	}
	if len(a.requests) > 0 {
		t.Errorf("Apple was asked %d times", len(a.requests))
	}
}

// GitHub ends a step that is cancelled or takes too long with a signal to the script: SIGINT,
// and SIGTERM if it is still there after some seconds.
func TestTheJobIsCancelled(t *testing.T) {
	key := newKey(t)
	const halfway = "made: exit 3\n"
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGKILL} {
		a := newApple(t)
		inTheMiddle, over := make(chan int), make(chan struct{})
		j := newJob(t, key, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				a.ServeHTTP(w, r)
				return
			}
			a.ServeHTTP(httptest.NewRecorder(), r) // it is made, and the answer does not come
			_, _ = io.Copy(io.Discard, r.Body)
			process, _ := strconv.Atoi(r.Header.Get("Process"))
			inTheMiddle <- process
			<-over
		}), map[string]string{"MAKE": "true", lateEnd: map[bool]string{true: "1500ms"}[s == syscall.SIGINT]})
		var log bytes.Buffer
		c := j.command("run", &log)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		process := <-inTheMiddle
		want := halfway + numbers("0 0 1", "0 0 0", "0 0 0")
		ended := c.Process
		if s == syscall.SIGKILL { // the program is gone without a word
			var err error
			if ended, err = os.FindProcess(process); err != nil {
				t.Fatal(err)
			}
			want = "made: exit 137\nno numbers: it did not come that far\n"
		}
		start := time.Now()
		if err := ended.Signal(s); err != nil {
			t.Fatal(err)
		}
		if s == syscall.SIGINT {
			time.Sleep(400 * time.Millisecond)
			_ = ended.Signal(syscall.SIGTERM)
		}
		_ = c.Wait()
		close(over)
		if took := time.Since(start); took > 5*time.Second { // GitHub waits 7.5 seconds
			t.Errorf("%v: it took %v", s, took)
		}
		wantLog(t, s.String(), log.String(), want)
		got := j.opened(t)
		if !strings.Contains(got["result/output.txt"], "devices of the plan that are registered iPhones: 2 of 2") {
			t.Errorf("%v: %v", s, got)
		}
		if kept := "unknown: these may have been made\n  identifier org.example.app with"; s != syscall.SIGKILL &&
			(!strings.Contains(got["result/output.txt"], kept) || !strings.Contains(got["result/profiles/apple-says.txt"], kept)) {
			t.Errorf("%v: the account is not kept: %v", s, got)
		}
		a.wantMade(t, everything[0])
	}
}

// What the workflow may do, line by line: there is no reader of YAML in the standard library.
func TestTheWorkflowIsNarrow(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/adhoc-profiles.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile(`(?m)(^|\s+)#.*$`).ReplaceAllString(string(raw), "")
	count := func(want int, what string) {
		t.Helper()
		if n := strings.Count(text, what); n != want {
			t.Errorf("%q is there %d times, not %d", what, n, want)
		}
	}
	count(1, "\non:\n  workflow_dispatch:\n    inputs:\n      make:\n")
	count(2, "\n        type: boolean\n        default: false\n")
	count(1, "\n        default: false\n\npermissions:\n  contents: read\n\nconcurrency:\n  group: adhoc-profiles\n  cancel-in-progress: false\n\njobs:\n")
	count(1, "permissions:")
	count(1, "\n    if: github.ref == 'refs/heads/main'\n")
	count(1, "\n    timeout-minutes: 15\n")
	count(1, "persist-credentials: false")
	count(1, "cache: false")
	count(0, "cache:\n")
	count(0, "continue-on-error")
	count(4, "secrets.")
	count(2, "vars.")
	count(2, "\n        if: always()\n")
	count(1, "          path: ${{ runner.temp }}/adhoc-profiles.cms\n          if-no-files-found: error\n")
	count(1, "\n        run: exec bash scripts/adhoc-profiles.sh run\n")
	count(1, "\n        run: exec bash scripts/adhoc-profiles.sh lock\n")
	count(3, "run: ")
	pinned := regexp.MustCompile(`uses: actions/(checkout|setup-go|upload-artifact)@[0-9a-f]{40}\n`)
	if n := len(pinned.FindAllString(text, -1)); n != 3 || strings.Count(text, "uses:") != n {
		t.Errorf("%d actions are pinned", n)
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "run:") && (strings.Contains(line, "${{") || strings.HasSuffix(line, "|") || strings.HasSuffix(line, ">")) {
			t.Errorf("a value goes into the shell, or a script is hidden here: %s", line)
		}
	}
}
