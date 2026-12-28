package main

// The job of .github/workflows/one-certificate.yml runs scripts/one-certificate.sh, and everybody can
// read what that prints. Here it runs with this program and the stand-in for Apple, and its whole
// output is compared to the last letter.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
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
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	standInAddress = "ONECERT_TEST_APPLE"
	lateEnd        = "ONECERT_TEST_LATE_END" // how long the program is still at work after a signal
)

// TestMain makes this test binary the program itself when the script starts it.
func TestMain(m *testing.M) {
	address := os.Getenv(standInAddress)
	if address == "" {
		os.Exit(m.Run())
	}
	if os.Getenv("ONECERT_REQUEST")+os.Getenv("ADHOC_RECIPIENT") != "" {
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

// receiver is who can open the artifact.
type receiver struct{ key, certificate string }

func newReceiver(bits int, ends time.Duration) receiver {
	key := must(rsa.GenerateKey(rand.Reader, bits))
	form := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "receiver"}, NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(ends)}
	der := must(x509.CreateCertificate(rand.Reader, form, form, key.Public(), key))
	return receiver{p8(key), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

// jobRun is one run of the job: a new machine, and the same Apple.
type jobRun struct {
	temp string
	env  []string
	to   receiver
}

func newJob(t *testing.T, to receiver, handler http.Handler, change map[string]string) *jobRun {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	j := &jobRun{temp: t.TempDir(), to: to}
	if err := os.Symlink(must(os.Executable()), filepath.Join(j.temp, "onecert")); err != nil {
		t.Fatal(err)
	}
	env := testEnv()
	env["PATH"], env["HOME"], env["RUNNER_TEMP"], env[standInAddress] = os.Getenv("PATH"), j.temp, j.temp, server.Listener.Addr().String()
	env["GITHUB_RUN_ATTEMPT"], env["NONE_BEFORE"], env["SUM"] = "1", "yes", sumOf(newKey)
	env["MAKE"], env["ONECERT_REQUEST"], env["ADHOC_RECIPIENT"] = "false", requestOf(newKey), to.certificate
	for k, v := range change {
		env[k] = v
	}
	for k, v := range env {
		j.env = append(j.env, k+"="+v)
	}
	return j
}

func (j *jobRun) command(word string, log io.Writer) *exec.Cmd {
	c := exec.Command("bash", "scripts/one-certificate.sh", word)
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
	if log.String() != want || c.ProcessState.ExitCode() != code {
		t.Errorf("%s: exit code %d, not %d. It says:\n%s\nnot:\n%s", word, c.ProcessState.ExitCode(), code, log.String(), want)
	}
}

// opened locks what came out, and opens it as the guide says.
func (j *jobRun) opened(t *testing.T) map[string]string {
	t.Helper()
	j.private(t)
	j.says(t, "lock", "", 0)
	j.private(t)
	if left, _ := filepath.Glob(filepath.Join(j.temp, "*")); len(left) != 3 { // the program, the receiver's certificate, and the locked file
		t.Errorf("this lies open after it is locked: %v", left)
	}
	locked, key := filepath.Join(j.temp, "one-certificate.cms"), filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(key, []byte(j.to.key), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"Some Person", "MARKER", "Certificates of the team", "CERT0", "dry run"} {
		if bytes.Contains(must(os.ReadFile(locked)), []byte(m)) {
			t.Errorf("the public artifact holds %q", m)
		}
	}
	plain, err := exec.Command("openssl", "cms", "-decrypt", "-binary", "-inform", "DER", "-in", locked, "-inkey", key).Output()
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
		if h.Typeflag == tar.TypeReg {
			found[strings.TrimPrefix(h.Name, "result/")] = string(must(io.ReadAll(r)))
		}
	}
	for name, content := range found {
		if strings.Contains(content, testKeyID) || strings.Contains(content, testIssuer) || strings.Contains(content, "PRIVATE KEY") {
			t.Errorf("%s holds a key", name)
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
		if info := must(d.Info()); info.Mode().Perm()&0o077 != 0 {
			t.Errorf("others can read %s: %v", d.Name(), info.Mode())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWhatTheJobSays(t *testing.T) {
	to, a := newReceiver(3072, time.Hour), newApple(t)
	request := requestOf(newKey)
	for _, c := range []struct {
		name, make, answer, want string
		code                     int
		file, text               string // in what came out
	}{
		{"look", "false", "", "looked: exit 0\n", 0, "onecert/apple-says.txt", "Certificates of the team before this run: 3"},
		{"Apple refuses", "true", denied, "ordered: exit 1\n", 1, "onecert/apple-says.txt", "The API key of Some Person does not allow MARKER"},
		{"nobody knows", "true", busy, "ordered: exit 3\n", 3, "errors.txt", "nobody can say whether a certificate was made"},
		{"make", "true", "", "ordered: exit 0\n", 0, "output.txt", "certificates made: 1"},
		{"make again", "true", "", "ordered: exit 1\n", 1, "errors.txt", "a certificate with the key of this request is there already"},
	} {
		if c.answer != "" {
			a.answers["POST"] = []string{c.answer}
		}
		j := newJob(t, to, a, map[string]string{"MAKE": c.make, "ONECERT_REQUEST": request})
		j.says(t, "run", c.want, c.code)
		if _, err := os.Stat(filepath.Join(j.temp, "request.pem")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the request is still there: %v", c.name, err)
		}
		got := j.opened(t)
		if !strings.Contains(got[c.file], c.text) {
			t.Errorf("%s: %s does not say %q: %v", c.name, c.file, c.text, got)
		}
		if !strings.Contains(got["output.txt"], "SHA-256 of its public key: "+sumOf(newKey)+"\n") {
			t.Errorf("%s: the locked file does not say which request it was: %q", c.name, got["output.txt"])
		}
		if there := (result{files: map[string]string{certificateFile: got["onecert/"+certificateFile]}}).isFor(newKey); there != strings.HasPrefix(c.name, "make") {
			t.Errorf("%s: the certificate is there: %v", c.name, there)
		}
	}
	if a.made != 1 || a.orders() != 3 {
		t.Errorf("made %d with %d orders", a.made, a.orders())
	}
	// Made and not written: with a full disk there may be no locked file either, only this line.
	full, temp := newApple(t), make(chan string, 1)
	j := newJob(t, to, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if err := os.Mkdir(filepath.Join(<-temp, "result", "onecert", certificateFile), 0o700); err != nil {
				t.Error(err)
			}
		}
		full.ServeHTTP(w, r)
	}), map[string]string{"MAKE": "true"})
	temp <- j.temp
	if j.says(t, "run", "ordered: exit 4\n", 4); full.made != 1 {
		t.Errorf("made %d", full.made)
	}
}

const (
	asking = "Ask whether one was ordered" // the step of the workflow
	reRun  = "This is a re-run, and it does nothing. Start the workflow anew, and first without make. It stopped before the first call to Apple.\n"
)

// Apple's list may be late. So before an order GitHub has to say that no earlier run has come that far
// within a day, and whatever is not a clear answer ends the job.
func TestNoSecondOrderWithinADay(t *testing.T) {
	const earlier = "An earlier run has sent an order within the last day, or may have, so this one sends none. Start it without make: that says whether the certificate is there. It stopped before the first call to Apple.\n"
	const unclear = "GitHub does not say clearly whether an earlier run has sent an order, so this one sends none. It stopped before the first call to Apple.\n"
	run := func(id int, ago time.Duration) string {
		at := time.Now().Add(-ago).UTC().Format(time.RFC3339)
		return fmt.Sprintf(`{"id":%d,"created_at":%q,"updated_at":%q}`, id, at, at)
	}
	list := func(total int, runs ...string) string { // the newest first, with the numbers that GitHub gives
		runs = slices.Clone(runs)
		for i := range runs {
			runs[i] = strings.Replace(runs[i], "{", fmt.Sprintf(`{"run_number":%d,`, total-i), 1)
		}
		return fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, total, strings.Join(runs, ","))
	}
	job := func(conclusion, asked string) string {
		return fmt.Sprintf(`{"conclusion":%q,"steps":[{"name":"Test and build","conclusion":"success"},{"name":%q,"conclusion":%s}]}`, conclusion, asking, asked)
	}
	jobs := func(total int, jobs ...string) string {
		return fmt.Sprintf(`{"total_count":%d,"jobs":[%s]}`, total, strings.Join(jobs, ","))
	}
	const skipped, failed, passed = `"skipped"`, `"failure"`, `"success"`
	me, one := run(9, 0), run(8, time.Hour)
	both, full, old := list(2, me, one), []string{me}, []string{me}
	for id := range 99 {
		full, old = append(full, run(100+id, time.Hour)), append(old, run(100+id, 25*time.Hour))
	}
	look, order := jobs(1, job("success", skipped)), jobs(1, job("success", passed))
	for name, c := range map[string]struct{ runs, jobs, want string }{
		"the first run of all":              {list(1, me), "", ""},
		"a look before":                     {both, look, ""},
		"one that has failed before it":     {both, jobs(1, job("failure", skipped)), ""},
		"one that was refused itself":       {both, jobs(1, job("failure", failed)), ""},
		"one on another branch":             {both, jobs(1, `{"conclusion":"skipped","steps":[]}`), ""},
		"an order two days ago":             {list(2, me, run(8, 48*time.Hour)), order, ""},
		"many old ones":                     {list(300, old...), order, ""},
		"an order":                          {both, order, earlier},
		"an order that ended badly":         {both, jobs(1, job("failure", passed)), earlier},
		"an order 23 hours ago":             {list(2, me, run(8, 23*time.Hour)), order, earlier},
		"an order, and then a re-run":       {both, jobs(2, job("failure", failed), job("failure", passed)), earlier},
		"an order before a look":            {list(3, me, run(7, 0), one), order, earlier},
		"one that was ended in the middle":  {both, jobs(1, job("cancelled", `"cancelled"`)), earlier},
		"one that still asks":               {both, jobs(1, job("", "null")), earlier},
		"one whose steps are not there":     {both, jobs(1, `{"conclusion":"cancelled","steps":[]}`), earlier},
		"a step with another name":          {both, jobs(1, strings.Replace(job("success", skipped), asking, "Ask", 1)), earlier},
		"a run of this day is deleted":      {strings.Replace(both, `"run_number":2`, `"run_number":3`, 1), look, unclear},
		"the only one before is deleted":    {strings.Replace(list(1, me), `"run_number":1`, `"run_number":2`, 1), "", unclear},
		"one is deleted, of long ago":       {strings.Replace(list(5, me, run(8, 48*time.Hour)), `"total_count":5`, `"total_count":2`, 1), order, ""},
		"runs without a number":             {strings.ReplaceAll(both, `"run_number"`, `"number"`), look, unclear},
		"this run two times":                {list(2, me, me), look, unclear},
		"no answer":                         {"500 ", "", unclear},
		"not allowed":                       {`403 {"message":"MARKER"}`, "", unclear},
		"another address":                   {"302 " + list(1, me), "", unclear},
		"an answer without a word":          {"200 ", "", unclear},
		"a page":                            {"200 <html>", "", unclear},
		"something else":                    {"{}", "", unclear},
		"half a list":                       {list(1, me)[:30], "", unclear},
		"a list without this run":           {list(1, one), look, unclear},
		"a list without anything":           {list(0), "", unclear},
		"a list that lacks one":             {list(3, me, one), look, unclear},
		"a list without times":              {list(2, me, `{"id":8}`), look, unclear},
		"more than one page within the day": {list(300, full...), look, unclear},
		"no answer about the run":           {both, "500 ", unclear},
		"a run without a word":              {both, "200 ", unclear},
		"a run without jobs":                {both, jobs(0), unclear},
		"a run that lacks one":              {both, jobs(2, job("success", skipped)), unclear},
		"a job without steps":               {both, jobs(1, `{"conclusion":"success"}`), unclear},
	} {
		var asked []string
		j, output := askingJob(t, func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.Method+" "+strings.TrimPrefix(r.URL.String(), "/repos/OWNER/REPOSITORY/actions/"))
			answer := c.runs
			if strings.HasPrefix(r.URL.Path, "/repos/OWNER/REPOSITORY/actions/runs/") {
				if answer = c.jobs; name == "an order before a look" && !strings.Contains(r.URL.Path, "/8/") {
					answer = look
				}
			}
			if r.Header.Get("Authorization") != "Bearer TOKEN" {
				answer = "401 "
			}
			if code, body, is := strings.Cut(answer, " "); is && len(code) == 3 {
				w.WriteHeader(must(strconv.Atoi(code)))
				answer = body
			}
			_, _ = io.WriteString(w, answer)
		}, nil)
		code, word := 2, ""
		if c.want == "" {
			code, word = 0, "none=yes\n"
		}
		t.Run(name, func(t *testing.T) {
			j.says(t, "ask", c.want, code)
			if got := string(must(os.ReadFile(output))); got != word {
				t.Errorf("it tells the next step %q", got)
			}
			if _, err := os.Stat(filepath.Join(j.temp, "request.pem")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the request is still there: %v", err)
			}
			if len(asked) == 0 || asked[0] != "GET workflows/one-certificate.yml/runs?per_page=100" ||
				len(asked) > 1 && !regexp.MustCompile(`^GET runs/\d+/jobs\?filter=all&per_page=100$`).MatchString(asked[len(asked)-1]) {
				t.Errorf("it asks %q", asked)
			}
		})
	}
	// Whatever is missing, there is no order, and the locked file has no token.
	for change, want := range map[[2]string]string{
		{"GITHUB_RUN_ATTEMPT", "2"}:              reRun,
		{"GITHUB_RUN_ATTEMPT", ""}:               reRun,
		{"GITHUB_TOKEN", ""}:                     unclear,
		{"GITHUB_RUN_ID", "MARKER"}:              unclear,
		{"GITHUB_API_URL", "http://127.0.0.1:1"}: unclear, // nobody is there
	} {
		j, output := askingJob(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, list(1, me)) }, map[string]string{change[0]: change[1]})
		j.says(t, "ask", want, 2)
		if got := j.opened(t); len(must(os.ReadFile(output))) > 0 || strings.Contains(fmt.Sprint(got), "TOKEN\n") || strings.Contains(fmt.Sprint(got), "Bearer") {
			t.Errorf("%v: %q", change, got)
		}
	}
}

// Whoever orders gives the sum that the look has printed. A wrong one, and what else can be seen to be
// wrong, ends the job before it asks GitHub: from there on it counts as an order for a day.
func TestTheJobWantsTheSum(t *testing.T) {
	const before = "It stopped before the first call to Apple.\n"
	const wrong = "The input sum is missing, or it is not that of the request in the secret. Read the look first. " + before
	nobody := func(http.ResponseWriter, *http.Request) { t.Error("GitHub was asked") }
	for change, want := range map[[2]string]string{
		{"SUM", ""}:                     wrong,
		{"SUM", sumOf(oldKey)}:          wrong,
		{"SUM", "MARKER"}:               wrong,
		{"ONECERT_REQUEST", "MARKER"}:   wrong,
		{"ONECERT_REQUEST", ""}:         "The secret ONECERT_REQUEST is missing. " + before,
		{"ONECERT_REQUEST", p8(newKey)}: "The secret ONECERT_REQUEST holds a private key. Take it out, and make a new pair. " + before,
		{"ADHOC_RECIPIENT", ""}:         "The variable ADHOC_RECIPIENT is missing. " + before,
	} {
		j, output := askingJob(t, nobody, map[string]string{change[0]: change[1]})
		j.says(t, "ask", want, 2)
		if len(must(os.ReadFile(output))) > 0 {
			t.Errorf("%v: it lets the order go on", change)
		}
	}
	// The step that orders does not rely on that.
	a := newApple(t)
	for _, sum := range []string{"", sumOf(oldKey)} {
		j := newJob(t, newReceiver(2048, time.Hour), a, map[string]string{"MAKE": "true", "SUM": sum})
		if j.says(t, "run", "ordered: exit 2\n", 2); !strings.Contains(j.opened(t)["errors.txt"], "--sum is missing") || len(a.requests) > 0 {
			t.Errorf("%q: Apple was asked %d times", sum, len(a.requests))
		}
	}
}

// askingJob is a job that can ask a stand-in for GitHub, and the file in which it tells the next step.
func askingJob(t *testing.T, gitHub http.HandlerFunc, change map[string]string) (*jobRun, string) {
	t.Helper()
	server, output := httptest.NewServer(gitHub), filepath.Join(t.TempDir(), "output")
	t.Cleanup(server.Close)
	if err := os.WriteFile(output, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"GITHUB_API_URL": server.URL, "GITHUB_REPOSITORY": "OWNER/REPOSITORY", "GITHUB_RUN_ID": "9", "GITHUB_TOKEN": "TOKEN", "GITHUB_OUTPUT": output}
	for k, v := range change {
		env[k] = v
	}
	return newJob(t, newReceiver(2048, time.Hour), newApple(t), env), output
}

// Without a request, or without somebody who can open the artifact, nobody asks Apple.
func TestTheJobStopsBeforeApple(t *testing.T) {
	good, a := newReceiver(2048, time.Hour), newApple(t)
	const stopped, nothing = "It stopped before the first call to Apple.\n", "Nothing is locked, so there is no artifact.\n"
	const none = "The variable ADHOC_RECIPIENT is not one certificate that openssl can encrypt for, still valid, with a strong key. "
	for value, want := range map[string]string{
		"":                                       "The variable ADHOC_RECIPIENT is missing. ",
		"MARKER":                                 none,
		good.certificate + good.certificate:      none,
		newReceiver(1024, time.Hour).certificate: none,
		newReceiver(2048, -time.Hour).certificate:   none,
		good.certificate + newReceiver(1024, 1).key: "The variable ADHOC_RECIPIENT holds a private key, and now this log does, too. Make a new pair. ",
	} {
		j := newJob(t, good, a, map[string]string{"MAKE": "true", "ADHOC_RECIPIENT": value})
		j.says(t, "run", want+stopped, 2)
		j.says(t, "lock", want+nothing, 1)
		if _, err := os.Stat(filepath.Join(j.temp, "one-certificate.cms")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("there is an artifact all the same: %v", err)
		}
	}
	for change, want := range map[[2]string]string{
		{"ONECERT_REQUEST", ""}:                             "The secret ONECERT_REQUEST is missing. " + stopped,
		{"ONECERT_REQUEST", requestOf(newKey) + p8(newKey)}: "The secret ONECERT_REQUEST holds a private key. Take it out, and make a new pair. " + stopped,
		{"ONECERT_REQUEST", "MARKER"}:                       "looked: exit 2\n",
		{"MAKE", ""}:                                        stopped,
		{"GITHUB_RUN_ATTEMPT", "2"}:                         reRun,
		{"GITHUB_RUN_ATTEMPT", ""}:                          reRun,
		{"MAKE", "MARKER"}:                                  stopped,
		{keyName, ""}:                                       "looked: exit 2\n",
	} {
		j := newJob(t, good, a, map[string]string{change[0]: change[1]})
		j.says(t, "run", want, 2)
		if strings.Contains(change[1], "PRIVATE KEY") {
			if _, err := os.Stat(filepath.Join(j.temp, "request.pem")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the private key was written to a disk: %v", err)
			}
		}
		if got := j.opened(t); strings.HasSuffix(want, stopped) != strings.Contains(got["shell.txt"], "The program was not started.") {
			t.Errorf("%v: %v", change, got)
		}
	}
	newJob(t, good, a, nil).says(t, "make", "The first word is ask, run or lock.\n", 2)
	for _, asked := range []string{"", "no"} {
		j := newJob(t, good, a, map[string]string{"MAKE": "true", "NONE_BEFORE": asked})
		j.says(t, "run", "Nobody has asked GitHub whether an earlier run has sent an order, so this one sends none. "+stopped, 2)
	}
	if len(a.requests) > 0 {
		t.Errorf("Apple was asked %d times", len(a.requests))
	}
}

// GitHub ends a step that is cancelled or takes too long with a signal to the script: SIGINT, and
// SIGTERM if it is still there after some seconds.
func TestTheJobIsCancelled(t *testing.T) {
	to := newReceiver(2048, time.Hour)
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGKILL} {
		a := newApple(t)
		inTheMiddle, over := make(chan int), make(chan struct{})
		j := newJob(t, to, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				a.ServeHTTP(w, r)
				return
			}
			a.ServeHTTP(httptest.NewRecorder(), r) // it is made, and the answer does not come
			_, _ = io.Copy(io.Discard, r.Body)
			inTheMiddle <- must(strconv.Atoi(r.Header.Get("Process")))
			<-over
		}), map[string]string{"MAKE": "true", lateEnd: map[bool]string{true: "1500ms"}[s == syscall.SIGINT]})
		var log bytes.Buffer
		c := j.command("run", &log)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		process := <-inTheMiddle
		want, ended := "ordered: exit 3\n", c.Process
		if s == syscall.SIGKILL { // the program is gone without a word
			want, ended = "ordered: exit 137\n", must(os.FindProcess(process))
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
		if took := time.Since(start); took > 5*time.Second || log.String() != want { // GitHub waits 7.5 seconds
			t.Errorf("%v: it took %v and says %q", s, took, log.String())
		}
		got := j.opened(t)
		if kept := "nobody can say whether a certificate was made"; s != syscall.SIGKILL &&
			(!strings.Contains(got["errors.txt"], kept) || !strings.Contains(got["onecert/apple-says.txt"], kept)) {
			t.Errorf("%v: the account is not kept: %v", s, got)
		}
		if s == syscall.SIGKILL && got["onecert/apple-says.txt"] != "the order goes out now\n" {
			t.Errorf("%v: the folder does not say that the order went out: %v", s, got)
		}
		if a.made != 1 || a.orders() != 1 {
			t.Errorf("%v: made %d with %d orders", s, a.made, a.orders())
		}
	}
}

// Ctrl-C, a stop from outside and a closed terminal end the run, and not the program.
func TestWhatEndsARun(t *testing.T) {
	t.Cleanup(func() { signal.Reset(syscall.SIGPIPE) })
	self := must(os.FindProcess(os.Getpid()))
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		ctx, stop := untilEnded()
		if err := self.Signal(s); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Errorf("%v does not end the run", s)
		}
		stop()
	}
}

// With "| tee log" Ctrl-C ends tee as well. The first line after that must not end the program.
func TestOutputThatGoesNowhere(t *testing.T) {
	if os.Getenv("ONECERT_TEST_CHILD") != "" {
		_, stop := untilEnded()
		defer stop()
		_, err := fmt.Println("certificates made: 1")
		_, _ = fmt.Fprintf(os.Stderr, "still here, error %v\n", err != nil)
		os.Exit(0)
	}
	from, to, err := os.Pipe()
	if err = errors.Join(err, from.Close()); err != nil {
		t.Fatal(err)
	}
	var errs strings.Builder
	child := exec.Command(os.Args[0], "-test.run=^TestOutputThatGoesNowhere$")
	child.Env, child.Stdout, child.Stderr = append(os.Environ(), "ONECERT_TEST_CHILD=1"), to, &errs
	err = child.Run()
	_ = to.Close()
	if err != nil || errs.String() != "still here, error true\n" {
		t.Errorf("%v: %q", err, errs.String())
	}
}

// What the workflow may do, line by line: there is no reader of YAML in the standard library.
func TestTheWorkflowIsNarrow(t *testing.T) {
	text := regexp.MustCompile(`(?m)(^|\s+)#.*$`).ReplaceAllString(string(must(os.ReadFile("../../.github/workflows/one-certificate.yml"))), "")
	for what, want := range map[string]int{
		"\non:\n  workflow_dispatch:\n    inputs:\n      make:\n":       1,
		"\n        type: boolean\n        default: false\n      sum:\n": 1,
		"\n        type: string\n        default: ''\n\npermissions:\n  actions: read\n  contents: read\n\nconcurrency:\n  group: one-certificate\n  cancel-in-progress: false\n\njobs:\n": 1,
		"permissions:": 1,
		"\n    if: github.ref == 'refs/heads/main'\n": 1,
		"\n    timeout-minutes: 15\n":                 1,
		"\n    runs-on: ubuntu-24.04\n":               1,
		"persist-credentials: false":                  1,
		"cache: false":                                1,
		"cache:\n":                                    0,
		"continue-on-error":                           0,
		"secrets.":                                    5,
		"vars.":                                       3,
		"\n        if: always()\n":                    2,
		"          path: ${{ runner.temp }}/one-certificate.cms\n          if-no-files-found: error\n": 1,
		"\n      - name: " + asking + "\n        id: asked\n        if: inputs.make\n        timeout-minutes: 2\n        env:\n          GITHUB_TOKEN: ${{ github.token }}\n          SUM: ${{ inputs.sum }}\n" +
			"          ONECERT_REQUEST: ${{ secrets.ONECERT_REQUEST }}\n          ADHOC_RECIPIENT: ${{ vars.ADHOC_RECIPIENT }}\n" +
			"        run: exec bash scripts/one-certificate.sh ask\n\n      - name: Look, or order\n": 1,
		"\n          MAKE: ${{ inputs.make }}\n          SUM: ${{ inputs.sum }}\n          NONE_BEFORE: ${{ steps.asked.outputs.none }}\n": 1,
		"\n        run: exec bash scripts/one-certificate.sh run\n":                                                                        1,
		"\n        run: exec bash scripts/one-certificate.sh lock\n":                                                                       1,
		"\n        timeout-minutes: 10\n":                                                                                                  1, // or the last two steps have no time, and nothing is kept
		"\n        run: go test -short -count=1 ./... && go build ":                                                                        1,
		"\n          retention-days: 3\n":                                                                                                  1,
		"run: ":                                                                                                                            4,
	} {
		if n := strings.Count(text, what); n != want {
			t.Errorf("%q is there %d times, not %d", what, n, want)
		}
	}
	if !strings.Contains(string(must(os.ReadFile("../../.github/workflows/cli-ci.yml"))), "\n        folder: [cmd/adhoc, cmd/onecert, cmd/deviceoff, cmd/testflight, images/ai-sound, images/ai-mac/transcribe-server]\n") {
		t.Error("cli-ci does not run these tests")
	}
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
