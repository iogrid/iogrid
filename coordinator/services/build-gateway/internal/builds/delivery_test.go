package builds_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// The tests of ADR 0003. They use restartEnv, so with the integration tag they run
// on Postgres, and every call of gateway() is a pod that remembers nothing.

var testSealer = mustSealer("0123456789abcdef0123456789abcdef")

func mustSealer(key string) *builds.Sealer {
	s, err := builds.NewSealer(key)
	if err != nil {
		panic(err)
	}
	return s
}

var bg = context.Background()

func sumOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func uploadRequest() builds.SubmitRequest {
	return builds.SubmitRequest{Source: builds.SourceUpload, BuildCommand: "make", ArtifactPaths: []string{"build/*.ipa"}}
}

func (e *restartEnv) submitted(t *testing.T, req builds.SubmitRequest) *builds.Build {
	t.Helper()
	b, err := e.gateway().Submit(bg, "ws-1", "u-1", "free", req)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *restartEnv) stored(t *testing.T, id string) *builds.Build {
	t.Helper()
	b, err := e.store.GetByIDInternal(bg, id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *restartEnv) report(t *testing.T, id string, st builds.Status, exitCode int32) *builds.Build {
	t.Helper()
	b, err := e.gateway().UpdateStatus(bg, id, st, "", "mac-1", exitCode)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *restartEnv) result(id, name, content string, round int) error {
	from := builds.Origin{Round: round, ProviderID: fmt.Sprint("mac-", round+1), AttemptID: fmt.Sprint("attempt-", round+1)}
	_, err := e.gateway().PutResult(bg, id, name, sumOf(content), -1, from, strings.NewReader(content))
	return err
}

func read(t *testing.T, f io.ReadCloser) string {
	t.Helper()
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (e *restartEnv) log(t *testing.T, id string) string {
	t.Helper()
	lines, err := e.gateway().Logs(bg, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, l := range lines {
		out.WriteString(l.Text + "\n")
	}
	return out.String()
}

func TestUpload_BuildIsQueuedOnlyWithItsSource(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	if b.Status != builds.StatusAwaitingSource || len(e.disp.Submissions()) != 0 {
		t.Fatalf("build %s, %d submissions before the source is there", b.Status, len(e.disp.Submissions()))
	}
	if _, err := e.gateway().PutSource(bg, "ws-2", b.ID, sumOf("x"), -1, strings.NewReader("x")); err == nil {
		t.Fatal("another customer could send the source")
	}
	got, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("the code"), -1, strings.NewReader("the code"))
	if err != nil || got.Status != builds.StatusDispatched || got.SourceSize != 8 {
		t.Fatalf("%+v, %v", got, err)
	}
	subs := e.disp.Submissions()
	if len(subs) != 1 || !subs[0].Upload || !subs[0].NeedsTrustedMac || subs[0].GitURL != "" {
		t.Fatalf("submissions = %+v", subs)
	}
	// The answer got lost, and the customer sends it again.
	if got, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("the code"), -1, strings.NewReader("the code")); err != nil || got.ID != b.ID {
		t.Fatalf("sent again: %v", err)
	}
	if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("other code"), -1, strings.NewReader("other code")); !errors.Is(err, builds.ErrOtherSource) {
		t.Fatalf("another source: %v", err)
	}
	if n := len(e.disp.Submissions()); n != 1 {
		t.Fatalf("submitted %d times", n)
	}
	_, f, err := e.gateway().OpenSource(bg, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s := read(t, f); s != "the code" {
		t.Fatalf("the Mac gets %q", s)
	}
	// It is private code: gone with the end of the build.
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.report(t, b.ID, builds.StatusFailed, 1)
	if keys := e.files.Keys(""); len(keys) != 0 || e.stored(t, b.ID).SourceKey != "" {
		t.Fatalf("left in the store: %v", keys)
	}
	if _, _, err := e.gateway().OpenSource(bg, b.ID); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("the source after the end: %v", err)
	}
}

// A file that did not arrive whole must not be taken for the whole file.
func TestUpload_DamagedFilesAreRefused(t *testing.T) {
	good := "the code"
	for name, c := range map[string]struct {
		sum  string
		body io.Reader
		want error
	}{
		"other content":        {sumOf("something else"), strings.NewReader(good), builds.ErrChecksum},
		"a part is missing":    {sumOf(good), strings.NewReader(good[:4]), builds.ErrChecksum},
		"the sender is gone":   {sumOf(good), io.MultiReader(strings.NewReader(good[:4]), iotest.ErrReader(io.ErrUnexpectedEOF)), builds.ErrBrokenOff},
		"the sender is silent": {sumOf(good), io.MultiReader(strings.NewReader(good), iotest.ErrReader(errors.New("i/o timeout"))), builds.ErrBrokenOff},
		"too large":            {sumOf(good), io.LimitReader(zeros{}, 1<<20+1), builds.ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			b := e.submitted(t, uploadRequest())
			if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, c.sum, -1, c.body); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if got := e.stored(t, b.ID); got.Status != builds.StatusAwaitingSource || len(e.files.Keys("")) != 0 {
				t.Fatalf("build %s, stored %v", got.Status, e.files.Keys(""))
			}
			if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf(good), -1, strings.NewReader(good)); err != nil {
				t.Fatalf("and then the right one: %v", err)
			}
		})
	}
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	var ve *builds.ErrValidation
	if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, "", -1, strings.NewReader(good)); !errors.As(err, &ve) {
		t.Fatalf("without a checksum: %v", err)
	}
}

// blocked is a sender who stands still until end is closed, and then goes away.
type blocked struct {
	begun, end chan struct{}
	once       sync.Once
}

func newBlocked() *blocked { return &blocked{begun: make(chan struct{}), end: make(chan struct{})} }

func (b *blocked) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.begun) })
	<-b.end
	return 0, io.ErrUnexpectedEOF
}

// One customer, or one build, with many slow transfers must not keep all others waiting.
func TestTransfers_NobodyTakesAllPlaces(t *testing.T) {
	for what, send := range map[string]func(e *restartEnv, pod *builds.Service, owner string, body io.Reader) error{
		"sources of a customer": func(e *restartEnv, pod *builds.Service, owner string, body io.Reader) error {
			b, err := pod.Submit(bg, owner, "u-1", "free", uploadRequest())
			if err == nil {
				_, err = pod.PutSource(bg, owner, b.ID, sumOf("x"), -1, body)
			}
			return err
		},
		"results of a customer": func(e *restartEnv, pod *builds.Service, owner string, body io.Reader) error {
			b, err := pod.Submit(bg, owner, "u-1", "free", validSubmit())
			if err == nil {
				_, err = pod.PutResult(bg, b.ID, "App.txt", sumOf("x"), -1, builds.Origin{}, body)
			}
			return err
		},
	} {
		t.Run(what, func(t *testing.T) {
			e := newRestartEnv(t)
			one, other := "ws-1", "ws-2"
			pod := e.gateway()
			var wg sync.WaitGroup
			slow := []*blocked{newBlocked(), newBlocked(), newBlocked()}
			for _, body := range slow {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := send(e, pod, one, body); !errors.Is(err, builds.ErrBrokenOff) {
						t.Errorf("a slow one: %v", err)
					}
				}()
				<-body.begun
			}
			if err := send(e, pod, one, strings.NewReader("x")); !errors.Is(err, builds.ErrBusy) {
				t.Errorf("a fourth one of the same: %v", err)
			}
			if err := send(e, pod, other, strings.NewReader("x")); err != nil {
				t.Errorf("one of another: %v", err)
			}
			for _, body := range slow {
				close(body.end)
			}
			wg.Wait()
			if err := send(e, pod, one, strings.NewReader("x")); err != nil {
				t.Errorf("when the slow ones are over: %v", err)
			}
		})
	}
}

// slow is a sender of perSecond bytes a second.
type slow struct {
	io.Reader
	clock     *fakeClock
	perSecond int
}

func (s slow) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	s.clock.Advance(time.Duration(n) * time.Second / time.Duration(s.perSecond))
	return n, err
}

// A sender who trickles keeps a place for hours, and is not silent.
func TestTransfers_TooSlowIsCutOff(t *testing.T) {
	code := strings.Repeat("x", 1<<20)
	for perSecond, want := range map[int]error{10 << 10: builds.ErrBrokenOff, 30 << 10: nil, 1 << 20: nil} {
		e := newRestartEnv(t)
		b := e.submitted(t, uploadRequest())
		start := e.clock.Now()
		_, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf(code), -1, slow{strings.NewReader(code), e.clock, perSecond})
		if !errors.Is(err, want) {
			t.Fatalf("%d bytes a second: %v, want %v", perSecond, err, want)
		}
		if took := e.clock.Now().Sub(start); want != nil && took > 90*time.Second {
			t.Fatalf("cut off only after %s", took)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// The same source, sent twice at the same time, starts one build.
func TestUpload_SentTwiceAtOnce(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	var wg sync.WaitGroup
	for range 4 {
		pod := e.gateway()
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := pod.PutSource(bg, "ws-1", b.ID, sumOf("code"), -1, strings.NewReader("code")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n, keys := len(e.disp.Submissions()), e.files.Keys(""); n != 1 || len(keys) != 1 {
		t.Fatalf("submitted %d times, stored %v", n, keys)
	}
}

func TestUpload_BuildWithoutSourceEnds(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	e.clock.Advance(50 * time.Minute)
	// A slow upload that breaks off: the time counts from its start.
	_, _ = e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("x"), -1, iotest.ErrReader(errors.New("gone")))
	e.clock.Advance(50 * time.Minute)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusAwaitingSource {
		t.Fatalf("ended after 50 minutes: %s", got.StatusNote)
	}
	e.clock.Advance(11 * time.Minute)
	got := e.reconcile(t, b.ID)
	if got.Status != builds.StatusRejected || !strings.Contains(got.StatusNote, "source") {
		t.Fatalf("build = %s (%s)", got.Status, got.StatusNote)
	}
	if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("x"), -1, strings.NewReader("x")); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("the source after the end: %v", err)
	}
	if len(e.disp.Submissions()) != 0 {
		t.Fatal("it was submitted")
	}
	e.wantCharged(t, b.ID, 0)
}

// The pod is stopped in the middle of an upload: the object is, or will be, in the
// store, and nobody has noted that. The private code must go all the same.
func TestUpload_NothingIsLeftOfOneThatBrokeOff(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	left := func(name string) {
		t.Helper()
		if err := e.files.Put(bg, "builds/"+b.ID+"/source/"+name, "application/gzip", strings.NewReader("the code")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("x"), -1, iotest.ErrReader(errors.New("gone"))); !errors.Is(err, builds.ErrBrokenOff) {
		t.Fatal(err)
	}
	left("one.tar.gz")
	if _, err := e.gateway().Cancel(bg, "ws-1", b.ID, "customer"); err != nil {
		t.Fatal(err)
	}
	if keys := e.files.Keys(""); len(keys) != 0 {
		t.Fatalf("left after the end of the build: %v", keys)
	}
	left("another.tar.gz") // its upload was still under way
	e.clock.Advance(56 * time.Minute)
	if got := e.reconcile(t, b.ID); len(e.files.Keys("")) != 0 || got.SourceKey != "" {
		t.Fatalf("left when no upload can be under way any more: %v", e.files.Keys(""))
	}
	if open, err := e.store.ListOpen(bg); err != nil || len(open) != 0 {
		t.Fatalf("looked at for ever: %v, %v", open, err)
	}
}

func TestCancel_BeforeTheSource(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	if got, err := e.gateway().Cancel(bg, "ws-1", b.ID, "customer"); err != nil || got.Status != builds.StatusCancelled {
		t.Fatalf("%+v, %v", got, err)
	}
}

func secretRequest() builds.SubmitRequest {
	req := validSubmit()
	req.EnvVars = map[string]string{"FLAVOUR": "vanilla"}
	req.Secrets = map[string]string{"TOKEN": "t0ps3cret", "KEY_FILE": "-----BEGIN-----\nbase64line\n-----END-----\n"}
	req.SigningTeamID = "TEAM123456"
	return req
}

func TestSecrets_ReachTheMacAndNobodyElse(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, secretRequest())
	hidden := func(what string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"t0ps3cret", "base64line"} {
			if bytes.Contains(raw, []byte(s)) {
				t.Errorf("%s shows a secret: %s", what, raw)
			}
		}
	}
	hidden("the answer", e.gateway().Views(bg, b))
	hidden("the submission", e.disp.Submissions())
	sealed, err := e.store.Secrets(bg, b.ID)
	if err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("t0ps3cret")) {
		t.Fatalf("in the database: %q, %v", sealed, err)
	}
	if s := e.disp.Submissions()[0]; !s.NeedsTrustedMac || !s.HasSecrets {
		t.Fatalf("any Mac could get it: %+v", s)
	}

	job, err := e.gateway().Job(bg, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(job.Secrets, secretRequest().Secrets) || job.Env["FLAVOUR"] != "vanilla" || job.Env["IOGRID_SIGNING_TEAM_ID"] != "TEAM123456" {
		t.Fatalf("the Mac gets %+v", job)
	}
	if job.Source != "git" || job.TimeoutSecs != 3600 || job.XcodeVersion != "16.2" || len(job.ArtifactPaths) == 0 {
		t.Fatalf("the Mac gets %+v", job)
	}

	// Whatever the Mac's program lets through is masked here again.
	e.report(t, b.ID, builds.StatusRunning, 0)
	const utf16 = "t\x000\x00p\x00s\x003\x00c\x00r\x00e\x00t\x00" // readable without the zero bytes
	if _, err := e.gateway().AppendLog(bg, b.ID, "stdout", []string{"token=t0ps3cret;", "  base64line", "nul\x00byte \xff", utf16}); err != nil {
		t.Fatal(err)
	}
	if log := e.log(t, b.ID); log != "token=***;\n  ***\nnulbyte \uFFFD\n***\n" {
		t.Fatalf("log = %q", log)
	}
	got, err := e.gateway().UpdateStatus(bg, b.ID, builds.StatusFailed, "curl: bad token t0ps3cret "+utf16, "mac-1", 1)
	if err != nil || got.StatusNote != "curl: bad token *** ***" {
		t.Fatalf("note = %q, %v", got.StatusNote, err)
	}

	// Gone with the end of the build, so nothing can be masked, or handed out, any more.
	if sealed, err := e.store.Secrets(bg, b.ID); err != nil || sealed != nil {
		t.Fatalf("still there: %q, %v", sealed, err)
	}
	if _, err := e.gateway().AppendLog(bg, b.ID, "stdout", []string{"t0ps3cret"}); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("a late line: %v", err)
	}
	if _, err := e.gateway().Job(bg, b.ID); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("the job after the end: %v", err)
	}
	if strings.Contains(e.log(t, b.ID), "t0ps3cret") {
		t.Fatal("the late line was stored")
	}
}

// The operator changed the key while a build with secrets waited.
func TestSecrets_WithAnotherKey(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, secretRequest())
	pod := builds.NewService(builds.Options{
		Store: e.store, Dispatcher: restartDispatcher{e.disp, e}, Storage: e.files, Now: e.clock.Now,
		Sealer: mustSealer(strings.Repeat("z", 32)), Credit: e.credit,
	})
	if _, err := pod.Job(bg, b.ID); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
	if got := e.stored(t, b.ID); got.Status != builds.StatusFailed || !strings.Contains(got.StatusNote, "secrets") || got.SettleDue != nil {
		t.Fatalf("build = %+v", got)
	}
	if c := e.disp.Cancels(); !slices.Contains(c, b.ID) {
		t.Fatal("workloads-svc was not told")
	}
}

func TestSubmit_WhatTheInstallationCannotDo(t *testing.T) {
	e := newRestartEnv(t)
	bare := builds.NewService(builds.Options{Store: e.store, Dispatcher: restartDispatcher{e.disp, e}, Now: e.clock.Now, Credit: e.credit})
	withList := validSubmit()
	withList.ArtifactPaths = []string{"build/*.ipa"}
	for name, c := range map[string]struct {
		req  builds.SubmitRequest
		want error
	}{
		"source without a store":  {uploadRequest(), builds.ErrNoObjectStore},
		"results without a store": {withList, builds.ErrNoObjectStore},
		"secrets without a key":   {secretRequest(), builds.ErrNoSecretsKey},
	} {
		if _, err := bare.Submit(bg, "ws-1", "u-1", "free", c.req); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// What worked before still does, and says that nothing comes back.
	b, err := bare.Submit(bg, "ws-1", "u-1", "free", validSubmit())
	if err != nil || b.Status != builds.StatusDispatched || b.ResultsNote == "" {
		t.Fatalf("%+v, %v", b, err)
	}
}

// workloads-svc chooses the Mac, so it has to know what the build needs.
func TestSubmit_SaysWhatTheBuildNeeds(t *testing.T) {
	with := func(f func(*builds.SubmitRequest)) builds.SubmitRequest {
		req := validSubmit()
		f(&req)
		return req
	}
	secret := func(name string) builds.SubmitRequest {
		return with(func(r *builds.SubmitRequest) { r.Secrets = map[string]string{name: "bcde"} })
	}
	for name, c := range map[string]struct {
		req         builds.SubmitRequest
		trusted, vm bool
		timeout     int
	}{
		"nothing special": {validSubmit(), false, false, 3600},
		"own time limit":  {with(func(r *builds.SubmitRequest) { r.TimeoutSecs = 600 }), false, false, 600},
		"secrets":         {secret("A"), true, false, 3600},
		"certificate":     {secret("IOS_CERTIFICATE_P12"), true, true, 3600},
		"profile":         {secret("IOS_PROVISIONING_PROFILE"), true, true, 3600},
	} {
		e := newRestartEnv(t)
		e.submitted(t, c.req)
		if s := e.disp.Submissions()[0]; s.NeedsTrustedMac != c.trusted || s.NeedsVM != c.vm || s.HasSecrets != c.trusted || s.TimeoutSecs != c.timeout {
			t.Errorf("%s: %+v", name, s)
		}
		// A workloads-svc from before cannot be trusted to observe it.
		e = newRestartEnv(t)
		e.disp.Outdate()
		if b := e.submitted(t, c.req); b.Status != builds.StatusRejected || !slices.Contains(e.disp.Cancels(), b.ID) {
			t.Errorf("%s, old workloads-svc: %s, taken back: %v", name, b.Status, e.disp.Cancels())
		}
	}
}

func TestSubmit_ValidationOfTheNewFields(t *testing.T) {
	e := newRestartEnv(t)
	for name, c := range map[string]struct {
		change func(*builds.SubmitRequest)
		field  string
	}{
		"login in the address": {func(r *builds.SubmitRequest) { r.GitURL = "https://user:pw12345@example.com/x.git" }, "git_url"},
		"ssh address":          {func(r *builds.SubmitRequest) { r.GitURL = "git@example.com:x/y.git" }, "git_url"},
		"option as a ref":      {func(r *builds.SubmitRequest) { r.GitRef = "--upload-pack=x" }, "git_ref"},
		"unknown source":       {func(r *builds.SubmitRequest) { r.Source = "ftp" }, "source"},
		"both sources":         {func(r *builds.SubmitRequest) { r.Source = "upload" }, "source"},
		"name of a variable":   {func(r *builds.SubmitRequest) { r.EnvVars = map[string]string{"A;rm -rf": "x"} }, "env_vars"},
		"name of our demos":    {func(r *builds.SubmitRequest) { r.EnvVars = map[string]string{"DEMO_ID": "pw12345"} }, "env_vars"},
		"reserved secret":      {func(r *builds.SubmitRequest) { r.Secrets = map[string]string{"IOGRID_X": "pw12345"} }, "secrets"},
		"short secret":         {func(r *builds.SubmitRequest) { r.Secrets = map[string]string{"A": "abc"} }, "secrets"},
		"in both": {func(r *builds.SubmitRequest) {
			r.EnvVars, r.Secrets = map[string]string{"A": "pw12345"}, map[string]string{"A": "pw12345"}
		}, "secrets"},
		"too much": {func(r *builds.SubmitRequest) { r.EnvVars = map[string]string{"A": strings.Repeat("x", 257<<10)} }, "env_vars"},
		"too many secrets": {func(r *builds.SubmitRequest) {
			r.Secrets = map[string]string{}
			for i := range 101 {
				r.Secrets[fmt.Sprintf("A%d", i)] = "pw12345"
			}
		}, "secrets"},
		"too many lines":      {func(r *builds.SubmitRequest) { r.Secrets = map[string]string{"A": strings.Repeat("pw12345\n", 1000)} }, "secrets"},
		"too many stars":      {func(r *builds.SubmitRequest) { r.ArtifactPaths = []string{"build/" + strings.Repeat("*a", 17)} }, "artifact_paths"},
		"outside the project": {func(r *builds.SubmitRequest) { r.ArtifactPaths = []string{"../../etc/*"} }, "artifact_paths"},
		"absolute":            {func(r *builds.SubmitRequest) { r.ArtifactPaths = []string{"/etc/passwd"} }, "artifact_paths"},
		"too long a limit":    {func(r *builds.SubmitRequest) { r.TimeoutSecs = 7201 }, "timeout_secs"},
		"too short a limit":   {func(r *builds.SubmitRequest) { r.TimeoutSecs = 59 }, "timeout_secs"},
	} {
		req := validSubmit()
		c.change(&req)
		_, err := e.gateway().Submit(bg, "ws-1", "u-1", "free", req)
		var ve *builds.ErrValidation
		if !errors.As(err, &ve) || ve.Field != c.field {
			t.Errorf("%s: %v, want an error about %s", name, err, c.field)
		} else if strings.Contains(err.Error(), "pw12345") {
			t.Errorf("%s: the error shows the value: %v", name, err)
		}
	}
}

func TestResults_RoundTrip(t *testing.T) {
	e := newRestartEnv(t)
	req := validSubmit()
	req.ArtifactPaths = []string{"build/*.ipa"}
	b := e.submitted(t, req)
	e.report(t, b.ID, builds.StatusRunning, 0)
	if err := e.result(b.ID, "App.txt", "first try", 0); err != nil {
		t.Fatal(err)
	}
	if err := e.result(b.ID, "App.txt", "the app", 0); err != nil { // sent again
		t.Fatal(err)
	}
	if err := e.result(b.ID, "empty.txt", "", 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".hidden", "../up", "a/b", "a b", strings.Repeat("x", 129)} {
		if err := e.result(b.ID, name, "x", 0); err == nil {
			t.Errorf("the name %q was accepted", name)
		}
	}
	e.report(t, b.ID, builds.StatusSucceeded, 0)
	if err := e.result(b.ID, "late.ipa", "x", 0); !errors.Is(err, builds.ErrInvalidTransition) {
		t.Fatalf("after the end: %v", err)
	}
	got := e.gateway().Views(bg, e.stored(t, b.ID))[0]
	if len(got.Artifacts) != 2 || got.ResultsNote != "" || got.ExpiresAt == nil || len(e.files.Keys("")) != 2 {
		t.Fatalf("build = %+v, stored %v", got, e.files.Keys(""))
	}
	a, f, err := e.gateway().OpenResult(bg, "ws-1", b.ID, "App.txt")
	if err != nil {
		t.Fatal(err)
	}
	if s := read(t, f); s != "the app" || a.SHA256 != sumOf("the app") || a.SizeBytes != 7 ||
		a.BuildID != b.ID || a.ProviderID != "mac-1" || a.AttemptID != "attempt-1" {
		t.Fatalf("%q, %+v", s, a)
	}
	if _, _, err := e.gateway().OpenResult(bg, "ws-2", b.ID, "App.txt"); err == nil {
		t.Fatal("another customer could download it")
	}
	if _, _, err := e.gateway().OpenResult(bg, "ws-1", b.ID, "Other.ipa"); !errors.Is(err, builds.ErrNoSuchFile) {
		t.Fatalf("a file that is not there: %v", err)
	}
}

// zipped is an archive of these files: name, content, and once more.
func zipped(t *testing.T, files ...string) string {
	t.Helper()
	var b strings.Builder
	w := zip.NewWriter(&b)
	for i := 0; i < len(files); i += 2 {
		f, err := w.Create(files[i])
		if err == nil {
			_, err = io.WriteString(f, files[i+1])
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// An archive that somebody must not unpack does not become a result. What is wrong with
// one is tested in internal/archive.
func TestResults_ArchivesAreChecked(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.report(t, b.ID, builds.StatusRunning, 0)
	good, twice := zipped(t, "Payload/App.app/App", "x"), zipped(t, "x", "1", "x", "2")
	for _, c := range []struct{ name, content, want string }{
		{"App.ipa", good, ""},
		{"App.zip", good, ""},
		{"App.ipa", twice, archive.Ambiguous}, // the first one stays
		{"B.IPA", twice, archive.Ambiguous},
		{"C.zip", zipped(t, "../x", ""), archive.UnsafePath},
		{"D.ipa", "the app", archive.NotAnApp},
		{"notes.txt", "the app", ""},
	} {
		err := e.result(b.ID, c.name, c.content, 0)
		var p *archive.Problem
		if errors.As(err, &p); (err == nil) != (c.want == "") || p != nil && p.Code != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if got := e.stored(t, b.ID).Artifacts; len(got) != 3 || len(e.files.Keys("")) != 3 {
		t.Errorf("results %+v, stored %v", got, e.files.Keys(""))
	}
}

func TestResults_NoteSaysWhyThereAreNone(t *testing.T) {
	e := newRestartEnv(t)
	explicit := validSubmit()
	explicit.ArtifactPaths = []string{"build/*.ipa"}
	none := validSubmit()
	none.ArtifactPaths = []string{}
	for name, c := range map[string]struct {
		req  builds.SubmitRequest
		want string
	}{
		"nothing matched":        {validSubmit(), "no file"},
		"nothing matched a list": {explicit, "no file"},
		"none wanted":            {none, ""},
	} {
		b := e.submitted(t, c.req)
		e.report(t, b.ID, builds.StatusRunning, 0)
		got := e.report(t, b.ID, builds.StatusSucceeded, 0)
		if c.want == "" && got.ResultsNote != "" || !strings.Contains(got.ResultsNote, c.want) {
			t.Errorf("%s: %q", name, got.ResultsNote)
		}
	}
	b := e.submitted(t, none)
	if err := e.result(b.ID, "App.txt", "x", 0); err == nil {
		t.Error("a file that nobody asked for was stored")
	}
}

// The Mac disappears with the build and another one makes it. What the first one
// did is neither shown nor charged, also if the news comes with the last report.
func TestGivenBack_TheSecondMacStartsAnew(t *testing.T) {
	for _, byReport := range []bool{false, true} {
		e := newRestartEnv(t)
		b := e.submitted(t, validSubmit())
		e.disp.SetState(b.ID, workloadclient.State{Status: "running", StartedAt: e.clock.Now()})
		e.report(t, b.ID, builds.StatusRunning, 0)
		if err := e.result(b.ID, "App.txt", "of the first", 0); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(40 * time.Minute)
		started := e.clock.Now()
		if !byReport {
			e.disp.SetState(b.ID, workloadclient.State{Status: "queued", GivenBack: 1, QueuePosition: 2, WaitingReason: "all Macs are busy"})
			got := e.reconcile(t, b.ID)
			if got.Status != builds.StatusDispatched || got.StartedAt != nil || len(got.Artifacts) != 0 || !strings.Contains(got.StatusNote, "disappeared") {
				t.Fatalf("build = %+v", got)
			}
			if !strings.Contains(e.log(t, b.ID), "disappeared") {
				t.Fatal("the log does not say why it begins again")
			}
			v := e.gateway().Views(bg, got)[0]
			if v.Status != builds.StatusQueued || v.QueuePosition != 2 || v.WaitingReason != "all Macs are busy" {
				t.Fatalf("shown as %s, place %d, %q", v.Status, v.QueuePosition, v.WaitingReason)
			}
			if err := e.result(b.ID, "App.txt", "late, of the first", 0); !errors.Is(err, builds.ErrInvalidTransition) {
				t.Fatalf("the first Mac could still deliver: %v", err)
			}
		}
		e.disp.SetState(b.ID, workloadclient.State{Status: "running", StartedAt: started, GivenBack: 1})
		if !byReport {
			if _, err := e.gateway().UpdateStatus(bg, b.ID, builds.StatusRunning, "", "mac-2", 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.result(b.ID, "App.txt", "of the second", 1); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(5 * time.Minute)
		got, err := e.gateway().UpdateStatus(bg, b.ID, builds.StatusSucceeded, "", "mac-2", 0)
		if err != nil || len(got.Artifacts) != 1 || got.Artifacts[0].SHA256 != sumOf("of the second") ||
			got.Artifacts[0].ProviderID != "mac-2" || got.Artifacts[0].AttemptID != "attempt-2" {
			t.Fatalf("by report=%v: %+v, %v", byReport, got, err)
		}
		if got.ProviderID != "mac-2" {
			t.Fatalf("by report=%v: %s is paid", byReport, got.ProviderID)
		}
		e.wantCharged(t, b.ID, 5)
	}
}

// A Mac sends a file and gives the build back before it began, or loses it because it is
// no longer trusted. Its file is no result, whatever the gateway hears first of the next
// Mac, and is not kept either.
func TestGivenBack_FilesOfAMacThatDidNotBegin(t *testing.T) {
	for _, first := range []string{"running", "a file", "the end"} {
		e := newRestartEnv(t)
		b := e.submitted(t, validSubmit())
		if err := e.result(b.ID, "Update.txt", "of the first", 0); err != nil {
			t.Fatal(err)
		}
		e.disp.SetState(b.ID, workloadclient.State{Status: "running", StartedAt: e.clock.Now(), GivenBack: 1})
		if first == "running" {
			e.report(t, b.ID, builds.StatusRunning, 0)
		}
		want := 0
		if first != "the end" {
			want = 1
			if err := e.result(b.ID, "App.txt", "of the second", 1); err != nil {
				t.Fatal(err)
			}
		}
		e.disp.SetState(b.ID, workloadclient.State{Status: "succeeded", StartedAt: e.clock.Now(), FinishedAt: e.clock.Now(), GivenBack: 1})
		got := e.report(t, b.ID, builds.StatusSucceeded, 0)
		if len(got.Artifacts) != want || want == 1 && got.Artifacts[0].Name != "App.txt" || got.GivenBack != 1 {
			t.Errorf("first %s: results %+v", first, got.Artifacts)
		}
		if keys := e.files.Keys("builds/" + b.ID + "/"); len(keys) != want {
			t.Errorf("first %s: the store has %v", first, keys)
		}
		if strings.Contains(e.log(t, b.ID), "disappeared") {
			t.Errorf("first %s: the log speaks of a Mac that never began", first)
		}
	}
}

// The transfer of a file can take an hour. Meanwhile the Mac loses the build, and it does
// not matter whether the gateway has heard of that.
func TestGivenBack_FileThatArrivesTooLate(t *testing.T) {
	for name, next := range map[string]func(e *restartEnv, id string){
		"nothing yet":              func(*restartEnv, string) {},
		"the report was lost":      func(e *restartEnv, id string) { _ = e.result(id, "App.txt", "of the second", 1) },
		"the next Mac reported":    func(e *restartEnv, id string) { e.report(t, id, builds.StatusRunning, 0) },
		"it was over in the queue": func(e *restartEnv, id string) { e.disp.SetState(id, workloadclient.State{Status: "rejected"}) },
	} {
		e := newRestartEnv(t)
		b := e.submitted(t, validSubmit())
		content := "of the first"
		slow := &hookedReader{Reader: strings.NewReader(content), atEnd: func() {
			e.disp.SetState(b.ID, workloadclient.State{Status: "running", StartedAt: e.clock.Now(), GivenBack: 1})
			next(e, b.ID)
		}}
		from := builds.Origin{ProviderID: "mac-1", AttemptID: "attempt-1"}
		if _, err := e.gateway().PutResult(bg, b.ID, "App.txt", sumOf(content), -1, from, slow); !errors.Is(err, builds.ErrInvalidTransition) {
			t.Errorf("%s: %v", name, err)
		}
		for _, a := range e.stored(t, b.ID).Artifacts {
			if a.SHA256 == sumOf(content) {
				t.Errorf("%s: it is among the results", name)
			}
		}
		if n := len(e.files.Keys("")) - len(e.stored(t, b.ID).Artifacts); n != 0 {
			t.Errorf("%s: %d files were left behind", name, n)
		}
	}
	// If nobody can be asked, the Mac has to send it again.
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.disp.FailLookups(errors.New("away"))
	if err := e.result(b.ID, "App.txt", "x", 0); err == nil || errors.Is(err, builds.ErrInvalidTransition) || len(e.files.Keys("")) != 0 {
		t.Errorf("nobody could be asked: %v, stored %v", err, e.files.Keys(""))
	}
}

// hookedReader calls atEnd once, before it says that it is at the end.
type hookedReader struct {
	io.Reader
	atEnd func()
}

func (r *hookedReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil {
		hook(&r.atEnd)
	}
	return n, err
}

// Who pays, and how much. What workloads-svc says counts, whether
// its report arrives or is read back later.
func TestWhoPays(t *testing.T) {
	const m = time.Minute
	for name, c := range map[string]struct {
		st     workloadclient.State
		begun  bool
		took   time.Duration
		charge int // minutes; 0: nothing
	}{
		"succeeded":                 {workloadclient.State{Status: "succeeded"}, true, 7 * m, 7},
		"failed":                    {workloadclient.State{Status: "failed", ExitCode: 65}, true, 6*m + 1, 7},
		"over at once":              {workloadclient.State{Status: "failed", ExitCode: 1}, true, 0, 1},
		"-1 can be made by a build": {workloadclient.State{Status: "failed", ExitCode: -1}, true, 7 * m, 7},
		"time over":                 {workloadclient.State{Status: "timed_out", ExitCode: 124}, true, 61 * m, 60},
		"ended by workloads-svc":    {workloadclient.State{Status: "timed_out", ExitCode: 124}, true, 80 * m, 60},
		"cancelled":                 {workloadclient.State{Status: "cancelled", ExitCode: -1}, true, 3 * m, 3},
		"given up":                  {workloadclient.State{Status: "failed", ExitCode: -1, Abandoned: true}, true, 7 * m, 0},
		"never begun":               {workloadclient.State{Status: "failed", ExitCode: -1}, false, 7 * m, 0},
		"never begun, cancelled":    {workloadclient.State{Status: "cancelled", ExitCode: -1}, false, 7 * m, 0},
		"no Mac in 24 hours":        {workloadclient.State{Status: "failed", ExitCode: -1, Abandoned: true}, false, 24 * 60 * m, 0},
		"8 hours without a start":   {workloadclient.State{Status: "timed_out", ExitCode: 124}, false, 8 * 60 * m, 0},
		"refused by the Mac":        {workloadclient.State{Status: "rejected", ExitCode: -1}, false, 1 * m, 0},
	} {
		for _, reported := range []bool{true, false} {
			e := newRestartEnv(t)
			b := e.submitted(t, validSubmit())
			if c.begun {
				c.st.StartedAt = e.clock.Now()
			}
			c.st.ProviderID, c.st.FinishedAt = "mac-1", e.clock.Now().Add(c.took)
			e.clock.Advance(3 * time.Hour) // the report was on its way for long
			e.disp.SetState(b.ID, c.st)
			if reported {
				e.report(t, b.ID, builds.Status(c.st.Status), c.st.ExitCode)
			} else {
				e.reconcile(t, b.ID)
			}
			t.Run(fmt.Sprintf("%s, reported=%v", name, reported), func(t *testing.T) { e.wantCharged(t, b.ID, c.charge) })
		}
	}
}

// A Mac that falls silent, or says with retry that it was stopped, gives its build back. That
// costs nothing, how long it ran and how near its time was to its end, and is so only once:
// whatever the second Mac does counts like the first one's.
func TestWhoPays_AfterAMacWasLost(t *testing.T) {
	const m = time.Minute
	for name, c := range map[string]struct {
		silentAfter time.Duration
		then        workloadclient.State
		charge      int
	}{
		"the second one builds it":         {5 * m, workloadclient.State{Status: "succeeded"}, 4},
		"silent just before the time over": {60*m - time.Second, workloadclient.State{Status: "failed", ExitCode: 65}, 4},
		"the second one is lost too":       {5 * m, workloadclient.State{Status: "failed", ExitCode: -1, Abandoned: true}, 0},
		"cancelled on the second one":      {5 * m, workloadclient.State{Status: "cancelled", ExitCode: -1}, 4},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.credit.Grant("ws-1", 100*credit.Grid)
			b := e.submitted(t, validSubmit())
			e.disp.SetState(b.ID, workloadclient.State{Status: "running", StartedAt: e.clock.Now(), ProviderID: "mac-1"})
			e.report(t, b.ID, builds.StatusRunning, 0)
			e.clock.Advance(c.silentAfter + 15*m)
			e.disp.SetState(b.ID, workloadclient.State{Status: "queued", GivenBack: 1})
			if got := e.reconcile(t, b.ID); !got.Hold.Open || got.SettleDue != nil || e.credit.Calls(credittest.Close) != 0 {
				t.Fatalf("its credit is not kept for the second Mac: %+v, due %v", got.Hold, got.SettleDue)
			}
			if _, err := e.gateway().Job(bg, b.ID); err != nil {
				t.Fatal(err)
			}
			c.then.StartedAt, c.then.FinishedAt = e.clock.Now(), e.clock.Now().Add(4*m)
			c.then.ProviderID, c.then.GivenBack = "mac-2", 1
			e.clock.Advance(20 * m)
			e.disp.SetState(b.ID, c.then)
			e.reconcile(t, b.ID)
			e.wantCharged(t, b.ID, c.charge)
			if left, want := e.credit.Available("ws-1"), 100*credit.Grid-credittest.Price*credit.Amount(c.charge); left != want {
				t.Fatalf("left %s, want %s", left, want)
			}
		})
	}
}

// workloads-svc ends a build that waits too long, for days if Macs gave it back. The
// limit here only catches it failing to.
func TestQueue_WaitingIsNotStale(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.disp.SetState(b.ID, workloadclient.State{Status: "queued", QueuePosition: 1, WaitingReason: "no Mac is connected"})
	e.clock.Advance((24 + 6*8 + 12) * time.Hour)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusDispatched {
		t.Fatalf("build = %s (%s)", got.Status, got.StatusNote)
	}
	e.clock.Advance(13 * time.Hour)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusFailed {
		t.Fatalf("build = %s, want an end some time", got.Status)
	}
}

func TestRetention_ResultsAndLogGoAfterIt(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.report(t, b.ID, builds.StatusRunning, 0)
	if _, err := e.gateway().AppendLog(bg, b.ID, "stdout", []string{"line"}); err != nil {
		t.Fatal(err)
	}
	if err := e.result(b.ID, "App.txt", "the app", 0); err != nil {
		t.Fatal(err)
	}
	e.report(t, b.ID, builds.StatusSucceeded, 0)
	e.clock.Advance(2 * 24 * time.Hour)
	if err := e.gateway().Purge(bg); err != nil {
		t.Fatal(err)
	}
	if len(e.files.Keys("")) != 1 || e.log(t, b.ID) == "" {
		t.Fatal("deleted too early")
	}
	e.clock.Advance(2 * 24 * time.Hour)
	e.files.Fail(errors.New("unavailable"))
	if err := e.gateway().Purge(bg); err == nil || len(e.stored(t, b.ID).Artifacts) != 1 {
		t.Fatal("forgotten while the store was away")
	}
	e.files.Fail(nil)
	if err := e.gateway().Purge(bg); err != nil {
		t.Fatal(err)
	}
	got := e.stored(t, b.ID)
	if len(e.files.Keys("")) != 0 || e.log(t, b.ID) != "" || len(got.Artifacts) != 0 || !strings.Contains(got.ResultsNote, "3 days") {
		t.Fatalf("left: %v, log %q, build %+v", e.files.Keys(""), e.log(t, b.ID), got)
	}
}

// failingStorage does not delete what belongs to one of the builds.
type failingStorage struct {
	*s3artifact.InMemory
	builds []string
}

func (s failingStorage) DeletePrefix(ctx context.Context, prefix string) error {
	for _, id := range s.builds {
		if strings.Contains(prefix, id) {
			return errors.New("unavailable")
		}
	}
	return s.InMemory.DeletePrefix(ctx, prefix)
}

// One build whose files cannot be deleted does not keep those of all later ones.
func TestRetention_OneThatFailsDoesNotStopIt(t *testing.T) {
	e := newRestartEnv(t)
	var ids []string
	for range 4 {
		b := e.submitted(t, validSubmit())
		if err := e.result(b.ID, "App.txt", "the app", 0); err != nil {
			t.Fatal(err)
		}
		e.report(t, b.ID, builds.StatusFailed, 1)
		e.clock.Advance(time.Minute)
		ids = append(ids, b.ID)
	}
	e.clock.Advance(40 * 24 * time.Hour)
	pod := builds.NewService(builds.Options{Store: e.store, Dispatcher: e.disp, Now: e.clock.Now,
		Storage: failingStorage{e.files, []string{ids[0], ids[2]}}, Credit: e.credit})
	if err := pod.Purge(bg); err == nil || !strings.Contains(err.Error(), ids[0]) || !strings.Contains(err.Error(), ids[2]) {
		t.Errorf("error = %v", err)
	}
	for i, id := range ids {
		if purged := e.stored(t, id).PurgedAt != nil; purged != (i%2 == 1) {
			t.Errorf("build %d purged: %v", i, purged)
		}
	}
}

// PostgreSQL takes no zero byte in a text, and a build whose cancellation cannot be stored
// would run on.
func TestCancel_AnyReasonWillDo(t *testing.T) {
	e := newRestartEnv(t)
	for reason, want := range map[string]string{
		"\x00why\xff":             "why\uFFFD",
		strings.Repeat("x", 9000): strings.Repeat("x", 200) + " (cut)",
	} {
		b := e.submitted(t, validSubmit())
		got, err := e.gateway().Cancel(bg, "ws-1", b.ID, reason)
		if err != nil || !strings.HasSuffix(got.StatusNote, ": "+want) {
			t.Errorf("%.20q: %+v, %v", reason, got, err)
		}
		if e.cancelReason != want {
			t.Errorf("workloads-svc got %.40q", e.cancelReason)
		}
	}
}

// What a Mac says about a build is in every answer about it.
func TestNote_HasALimit(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	got, err := e.gateway().UpdateStatus(bg, b.ID, builds.StatusFailed, strings.Repeat("x", 1<<20), "mac-1", 1)
	if err != nil || len(got.StatusNote) > 5000 || !strings.HasSuffix(got.StatusNote, "x (cut)") {
		t.Fatalf("a note of %d bytes, %v", len(got.StatusNote), err)
	}
}

// The object store is away when the build ends: the private code goes later.
func TestSource_DeletionIsRepeated(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("code"), -1, strings.NewReader("code")); err != nil {
		t.Fatal(err)
	}
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.files.Fail(errors.New("unavailable"))
	e.report(t, b.ID, builds.StatusFailed, 1)
	if e.stored(t, b.ID).SourceKey == "" {
		t.Fatal("forgotten")
	}
	e.files.Fail(nil)
	e.clock.Advance(time.Minute)
	if got := e.reconcile(t, b.ID); got.SourceKey != "" || len(e.files.Keys("")) != 0 {
		t.Fatalf("still there: %v", e.files.Keys(""))
	}
}

// An empty line takes room too: counted by its text, 67 million of them would have been
// kept.
func TestLog_EmptyLinesFillIt(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	const most = builds.MaxLogBytes/200 + 1
	var last uint64
	for range most/20_000 + 2 {
		var err error
		if last, err = e.gateway().AppendLog(bg, b.ID, "stdout", make([]string, 20_000)); err != nil {
			t.Fatal(err)
		}
	}
	lines, err := e.gateway().Logs(bg, b.ID, last-1)
	if last != most || err != nil || len(lines) != 1 || !strings.Contains(lines[0].Text, "too long") {
		t.Fatalf("%d lines are kept, want %d; the last one is %+v, %v", last, most, lines, err)
	}
}

// Lines come in through several pods at the same time.
func TestLog_LinesAreNumberedWithoutGaps(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	var wg sync.WaitGroup
	for range 8 {
		pod := e.gateway()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if _, err := pod.AppendLog(bg, b.ID, "stderr", []string{"a", "b"}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	lines, err := e.gateway().Logs(bg, b.ID, 300)
	if err != nil || len(lines) != 20 || lines[0].Seq != 301 || lines[19].Seq != 320 || lines[0].Stream != "stderr" {
		t.Fatalf("%d lines, %v", len(lines), err)
	}
}

// meanwhile calls f once between the list of what is old and the deletion.
type meanwhile struct {
	builds.Store
	f func()
}

func (s *meanwhile) ListExpired(ctx context.Context, before time.Time, limit int) ([]*builds.Build, error) {
	list, err := s.Store.ListExpired(ctx, before, limit)
	if f := s.f; f != nil {
		s.f = nil
		f()
	}
	return list, err
}

// duringDelete calls f while the files of a build are deleted.
type duringDelete struct {
	*s3artifact.InMemory
	f func()
}

func (s duringDelete) DeletePrefix(ctx context.Context, prefix string) error {
	s.f()
	return s.InMemory.DeletePrefix(ctx, prefix)
}

// Somebody makes a link to the app in the moment in which its files are deleted. Either he is
// first and they stay, or he hears that they are gone: never a link to nothing.
func TestKeep_WhileItIsPurged(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	if err := e.result(b.ID, "App.txt", "the app", 0); err != nil {
		t.Fatal(err)
	}
	e.report(t, b.ID, builds.StatusFailed, 1)
	e.clock.Advance(4 * 24 * time.Hour)
	until := e.clock.Now().Add(24 * time.Hour)
	var kept error
	calls := 0
	keep := func() {
		calls++
		u := until
		kept = e.gateway().Keep(bg, b.ID, &u)
	}
	pod := func(store builds.Store, storage s3artifact.Storage) *builds.Service {
		return builds.NewService(builds.Options{Store: store, Dispatcher: e.disp, Now: e.clock.Now, Storage: storage, Credit: e.credit})
	}
	if err := pod(&meanwhile{e.store, keep}, e.files).Purge(bg); err != nil || kept != nil || calls != 1 {
		t.Fatal(err, kept, calls)
	}
	if got := e.stored(t, b.ID); got.PurgedAt != nil || len(got.Artifacts) != 1 || len(e.files.Keys("")) != 1 {
		t.Fatalf("a link needs them, and they are gone: %+v, %v", got, e.files.Keys(""))
	}

	e.clock.Advance(25 * time.Hour)
	until = e.clock.Now().Add(24 * time.Hour)
	if err := pod(e.store, duringDelete{e.files, keep}).Purge(bg); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	if !errors.Is(kept, builds.ErrNoSuchFile) {
		t.Errorf("a link to files that are being deleted: %v", kept)
	}
	if got := e.stored(t, b.ID); got.PurgedAt == nil || len(e.files.Keys("")) != 0 {
		t.Errorf("not deleted: %+v, %v", got, e.files.Keys(""))
	}
}

// A link to a demo in the browser needs the results for longer than the retention time.
func TestKeep(t *testing.T) {
	e := newRestartEnv(t)
	b := e.finished(t)
	until := e.clock.Now().Add(7 * 24 * time.Hour)
	if err := e.gateway().Keep(bg, b.ID, &until); err != nil {
		t.Fatal(err)
	}
	if v := e.gateway().Views(bg, e.stored(t, b.ID))[0]; v.ExpiresAt == nil || !v.ExpiresAt.Equal(until) {
		t.Errorf("the customer reads %v, want %v", v.ExpiresAt, until)
	}
	purged := func() bool {
		if err := e.gateway().Purge(bg); err != nil {
			t.Fatal(err)
		}
		return e.stored(t, b.ID).PurgedAt != nil
	}
	e.clock.Advance(6 * 24 * time.Hour)
	if purged() {
		t.Error("deleted after 6 days, kept for 7")
	}
	e.clock.Advance(25 * time.Hour)
	if !purged() {
		t.Error("kept for longer than asked")
	}
	if err := e.gateway().Keep(bg, b.ID, &until); !errors.Is(err, builds.ErrNoSuchFile) {
		t.Errorf("results that are gone: %v", err)
	}
}

// An account is deleted: what runs in its workspace ends, what its owner made goes, and what a
// build cost stays.
func TestCloseWorkspace(t *testing.T) {
	e := newRestartEnv(t)
	req := validSubmit()
	req.ArtifactPaths, req.ArtifactPathsOnFailure = []string{"build/**"}, []string{"logs/**"}
	req.WebhookURL, req.WebhookSecret = "https://hooks.example.com/ada", "long-enough-for-a-hook"
	req.EnvVars = map[string]string{"TEAM": "Ada"}
	order := 0
	built := func(workspace string) *builds.Build {
		t.Helper()
		order++
		req.Key = fmt.Sprintf("order-%d", order)
		b, err := e.gateway().Submit(bg, workspace, "u-1", "free", req)
		if err != nil {
			t.Fatal(err)
		}
		e.report(t, b.ID, builds.StatusRunning, 0)
		if _, err := e.gateway().PutResult(bg, b.ID, "App.txt", sumOf("x"), -1, builds.Origin{ProviderID: "mac-1"}, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
		return b
	}
	finished, other := built("ws-1"), built("ws-2")
	e.clock.Advance(7 * time.Minute)
	for _, b := range []*builds.Build{finished, other} {
		e.report(t, b.ID, builds.StatusSucceeded, 0)
	}
	until := e.clock.Now().Add(7 * 24 * time.Hour)
	if err := e.gateway().Keep(bg, finished.ID, &until); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Update(bg, finished.ID, func(b *builds.Build) error {
		b.Statement = &builds.Envelope{Payload: []byte("which repository")}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	running := built("ws-1")

	away := errors.New("the phones are away")
	var seen []string
	withdraw := func(_ context.Context, id string) error {
		seen = append(seen, id)
		return away
	}
	if err := e.gateway().CloseWorkspace(bg, "ws-1", withdraw); !errors.Is(err, away) {
		t.Fatalf("an app that is still on a phone: %v", err)
	}
	// Already now nothing begins there, whatever may still have to end.
	for _, key := range []string{"", "a-new-one", "order-1", req.Key} {
		again := req
		again.Key = key
		if b, err := e.gateway().Submit(bg, "ws-1", "u-1", "free", again); !errors.Is(err, builds.ErrWorkspaceClosed) {
			t.Errorf("a new order with the key %q: %+v %v", key, b, err)
		}
	}
	for workspace, want := range map[string]bool{"ws-1": true, "ws-2": false} {
		if closed, err := e.gateway().Closed(bg, workspace); err != nil || closed != want {
			t.Errorf("%s is closed: %v %v", workspace, closed, err)
		}
	}
	away = nil
	// What has to wait for somebody else comes last, and holds back nothing of the rest.
	waits, last := errors.New("it is not settled yet"), e.gateway()
	last.EndsLast(func(_ context.Context, id string) error {
		if open, err := e.store.ListUnclosed(bg, id, 9); err != nil || len(open) != 0 {
			t.Errorf("%d builds wait with it, %v", len(open), err)
		}
		return waits
	}, nil)
	if err := last.CloseWorkspace(bg, "ws-1", withdraw); !errors.Is(err, waits) {
		t.Fatalf("something that is not settled: %v", err)
	}
	waits = nil
	for range 2 {
		if err := last.CloseWorkspace(bg, "ws-1", withdraw); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(seen)
	if want := slices.Sorted(slices.Values([]string{finished.ID, running.ID})); !slices.Equal(slices.Compact(slices.Clone(seen)), want) || len(seen) != 3 {
		t.Errorf("taken back from the phones: %v, want %v, the one that failed twice", seen, want)
	}
	if c := e.disp.Cancels(); slices.Contains(c, other.ID) || slices.Contains(c, finished.ID) || !slices.Contains(c, running.ID) {
		t.Errorf("cancelled: %v", c)
	}
	if err := e.gateway().Keep(bg, finished.ID, &until); !errors.Is(err, builds.ErrNoSuchFile) {
		t.Fatalf("a new link keeps the files: %v", err)
	}
	forgotten := func(what, id string) {
		t.Helper()
		b := e.stored(t, id)
		if b.GitURL+b.GitRef+b.BuildCommand+b.SigningTeamID+b.StatusNote != "" || b.Webhook != nil || len(b.EnvVars) != 0 || len(b.ArtifactPaths)+len(b.ArtifactPathsOnFailure) != 0 || b.Statement != nil {
			t.Errorf("%s: what the customer wrote is still there: %+v", what, b)
		}
	}
	forgotten("a build that had ended, before its files go", finished.ID)

	purge := func() {
		t.Helper()
		if err := e.gateway().Purge(bg); err != nil {
			t.Fatal(err)
		}
	}
	files := func(id string) bool {
		return slices.ContainsFunc(e.files.Keys(""), func(k string) bool { return strings.Contains(k, id) })
	}
	gone := func(what, id string) {
		t.Helper()
		b := e.stored(t, id)
		if files(id) || b.PurgedAt == nil || len(b.Artifacts) != 0 {
			t.Errorf("%s: its files are still there: %+v", what, b)
		}
		forgotten(what, id)
	}
	purge()
	gone("a build that had ended", finished.ID)
	if b := e.stored(t, finished.ID); b.Status != builds.StatusSucceeded || b.FinishedAt.Sub(*b.StartedAt) != 7*time.Minute || b.ProviderID != "mac-1" {
		t.Errorf("what was paid for is no longer to be seen: %+v", b)
	}
	if b := e.stored(t, running.ID); b.PurgedAt != nil || b.GitURL == "" {
		t.Errorf("the machine still works on it: %+v", b)
	}
	e.report(t, running.ID, builds.StatusCancelled, -1)
	forgotten("a build that has just ended", running.ID)
	purge()
	gone("a build that was running", running.ID)
	if b := e.stored(t, other.ID); !files(other.ID) || b.GitURL == "" || len(b.EnvVars) == 0 || b.PurgedAt != nil {
		t.Errorf("somebody else's build: %+v", b)
	}
	built("ws-2")
}

// Whoever deletes the account leaves nothing running in the workspace of somebody else. Everything
// there that is of the others, and what is over, stays.
func TestEndPerson(t *testing.T) {
	e := newRestartEnv(t)
	order := func(person string) *builds.Build {
		t.Helper()
		b, err := e.gateway().Submit(bg, "a-team", person, "free", validSubmit())
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	over, live, other := order("she"), order("she"), order("he")
	e.report(t, over.ID, builds.StatusRunning, 0)
	e.report(t, over.ID, builds.StatusSucceeded, 0)
	s, away := e.gateway(), errors.New("her phones are away")
	var ended []string
	s.EndsWithPerson(func(_ context.Context, person string) error {
		ended = append(ended, person)
		return away
	})
	if err := s.EndPerson(bg, "she"); !errors.Is(err, away) {
		t.Errorf("a phone that does not end: %v", err)
	}
	away = nil
	waits := errors.New("it is not settled yet")
	s.EndsLast(nil, func(_ context.Context, person string) error {
		if b := e.stored(t, live.ID); person != "she" || !b.Status.Terminal() && !slices.Contains(e.disp.Cancels(), live.ID) {
			t.Errorf("%s: her build waits with it: %s", person, b.Status)
		}
		return waits
	})
	if err := s.EndPerson(bg, "she"); !errors.Is(err, waits) {
		t.Errorf("something that is not settled: %v", err)
	}
	waits = nil
	for range 2 {
		if err := s.EndPerson(bg, "she"); err != nil {
			t.Fatal(err)
		}
	}
	// A key that is a setting names the person too, and opens nothing any more (auth.WhileOpen).
	for id, want := range map[string]bool{"she": true, "SHE": true, "he": false, "a-team": false} {
		if over, err := s.Closed(bg, id); over != want || err != nil {
			t.Errorf("%s is over: %t, %v", id, over, err)
		}
	}
	if want := slices.Repeat([]string{"she"}, 4); !slices.Equal(ended, want) {
		t.Errorf("ended %q", ended)
	}
	if c := e.disp.Cancels(); !slices.Equal(slices.Compact(slices.Clone(c)), []string{live.ID}) {
		t.Errorf("cancelled: %v, want only %s", c, live.ID)
	}
	for id, want := range map[string]bool{over.ID: false, live.ID: true, other.ID: false} {
		if got := e.stored(t, id).StatusNote == "cancel requested: whoever ordered it has deleted the account"; got != want {
			t.Errorf("%s is being cancelled: %t, want %t", id, got, want)
		}
	}
}
