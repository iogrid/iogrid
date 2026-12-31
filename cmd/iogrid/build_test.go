package main

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// unpacked returns the names of the files in a source that was sent.
func unpacked(t *testing.T, source []byte) (names []string) {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

// contents packs dir and returns what is in the archive.
func contents(t *testing.T, dir, skip string) map[string]*tar.Header {
	t.Helper()
	src, err := pack(context.Background(), dir, []string{skip}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(src.path)
	raw, err := os.ReadFile(src.path)
	if err != nil {
		t.Fatal(err)
	}
	if s := sha256.Sum256(raw); hex.EncodeToString(s[:]) != src.sha256 || int64(len(raw)) != src.size {
		t.Fatal("checksum or size is not that of the archive")
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*tar.Header{}
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Uname != "" || h.Uid != 0 {
			t.Errorf("%s tells who packed it: %+v", h.Name, h)
		}
		out[h.Name] = h
	}
}

func names(m map[string]*tar.Header) []string {
	var out []string
	for n := range m {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func TestPack_TakesWhatGitWouldTake(t *testing.T) {
	lib := t.TempDir()
	write(t, lib, "lib.swift", "x")
	write(t, lib, ".gitignore", "junk\n")
	runGit(t, lib, "init", "--quiet")
	runGit(t, lib, "add", ".")
	runGit(t, lib, "commit", "--quiet", "-m", "x")

	repo := t.TempDir()
	runGit(t, repo, "init", "--quiet")
	app := filepath.Join(repo, "app") // the project is a folder of the repository
	write(t, repo, ".gitignore", "*.log\n")
	write(t, repo, "server/main.go", "x")
	write(t, app, ".gitignore", "/build/\n")
	write(t, app, "App.xcodeproj/project.pbxproj", "x")
	write(t, app, "with space/ü.swift", "x")
	write(t, app, "gone.swift", "x")
	write(t, app, "run.sh", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(app, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", filepath.Join(app, "link")); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "submodule", "--quiet", "add", lib, "app/Lib")
	runGit(t, repo, "add", ".")
	write(t, app, "new.swift", "not added yet")
	write(t, app, "build/App.app/App", "ignored")
	write(t, app, "x.log", "ignored by the folder above")
	write(t, app, "Lib/junk", "ignored by the submodule")
	write(t, app, "iogrid-results/App.ipa", "of the last build")
	if err := os.Remove(filepath.Join(app, "gone.swift")); err != nil {
		t.Fatal(err)
	}

	got := contents(t, app, "iogrid-results")
	want := []string{".gitignore", "App.xcodeproj/project.pbxproj", "Lib/.gitignore", "Lib/lib.swift", "link", "new.swift", "run.sh", "with space/ü.swift"}
	if !slices.Equal(names(got), want) {
		t.Fatalf("packed %q,\n   want %q", names(got), want)
	}
	if got["link"].Typeflag != tar.TypeSymlink || got["link"].Linkname != "run.sh" || got["run.sh"].Mode&0o111 == 0 {
		t.Fatalf("link %+v, run.sh %+v", got["link"], got["run.sh"])
	}

	// Somebody who cloned the repository without its submodules.
	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t, repo, "commit", "--quiet", "-m", "x")
	runGit(t, repo, "clone", "--quiet", repo, clone)
	if got := names(contents(t, filepath.Join(clone, "app"), "")); slices.Contains(got, "Lib/lib.swift") || !slices.Contains(got, "run.sh") {
		t.Fatalf("packed %q", got)
	}
}

func TestPack_FolderWithoutGit(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".gitignore", "secret.txt\n")
	write(t, dir, "secret.txt", "x")
	write(t, dir, "a/b.swift", "x")
	if got := names(contents(t, dir, "")); !slices.Equal(got, []string{".gitignore", "a/b.swift"}) {
		t.Fatalf("packed %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 3 {
		t.Fatalf("something was left in the folder: %v", entries)
	}
	if _, err := pack(context.Background(), t.TempDir(), nil, nil); err == nil {
		t.Fatal("an empty folder was packed")
	}
}

func TestPack_RefusesKeys(t *testing.T) {
	dir := t.TempDir()
	body := strings.Repeat("QUJD", 16)
	begin := "-----BEGIN " // so that no scanner takes this file for a key
	keys := map[string]string{
		"AuthKey.p8": "x", "certs/dist.P12": "x", "id_ed25519": "x", ".env": "A=b", "web/.env.production": "A=b", ".netrc": "x",
		"android/app/release.keystore": "x",
		"ios/App.mobileprovision":      "x", "Mac.provisionprofile": "x", "new/apple-says.txt": "x", "my-adhoc-plan-2.json": "x",
		"any.json":      `{"devices":["Some iPhone"],"apps":[{"identifier":"org.example.app","profile":"P"}]}`,
		"plain.txt":     begin + "PRIVATE KEY-----\n" + body + "\n",
		"encrypted.pem": begin + "RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-256-CBC,00\n\n" + body + "\n",
	}
	fine := map[string]string{
		"android/app/debug.keystore": "public", // of React Native
		".env.example":               "A=", "ca.pem": begin + "CERTIFICATE-----\n" + body + "\n", "environment.swift": "x",
		"app.json":    `{"devices":["iphone"],"apps":[{"identifier":"org.example.app"}],"plan":1}`,
		"Check.swift": `if s.hasPrefix("` + begin + `PRIVATE KEY-----") { return }`, "keyboard.key.swift": "x",
	}
	for n, c := range keys {
		write(t, dir, n, c)
	}
	for n, c := range fine {
		write(t, dir, n, c)
	}
	_, err := pack(context.Background(), dir, nil, []string{"id_ed25519"})
	var refused *keyFilesError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v", err)
	}
	want := []string{".env", ".netrc", "AuthKey.p8", "Mac.provisionprofile", "android/app/release.keystore", "any.json", "certs/dist.P12", "encrypted.pem",
		"ios/App.mobileprovision", "my-adhoc-plan-2.json", "new/apple-says.txt", "plain.txt", "web/.env.production"}
	if got := refused.names(); !slices.Equal(got, want) {
		t.Fatalf("refused %q,\n    want %q", got, want)
	}
	for _, f := range refused.files {
		aboutPhones := map[string]string{
			"Mac.provisionprofile": "a provisioning profile, with the numbers of iPhones", "ios/App.mobileprovision": "a provisioning profile, with the numbers of iPhones",
			"any.json": adhocList, "my-adhoc-plan-2.json": adhocList, "new/apple-says.txt": adhocList,
		}
		if kind := aboutPhones[f.name]; kind != "" && f.kind != kind || kind == "" && strings.Contains(f.kind, "iPhone") {
			t.Errorf("%s is %s", f.name, f.kind)
		}
	}
	src, err := pack(context.Background(), dir, nil, append(want, "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(src.path)
}

func (e *keyFilesError) names() (all []string) {
	for _, f := range e.files {
		all = append(all, f.name)
	}
	return all
}

// A token in a text that would be sent. The parts are put together here, so that no
// scanner takes this file for a key.
func TestPack_RefusesTokens(t *testing.T) {
	const word = "Zx81Zx82Zx83Zx84Zx85"
	dir, long := t.TempDir(), strings.Repeat("let a = 1\n", 250_000)
	keys := map[string]struct{ text, kind string }{
		"ghp.swift":  {`let t = "ghp` + "_" + word + `"`, "a token of GitHub (ghp_...)"},
		"gho.txt":    {"https://x:gho" + "_" + word + "@example.com", "a token of GitHub (gho_...)"},
		"ghs.txt":    {"ghs" + "_" + word, "a token of GitHub (ghs_...)"},
		"ghs2.txt":   {"ghs" + "_12345_" + "eyJhbGciOi", "a token of GitHub (ghs_...)"},
		"pat.txt":    {"github" + "_pat_" + word, "a token of GitHub (github_pat_...)"},
		"aws.txt":    {"id=AKIA" + "ZX81ZX82ZX83ZX84", "an access key of AWS (AKIA...)"},
		"stripe.js":  {"'sk" + "_live_" + word, "a live key of Stripe (sk_live_...)"},
		"stripe2.js": {"'rk" + "_live_" + word, "a live key of Stripe (rk_live_...)"},
		"slack.yml":  {"xoxb" + "-123456789012-1234", "a token of Slack (xoxb-...)"},
		"slack2.yml": {"xoxp" + "-123456789012-1234", "a token of Slack (xoxp-...)"},
		"gitlab.rb":  {"glpat" + "-" + word, "a token of GitLab (glpat-...)"},
		"ours.txt":   {"iogk" + "_" + word, "an API key of ioGrid (iogk_...)"},
		"ours2.json": {`{"env": "A=b\niog` + "_" + word + `"}`, "an API key of ioGrid (iog_...)"},
		"long.txt":   {long + "ghp" + "_" + word + "\n" + long, "a token of GitHub (ghp_...)"},
	}
	for n, k := range keys {
		write(t, dir, n, k.text)
	}
	for n, text := range map[string]string{
		"Check.swift":  `if s.hasPrefix("ghp` + "_" + `") || s.hasPrefix("AKIA") { return }`,
		"README.md":    "GITHUB_TOKEN=ghp" + "_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx or xoxb" + "-put-your-token-here-please",
		"aws.md":       "AKIA" + "IOSFODNN7EXAMPLE",
		"names.py":     "lengths_ABCDEFGHIJKLMNOP1 = weighs" + "_" + word,
		"test.js":      "sk" + "_test_" + word,
		"names.go":     "ghs" + "_eyJhbGciOi, ghs" + "_v1_eyJhbGciOi",
		"picture.webp": "\x00ghp" + "_" + word,
		"allowed.txt":  "ghp" + "_" + word,
	} {
		write(t, dir, n, text)
	}
	_, err := pack(context.Background(), dir, nil, []string{"allowed.txt"})
	var refused *keyFilesError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v", err)
	}
	for _, f := range refused.files {
		if keys[f.name].kind != f.kind {
			t.Errorf("%s: %q, want %q", f.name, f.kind, keys[f.name].kind)
		}
		if !strings.Contains(err.Error(), "\n    "+f.name+": "+f.kind+"\n") {
			t.Errorf("the message does not name %s", f.name)
		}
		delete(keys, f.name)
	}
	if len(keys) > 0 {
		t.Errorf("not found: %v", keys)
	}
	if said := err.Error(); strings.Contains(said, "Zx81") || strings.Contains(said, "ZX81") || strings.Contains(said, "1234") {
		t.Errorf("the message shows a token:\n%s", said)
	}
	src, err := pack(context.Background(), dir, nil, append(refused.names(), "allowed.txt"))
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(src.path)
}

// repeated reads as line again and again, size bytes in all, and last at the end.
type repeated struct {
	line, last string
	size, at   int
}

func (r *repeated) Read(p []byte) (n int, err error) {
	for n < len(p) && r.at < r.size+len(r.last) {
		part := r.last[max(0, r.at-r.size):]
		if r.at < r.size {
			part = r.line[r.at%len(r.line):]
			part = part[:min(len(part), r.size-r.at)]
		}
		c := copy(p[n:], part)
		n, r.at = n+c, r.at+c
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func TestFindToken_Large(t *testing.T) {
	const size = 1 << 16
	token := " ghp" + "_Zx81Zx82Zx83Zx84"
	// Wherever the token stands between two parts, and in a part's two bytes before it.
	for shift := -2 * tokenRoom; shift <= 2*tokenRoom; shift++ {
		at := size + 2*tokenRoom + shift
		if kind, err := findToken(context.Background(), &repeated{line: "-", last: token + strings.Repeat("-", size), size: at}, size); err != nil || kind == "" {
			t.Fatalf("a token at byte %d is not found: %v", at, err)
		}
		if kind, _ := findToken(context.Background(), &repeated{line: "s", last: token[1:] + strings.Repeat("-", size), size: at}, size); kind != "" {
			t.Fatalf("the end of a word at byte %d is a token", at)
		}
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	began := time.Now()
	kind, err := findToken(context.Background(), &repeated{line: "let key = highs_and_lows(AKIA, ghp_)\n", last: token, size: 300 << 20}, 1<<20)
	took := time.Since(began)
	runtime.ReadMemStats(&after)
	if err != nil || kind == "" {
		t.Fatalf("%q, %v", kind, err)
	}
	mb := (after.TotalAlloc - before.TotalAlloc) >> 20
	t.Logf("300 MB took %s", took)
	if took > time.Minute || mb > 8 {
		t.Errorf("300 MB took %s and %d MB of memory", took, mb)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := findToken(ctx, &repeated{line: "a", size: 300 << 20}, 1<<20); !errors.Is(err, context.Canceled) {
		t.Errorf("interrupted: %v", err)
	}
}

// Git gets neither the API key nor the secrets of the build.
func TestBuild_WhatGitGets(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	write(t, dir, "a", "x")
	seen := filepath.Join(bin, "seen")
	write(t, bin, "git", "#!/bin/sh\nenv >> '"+seen+"'\ncat /proc/$PPID/environ >/dev/null 2>&1 && echo READABLE >> '"+seen+"'\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got buildRequest
		_ = json.NewDecoder(r.Body).Decode(&got)
		if r.Header.Get("Authorization") != "Bearer hunter-key" || got.Secrets["ONE"] != "hunter-one" || got.Secrets["TWO"] != "hunter-two" {
			t.Errorf("the service gets %v", got.Secrets)
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	for name, value := range map[string]string{
		"PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH"), "IOGRID_BUILD_URL": srv.URL, "OTHER": "stays",
		"IOGRID_API_KEY": "hunter-key", "IOGRID_BUILD_SECRETS": "ONE=hunter-one", "TWO": "hunter-two",
	} {
		t.Setenv(name, value)
	}
	if code := cmdBuild([]string{"--dir", dir, "--command", "x", "--secret", "TWO"}); code != exitService {
		t.Errorf("exit code %d", code)
	}
	env, err := os.ReadFile(seen)
	if err != nil || !bytes.Contains(env, []byte("OTHER=stays\n")) || bytes.Contains(env, []byte("hunter")) {
		t.Errorf("git gets, %v:\n%s", err, env)
	}
	if bytes.Contains(env, []byte("READABLE")) && os.Getuid() != 0 {
		t.Error("git can read what the tool was started with")
	}
}

// .gitignore says nothing about a file that is committed already, so the advice to name
// it there did not help.
func TestPack_KeyThatIsCommitted(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".env.production", "API=https://api.example.com")
	write(t, dir, "App.tsx", "x")
	runGit(t, dir, "init", "--quiet")
	runGit(t, dir, "add", ".")
	write(t, dir, ".gitignore", ".env.production\n")
	_, err := pack(context.Background(), dir, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "git rm --cached") {
		t.Fatalf("err = %v", err)
	}
	runGit(t, dir, "rm", "--quiet", "--cached", ".env.production")
	if got := names(contents(t, dir, "")); !slices.Equal(got, []string{".gitignore", "App.tsx"}) {
		t.Fatalf("packed %q", got)
	}
}

// The action passes all secrets in one text. If a value has several lines, the second
// one is no entry, and it must not appear in the log of the job.
func TestParseBuild_SecretOfSeveralLines(t *testing.T) {
	for _, rest := range []string{"MIIKhunter22/+", "MIIKhunter22", "MIIKhunter22=", "MIIKhunter22==", "-----END hunter22-----", `"hunter22": "a=b"`} {
		t.Setenv("IOGRID_BUILD_SECRETS", "TOKEN=abcd\n\nP12=MIIKQQQQ\n"+rest+"\n")
		_, err := parseBuild([]string{"--command", "x"})
		var wrong usageError
		if !errors.As(err, &wrong) || strings.Contains(err.Error(), "hunter22") {
			t.Fatalf("%q: %v", rest, err)
		}
		for _, hint := range []string{"line 4 of IOGRID_BUILD_SECRETS", "after P12", "one line", "base64"} {
			if !strings.Contains(err.Error(), hint) {
				t.Errorf("%q: %q is not in %v", rest, hint, err)
			}
		}
	}
	// A secret that the workflow has no value for.
	t.Setenv("IOGRID_BUILD_SECRETS", "TOKEN=\n")
	if _, err := parseBuild([]string{"--command", "x"}); err == nil || !strings.Contains(err.Error(), "line 1 of IOGRID_BUILD_SECRETS is") {
		t.Fatalf("an empty secret: %v", err)
	}
}

func TestParseBuild(t *testing.T) {
	t.Setenv("FROM_ENV", "value=with=signs")
	t.Setenv("EMPTY", "")
	t.Setenv("IOGRID_BUILD_ENV", "A=1\n\n  B= 2 \nC=\n")
	t.Setenv("IOGRID_BUILD_SECRETS", "P12=QUJD==\nFROM_ENV")
	t.Setenv("IOGRID_BUILD_ALLOW_KEY_FILES", ".env.production\n web/.env \n")
	o, err := parseBuild([]string{"--command", "make", "--env", "A=2", "--env", "FROM_ENV", "--allow-key-file", "a.p8"})
	if err != nil {
		t.Fatal(err)
	}
	if o.env["A"] != "2" || o.env["B"] != " 2" || len(o.env) != 4 || o.env["FROM_ENV"] != "value=with=signs" || o.secrets["P12"] != "QUJD==" || o.secrets["FROM_ENV"] != "value=with=signs" {
		t.Fatalf("env %v, secrets %v", o.env, o.secrets)
	}
	if !slices.Equal(o.allow, []string{"a.p8", ".env.production", "web/.env"}) {
		t.Fatalf("key files that may be sent: %q", o.allow)
	}
	if len(o.results) != 3 {
		t.Fatalf("results %v", o.results)
	}
	t.Setenv("IOGRID_BUILD_ENV", "")
	t.Setenv("IOGRID_BUILD_SECRETS", "")
	if o, err := parseBuild([]string{"--command", "make", "--no-results"}); err != nil || o.results == nil || len(o.results) != 0 {
		t.Fatalf("%+v, %v", o, err)
	}
	for _, bad := range [][]string{
		{}, {"make"}, {"--command", "make", "test"}, {"--command", "x", "--no-results", "--result", "y"},
		{"--command", "x", "--secret", "PASSWORD=hunter22"}, {"--command", "x", "--secret", "NOT_SET_ANYWHERE"},
		{"--command", "x", "--secret", "EMPTY"}, {"--command", "x", "--env", "NOT_SET_ANYWHERE"}, {"--what"},
		{"--command", "x", "--detach", "--max-wait", "5m"}, {"--attach", "b1", "--detach"},
	} {
		var wrong usageError
		if _, err := parseBuild(bad); !errors.As(err, &wrong) || strings.Contains(err.Error(), "hunter22") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// service is a build service that loses connections: the first try of everything
// goes wrong.
type service struct {
	t *testing.T

	mu      sync.Mutex
	calls   []string
	got     buildRequest
	source  []byte
	view    buildView
	hang    bool     // the build never ends
	begun   bool     // and its log has a line
	asked   int      // for the state
	refuse  int      // the answer to the third time
	enough  func()   // called at every tenth
	warning string   // about the room for its results
	id      string   // what it calls the build that was ordered, if not b1
	swap    bool     // it sends another file than it says
	older   bool     // it does not know files of a failed build
	refused string   // why it does not take an order
	onFile  func()   // called when a file of a failed build is asked for
	keys    []string // the Idempotency-Key of each order
	orders  []string // and what stood in it
	ended   chan struct{}
	always  map[string]int // the answer to these calls

	// statement makes what a Mac has signed about the build with this source.
	statement func(source []byte) json.RawMessage
}

var (
	lineAt  = time.Date(2026, 6, 24, 14, 5, 9, 0, time.UTC)
	wantLog = "one\ntwo \"***\"\n" + lineAt.Local().Format("15:04:05") + " [iogrid] three\n"
)

var app = bytes.Repeat([]byte("the app "), 100_000)

func (s *service) first(what string) bool {
	s.calls = append(s.calls, what)
	n := 0
	for _, c := range s.calls {
		if c == what {
			n++
		}
	}
	return n == 1
}

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer key" {
		s.t.Errorf("%s %s without the key", r.Method, r.URL)
	}
	what := r.Method + " " + r.URL.Path
	first := s.first(what)
	answer := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if status := s.always[what]; status != 0 {
		answer(status, nil)
		return
	}
	switch what {
	case "POST /v1/builds":
		order, _ := io.ReadAll(r.Body)
		s.keys, s.orders = append(s.keys, r.Header.Get("Idempotency-Key")), append(s.orders, string(order))
		if first {
			answer(502, nil)
			return
		}
		s.got = buildRequest{}
		if err := json.Unmarshal(order, &s.got); err != nil {
			s.t.Error(err)
		}
		if s.older && s.got.ArtifactPathsOnFailure != nil {
			answer(400, map[string]string{"error": "invalid_body", "message": `json: unknown field "artifact_paths_on_failure"`})
			return
		}
		if s.refused != "" {
			answer(400, map[string]string{"error": "invalid_body", "message": s.refused})
			return
		}
		answer(202, map[string]any{"build_id": cmp.Or(s.id, "b1"), "status": "awaiting_source", "room_left_bytes": 700 << 20, "warning": s.warning})
	case "PUT /v1/builds/b1/source":
		if first {
			w.Header().Set("Retry-After", "0")
			answer(503, map[string]string{"error": "busy", "message": "too many uploads"})
			return
		}
		s.source, _ = io.ReadAll(r.Body)
		if sum := sha256.Sum256(s.source); hex.EncodeToString(sum[:]) != r.Header.Get("X-Iogrid-Sha256") {
			s.t.Error("wrong checksum")
		}
		answer(202, s.view)
	case "GET /v1/builds/b1":
		s.asked++
		if s.asked%10 == 0 && s.enough != nil {
			s.enough()
		}
		if s.asked == 3 && s.refuse != 0 {
			answer(s.refuse, nil)
			return
		}
		v := s.view
		if s.statement != nil {
			v.Statement = s.statement(s.source)
		}
		answer(200, v)
	case "DELETE /v1/builds/b1/lease":
		answer(200, s.view)
	case "DELETE /v1/builds/b1":
		answer(202, s.view)
		close(s.ended)
	case "GET /v1/builds/b1/logs":
		line := func(id int, text string) {
			raw, _ := json.Marshal(map[string]any{"seq": id, "stream": "stdout", "text": text, "at": lineAt})
			fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", id, raw)
		}
		if s.hang {
			if s.begun {
				line(1, "one")
			}
			_ = http.NewResponseController(w).Flush()
			s.mu.Unlock()
			<-r.Context().Done()
			s.mu.Lock()
			return
		}
		if first {
			line(1, "one")
			fmt.Fprint(w, "id: 2\nevent: log\ndata: {\"te") // and the connection is gone
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}
		if r.Header.Get("Last-Event-ID") != "1" {
			s.t.Errorf("the log goes on after %q", r.Header.Get("Last-Event-ID"))
		}
		line(2, `two "***"`)
		fmt.Fprint(w, ": keepalive\n\n")
		line(3, "[iogrid] three")
		fmt.Fprint(w, "event: end\ndata: {}\n\n")
	case "GET /v1/builds/b1/artifacts/App.ipa":
		if first {
			w.Header().Set("Content-Length", fmt.Sprint(len(app)))
			_, _ = w.Write(app[:300_000])
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}
		content := app
		if s.swap {
			content = bytes.ToUpper(app)
		} else if r.Header.Get("Range") == "" {
			s.t.Error("the download began anew")
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
	case "GET /v1/builds/b1/artifacts-on-failure/run.log":
		if s.onFile != nil {
			s.onFile()
		}
		content := report
		if s.swap {
			content = strings.ToUpper(report)
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(content))
	case "GET /v1/builds/b1/artifacts-on-failure/gone.log":
		answer(404, map[string]string{"error": "no_such_file", "message": "no such file"})
	default:
		s.t.Errorf("unexpected call: %s", what)
	}
}

func startService(t *testing.T, view buildView) (*service, *buildClient, *strings.Builder) {
	t.Helper()
	view.ID = "b1"
	s := &service{t: t, view: view, ended: make(chan struct{})}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	said, mu := &strings.Builder{}, sync.Mutex{}
	c := newBuildClient(srv.URL, "key", func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(said, format+"\n", args...)
	})
	c.first = time.Millisecond
	return s, c, said
}

func TestBuild_SurvivesLostConnections(t *testing.T) {
	sum := sha256.Sum256(app)
	s, c, said := startService(t, buildView{Status: "succeeded", Artifacts: []artifact{{"App.ipa", int64(len(app)), hex.EncodeToString(sum[:])}}})
	dir := t.TempDir()
	write(t, dir, "a.swift", "x")
	o := &buildOptions{dir: dir, out: filepath.Join(dir, "out"), command: "make", results: listFlag{"*.ipa"},
		secrets: map[string]string{"PW": "hunter22"}, timeout: 10 * time.Minute}
	var log strings.Builder
	if code := runBuild(context.Background(), c, o, &log); code != 0 {
		t.Fatalf("exit code %d\n%s", code, said)
	}
	if log.String() != wantLog {
		t.Fatalf("log = %q", log.String())
	}
	got, err := os.ReadFile(filepath.Join(dir, "out", "App.ipa"))
	if err != nil || !bytes.Equal(got, app) {
		t.Fatalf("result: %d bytes, %v", len(got), err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "out")); len(entries) != 2 {
		t.Fatalf("left behind: %v", entries)
	}
	// The next build may put its results elsewhere.
	if names, err := listFiles(context.Background(), dir); err != nil || !slices.Equal(names, []string{"a.swift"}) {
		t.Fatalf("the next build sends %v, %v", names, err)
	}
	if s.got.Source != "upload" || s.got.BuildCommand != "make" || s.got.TimeoutSecs != 600 || s.got.Secrets["PW"] != "hunter22" || len(s.source) == 0 {
		t.Fatalf("sent %+v and %d bytes", s.got, len(s.source))
	}
	if !strings.Contains(said.String(), "700 MB are left for the files of your builds") {
		t.Errorf("the tool does not say how much room is left:\n%s", said)
	}
	if strings.Contains(said.String(), "hunter22") {
		t.Fatalf("the tool showed the secret:\n%s", said)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "iogrid-source-*")); len(left) != 0 {
		t.Fatalf("the archive was left behind: %v", left)
	}
}

func TestBuild_ExitCode(t *testing.T) {
	for _, c := range []struct {
		view buildView
		want int
	}{
		{buildView{Status: "failed", ExitCode: 65}, 65},
		{buildView{Status: "failed", ExitCode: -1, StatusNote: "the VM did not start"}, exitService},
		{buildView{Status: "timed_out", ExitCode: 124}, exitTimeout},
		{buildView{Status: "cancelled"}, exitCancelled},
		{buildView{Status: "rejected", StatusNote: "no Mac"}, exitService},
	} {
		_, client, said := startService(t, c.view)
		if code := runBuild(context.Background(), client, &buildOptions{attach: "b1"}, io.Discard); code != c.want {
			t.Errorf("%+v: exit code %d, want %d", c.view, code, c.want)
		}
		if !strings.Contains(said.String(), c.view.StatusNote) {
			t.Errorf("%+v: said %q", c.view, said)
		}
	}
}

func TestBuild_NotAllowed(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		want   int
	}{{400, "validation_failed", exitUsage}, {401, "", exitService}, {503, "no_object_store", exitService},
		{507, "store_full", exitService}, {413, "too_much_stored", exitUsage}} {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if n.Add(1) > 1 { // it tries again: wrong, and it would do so for long
				w.WriteHeader(400)
				return
			}
			w.WriteHeader(c.status)
			fmt.Fprintf(w, `{"error":%q,"message":"because"}`, c.code)
		}))
		dir := t.TempDir()
		write(t, dir, "a", "x")
		client := newBuildClient(srv.URL, "key", func(string, ...any) {})
		client.first = time.Millisecond
		if code := runBuild(context.Background(), client, &buildOptions{dir: dir, command: "x"}, io.Discard); code != c.want || n.Load() != 1 {
			t.Errorf("%d %s: exit code %d after %d calls, want %d after one", c.status, c.code, code, n.Load(), c.want)
		}
		srv.Close()
	}
}

// Ctrl-C, and no Mac in time: the build is cancelled, unless the tool only watches.
func TestBuild_Cancel(t *testing.T) {
	statusEvery = 5 * time.Millisecond
	for _, c := range []struct {
		name      string
		opts      buildOptions
		interrupt bool
		want      int
		deletes   string
	}{
		{"interrupted", buildOptions{command: "x"}, true, exitCancelled, "DELETE /v1/builds/b1"},
		{"interrupted while watching", buildOptions{attach: "b1"}, true, exitCancelled, "DELETE /v1/builds/b1/lease"},
		{"no Mac in time", buildOptions{command: "x", maxWait: 50 * time.Millisecond}, false, exitService, "DELETE /v1/builds/b1"},
	} {
		view := buildView{Status: "queued", QueuePosition: 2, WaitingReason: "no trusted Mac is connected"}
		if c.opts.attach != "" {
			view.Status = "awaiting_credit" // only who watches it can meet it before its credit is known
		}
		s, client, said := startService(t, view)
		s.hang, s.warning = true, "there may be too little room"
		c.opts.dir = t.TempDir()
		write(t, c.opts.dir, "a", "x")
		ctx, cancel := context.WithCancel(context.Background())
		if c.interrupt {
			time.AfterFunc(300*time.Millisecond, cancel)
		}
		if code := runBuild(ctx, client, &c.opts, io.Discard); code != c.want {
			t.Errorf("%s: exit code %d, want %d", c.name, code, c.want)
		}
		cancel()
		s.mu.Lock()
		deletes := slices.DeleteFunc(slices.Clone(s.calls), func(c string) bool { return !strings.HasPrefix(c, "DELETE") })
		s.mu.Unlock()
		if (c.opts.attach == "") != strings.Contains(said.String(), "warning: there may be too little room\n") {
			t.Errorf("%s: said:\n%s", c.name, said)
		}
		if !slices.Equal(deletes, []string{c.deletes}) || !strings.Contains(said.String(), "no trusted Mac is connected (place 2 in the queue)") {
			t.Errorf("%s: %q, want %q; said:\n%s", c.name, deletes, c.deletes, said)
		}
	}
}

// No connected Mac can run it: whoever has ordered it reads that and what kind could, and no place in a line that there is not.
func TestBuild_NoneCan(t *testing.T) {
	statusEvery = 5 * time.Millisecond
	for could, want := range map[string]string{
		"a Mac with macOS 26 or newer": "waiting: no connected Mac can run it right now, a Mac with macOS 26 or newer can. It begins by itself when one is there, and costs nothing until then (its macOS is too old)\n",
		"":                             "waiting: no connected Mac can run it right now. It begins by itself when one is there, and costs nothing until then (its macOS is too old)\n",
	} {
		s, client, said := startService(t, buildView{Status: "queued", QueuePosition: 2, WaitingReason: "its macOS is too old", NoneCan: true, CouldRun: could})
		s.hang = true
		o := buildOptions{command: "x", maxWait: 50 * time.Millisecond, dir: t.TempDir()}
		write(t, o.dir, "a", "x")
		runBuild(context.Background(), client, &o, io.Discard)
		if !strings.Contains(said.String(), want) || strings.Contains(said.String(), "place") {
			t.Errorf("said:\n%s\nwant %s", said, want)
		}
	}
}

// ioGrid cancels a build that nobody asks for. So the tool says that at the order and asks
// also while the build runs, unless somebody wants to leave it alone.
func TestBuild_Lease(t *testing.T) {
	statusEvery, signEvery = 5*time.Millisecond, 10*time.Millisecond
	dir := t.TempDir()
	write(t, dir, "a", "x")
	s, client, said := startService(t, buildView{Status: "running"})
	s.hang = true
	// The questions count and not the time: a busy machine needs long until the first one.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s.enough = func() {
		if s.view.Status == "queued" {
			cancel()
		}
		s.view.Status = "queued" // the Mac disappears, and the build waits again
	}
	runBuild(ctx, client, &buildOptions{dir: dir, command: "x", maxWait: 50 * time.Millisecond}, io.Discard)
	s.mu.Lock()
	if s.got.LeaseSecs != 300 || s.asked < 20 {
		t.Errorf("a lease of %d s, asked %d times; said:\n%s", s.got.LeaseSecs, s.asked, said)
	}
	s.mu.Unlock()
	if strings.Contains(said.String(), "no Mac has begun") {
		t.Errorf("--max-wait ends a build that had begun:\n%s", said)
	}

	s, client, said = startService(t, buildView{Status: "queued"})
	s.hang = true
	var out strings.Builder
	if code := runBuild(context.Background(), client, &buildOptions{dir: dir, command: "x", detach: true}, &out); code != 0 || out.String() != "b1\n" {
		t.Errorf("--detach: exit code %d, output %q", code, out.String())
	}
	if s.got.LeaseSecs != 0 || len(s.source) == 0 || !strings.Contains(said.String(), "--attach b1") {
		t.Errorf("--detach: a lease of %d s, %d bytes of source; said:\n%s", s.got.LeaseSecs, len(s.source), said)
	}

	s, client, said = startService(t, buildView{Status: "running"})
	client.giveUp = 0
	s.calls = []string{"POST /v1/builds", "PUT /v1/builds/b1/source"} // only the log breaks off
	if code := runBuild(context.Background(), client, &buildOptions{dir: dir, command: "x"}, io.Discard); code != exitService ||
		!strings.Contains(said.String(), "cancels it when nobody has asked for it for 5 minutes") {
		t.Errorf("the connection stays lost: exit code %d; said:\n%s", code, said)
	}
}

// An edge that has just started may answer 404, a firewall 403. As long as the log comes,
// the tool goes on giving signs, or ioGrid cancels the build of a customer who is there.
func TestBuild_SignsGoOn(t *testing.T) {
	if signEveryInUse*3 > lease {
		t.Errorf("a sign every %s, and the build is cancelled after %s", signEveryInUse, lease)
	}
	statusEvery, signEvery = 5*time.Millisecond, 5*time.Millisecond
	for _, status := range []int{400, 401, 403, 404, 503} {
		s, client, said := startService(t, buildView{Status: "running"})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		s.hang, s.refuse, s.enough = true, status, cancel
		dir := t.TempDir()
		write(t, dir, "a", "x")
		runBuild(ctx, client, &buildOptions{dir: dir, command: "x"}, io.Discard)
		if s.mu.Lock(); s.asked < 10 {
			t.Errorf("after one %d the tool asks %d more times; said:\n%s", status, s.asked-3, said)
		}
		s.mu.Unlock()
		if (status != 503) != strings.Contains(said.String(), "asking for the build: ") {
			t.Errorf("%d: said:\n%s", status, said)
		}
	}
}

// The service does not say what the build does, but the log is open. After --max-wait the
// tool ends, unless the log says that a Mac has begun. It leaves the build alone: a Mac may
// have begun all the same.
func TestBuild_MaxWaitWithoutAnswer(t *testing.T) {
	statusEvery, lastTry = 5*time.Millisecond, 50*time.Millisecond
	const state, noAnswer, goesOn = "GET /v1/builds/b1", "after 100ms the service does not say whether a Mac has begun", "the build goes on without the tool"
	for _, status := range []int{404, 503} {
		for _, c := range []struct {
			name string
			opts buildOptions
			want string
		}{
			{"ordered", buildOptions{command: "x"}, "\"iogrid build --attach b1\" goes on with the build.\n  ioGrid cancels it when nobody has asked for it for 5 minutes\n"},
			{"attached", buildOptions{attach: "b1"}, goesOn},
		} {
			for _, begun := range []bool{false, true} {
				s, client, said := startService(t, buildView{Status: "queued"})
				s.hang, s.begun, s.always = true, begun, map[string]int{state: status}
				c.opts.dir, c.opts.maxWait = t.TempDir(), 100*time.Millisecond
				write(t, c.opts.dir, "a", "x")
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				if begun {
					time.AfterFunc(time.Second, cancel)
				}
				code := runBuild(ctx, client, &c.opts, io.Discard)
				cancel()
				if begun {
					if code != exitCancelled || strings.Contains(said.String(), noAnswer) {
						t.Errorf("%d, %s: it had begun, and the tool ends with %d; said:\n%s", status, c.name, code, said)
					}
					continue
				}
				s.mu.Lock()
				if code != exitService || !strings.Contains(said.String(), noAnswer) || !strings.Contains(said.String(), c.want) || slices.Contains(s.calls, "DELETE /v1/builds/b1") {
					t.Errorf("%d, %s: exit code %d, %q; said:\n%s", status, c.name, code, s.calls, said)
				}
				s.mu.Unlock()
			}
		}
	}
}

// Whoever attaches learns what becomes of the build when the service says no, unless it
// says that at once: then nobody knows whether there is such a build.
func TestBuild_AttachRefused(t *testing.T) {
	const goesOn = "the build goes on without the tool; \"iogrid build --attach b1\" shows it again"
	for call, want := range map[string]bool{"GET /v1/builds/b1/logs": true, "DELETE /v1/builds/b1/lease": false} {
		s, client, said := startService(t, buildView{Status: "running"})
		s.always = map[string]int{call: 404}
		if code := runBuild(context.Background(), client, &buildOptions{attach: "b1"}, io.Discard); code != exitService || want != strings.Contains(said.String(), goesOn) {
			t.Errorf("%s says no: exit code %d; said:\n%s", call, code, said)
		}
	}
}

var signEveryInUse = signEvery // before a test shortens it

// What a build prints is no command for the runner of a GitHub job, however the tool
// ends. After that the runner takes commands again.
func TestBuild_InGitHub(t *testing.T) {
	evil := "::add-path::/evil\r##[add-path]/evil"
	words := map[string]bool{}
	for _, c := range []struct {
		name            string
		hang, interrupt bool
		away            bool // the service, after the first line
		want            int
	}{
		{name: "ended", want: 7},
		{name: "interrupted", hang: true, interrupt: true, want: exitCancelled},
		{name: "the connection stays lost", away: true, want: exitService},
	} {
		s, client, said := startService(t, buildView{Status: "failed", ExitCode: 7})
		s.hang = c.hang
		if c.away {
			client.giveUp = 0
		}
		dir := t.TempDir()
		write(t, dir, "a", "x")
		ctx, cancel := context.WithCancel(context.Background())
		if c.interrupt {
			time.AfterFunc(300*time.Millisecond, cancel)
		}
		if c.away { // the first try of everything goes wrong, and here there is no second one
			s.calls = append(s.calls, "POST /v1/builds", "PUT /v1/builds/b1/source")
		}
		var log strings.Builder
		if code := runBuild(ctx, client, &buildOptions{dir: dir, command: "x", inGitHub: true}, &log); code != c.want {
			t.Errorf("%s: exit code %d, want %d\n%s", c.name, code, c.want, said)
		}
		cancel()
		lines := strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n")
		word, found := strings.CutPrefix(lines[0], "::stop-commands::")
		if !found || len(word) < 20 || words[word] || lines[len(lines)-1] != "::"+word+"::" {
			t.Errorf("%s: the output is %q", c.name, lines)
		}
		words[word] = true
		sent, _ := json.Marshal(s.got)
		if strings.Contains(said.String()+string(sent)+string(s.source), word) {
			t.Errorf("%s: the word is told to others", c.name)
		}
	}
	for inGitHub, want := range map[bool]string{false: "iogrid: x\n" + evil + "\n", true: "iogrid: x\n: :add-path: :/evil ## [add-path]/evil\n"} {
		var got strings.Builder
		speaker(&got, inGitHub)("x\n%s", evil)
		if got.String() != want {
			t.Errorf("the tool itself says %q, want %q", &got, want)
		}
	}
}

// The service sends nothing any more, but the connection stays.
func TestBuild_StalledConnection(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, "event: end\ndata: {}\n\n")
	}))
	defer srv.Close()
	c := newBuildClient(srv.URL, "key", func(string, ...any) {})
	c.first, c.stall = time.Millisecond, 100*time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.follow(ctx, "b1", io.Discard); err != nil || n.Load() != 2 {
		t.Fatalf("%v after %d connections", err, n.Load())
	}
	c.giveUp = 0
	srv.Close()
	if err := c.follow(ctx, "b1", io.Discard); err == nil || !strings.Contains(err.Error(), "gave up") {
		t.Fatalf("the service is gone: %v", err)
	}
}

func TestDownload_NameFromTheService(t *testing.T) {
	c := newBuildClient("http://127.0.0.1:1", "key", func(string, ...any) {})
	for _, n := range []string{"../x", ".x", "a/b", "", `a\b`} {
		if err := c.download(context.Background(), "b1", listResults, artifact{Name: n}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("%q: %v", n, err)
		}
	}
}
