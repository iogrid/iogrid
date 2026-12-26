package builds_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// What a customer gets of a build that has failed (failure.go). With the integration tag
// these run on PostgreSQL too.

// withLogs is an order that wants an app, and the log of a failed build.
func withLogs() builds.SubmitRequest {
	req := validSubmit()
	req.ArtifactPaths = []string{"build/*.ipa"}
	req.ArtifactPathsOnFailure = []string{"logs/**"}
	return req
}

func (e *restartEnv) onFailure(id, name, content string, round int) error {
	from := builds.Origin{Round: round, ProviderID: fmt.Sprint("mac-", round+1), AttemptID: fmt.Sprint("attempt-", round+1)}
	_, err := e.gateway().PutOnFailure(bg, id, name, sumOf(content), -1, from, strings.NewReader(content))
	return err
}

// ends is the final report of the Mac, as workloads-svc has it.
func (e *restartEnv) ends(t *testing.T, id string, st workloadclient.State) *builds.Build {
	t.Helper()
	st.StartedAt, st.FinishedAt, st.ProviderID = e.clock.Now(), e.clock.Now(), "mac-1"
	e.disp.SetState(id, st)
	return e.report(t, id, builds.Status(st.Status), st.ExitCode)
}

func TestFailure_OneWordForWhoFailed(t *testing.T) {
	type state = workloadclient.State
	for name, c := range map[string]struct {
		st   state
		want builds.Failure
	}{
		"all went well":             {state{Status: "succeeded", Failure: "command"}, ""},
		"the command":               {state{Status: "failed", ExitCode: 65, Failure: "command"}, builds.FailureCommand},
		"the command, with 1":       {state{Status: "failed", ExitCode: 1, Failure: "command"}, builds.FailureCommand},
		"the source":                {state{Status: "failed", ExitCode: -1, Failure: "source"}, builds.FailureSource},
		"the machine":               {state{Status: "failed", ExitCode: -1, Failure: "machine"}, builds.FailureMachine},
		"the results":               {state{Status: "failed", ExitCode: 1, Failure: "results"}, builds.FailureResults},
		"the order":                 {state{Status: "failed", ExitCode: 1, Failure: "refused"}, builds.FailureRefused},
		"the time":                  {state{Status: "timed_out", ExitCode: 124, Failure: "time_limit"}, builds.FailureTimeLimit},
		"nobody heard of the Mac":   {state{Status: "failed", ExitCode: -1, Abandoned: true}, builds.FailureMachine},
		"the Mac did not begin":     {state{Status: "timed_out", ExitCode: -1, Abandoned: true}, builds.FailureMachine},
		"a word that nobody knows":  {state{Status: "failed", ExitCode: -1, Failure: "<b>moon</b>"}, ""},
		"not the word of a Mac":     {state{Status: "failed", ExitCode: -1, Failure: "cancelled"}, ""},
		"older Mac, exit code 65":   {state{Status: "failed", ExitCode: 65}, builds.FailureCommand},
		"older Mac, exit code 1":    {state{Status: "failed", ExitCode: 1}, ""},
		"older Mac, exit code -1":   {state{Status: "failed", ExitCode: -1}, ""},
		"older Mac, the time":       {state{Status: "timed_out", ExitCode: 124}, builds.FailureTimeLimit},
		"no Mac came for the build": {state{Status: "rejected", ExitCode: -1, Abandoned: true}, builds.FailureMachine},
		"it is not wanted":          {state{Status: "rejected", ExitCode: -1}, builds.FailureRefused},
	} {
		// The Mac's report comes through workloads-svc, or the gateway asks for it later.
		for _, asks := range []bool{false, true} {
			e := newRestartEnv(t)
			b := e.submitted(t, withLogs())
			if c.st.Status != "rejected" {
				e.report(t, b.ID, builds.StatusRunning, 0)
			} else if !asks {
				continue
			}
			var got *builds.Build
			if asks {
				c.st.StartedAt, c.st.FinishedAt = e.clock.Now(), e.clock.Now()
				e.disp.SetState(b.ID, c.st)
				got = e.reconcile(t, b.ID)
			} else {
				got = e.ends(t, b.ID, c.st)
			}
			if !got.Status.Terminal() || got.Failure != c.want {
				t.Errorf("%s, the gateway asks: %v: %s, %q, want %q", name, asks, got.Status, got.Failure, c.want)
			}
		}
	}
}

// Those that no Mac has decided.
func TestFailure_WordsOfTheGateway(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(t *testing.T, e *restartEnv) *builds.Build
		want builds.Failure
	}{
		"cancelled": {func(t *testing.T, e *restartEnv) *builds.Build {
			b, err := e.gateway().Cancel(bg, "ws-1", e.submitted(t, uploadRequest()).ID, "")
			if err != nil {
				t.Fatal(err)
			}
			return b
		}, builds.FailureCancelled},
		"no source came": {func(t *testing.T, e *restartEnv) *builds.Build {
			b := e.submitted(t, uploadRequest())
			e.clock.Advance(2 * time.Hour)
			return e.reconcile(t, b.ID)
		}, builds.FailureSource},
		"workloads-svc does not take it": {func(t *testing.T, e *restartEnv) *builds.Build {
			e.disp.FailNextSubmit(workloadclient.ErrRefused)
			return e.submitted(t, validSubmit())
		}, builds.FailureRefused},
		"workloads-svc is being updated": {func(t *testing.T, e *restartEnv) *builds.Build {
			e.disp.Outdate()
			return e.submitted(t, validSubmit())
		}, builds.FailureMachine},
		"our store has not given the source": {func(t *testing.T, e *restartEnv) *builds.Build {
			b := e.submitted(t, uploadRequest())
			if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("x"), -1, strings.NewReader("x")); err != nil {
				t.Fatal(err)
			}
			e.report(t, b.ID, builds.StatusRunning, 0)
			e.files.Fail(errors.New("away"))
			if _, _, err := e.gateway().OpenSource(bg, b.ID); err == nil {
				t.Fatal("the store is not away")
			}
			return e.ends(t, b.ID, workloadclient.State{Status: "failed", ExitCode: -1, Failure: "source"})
		}, builds.FailureSource},
		"our store has not taken a result": {func(t *testing.T, e *restartEnv) *builds.Build {
			b := e.submitted(t, validSubmit())
			e.report(t, b.ID, builds.StatusRunning, 0)
			e.files.Fail(errors.New("away"))
			if err := e.result(b.ID, "App.txt", "x", 0); err == nil {
				t.Fatal("the store is not away")
			}
			return e.ends(t, b.ID, workloadclient.State{Status: "failed", ExitCode: -1})
		}, builds.FailureResults},
	} {
		if got := c.end(t, newRestartEnv(t)); !got.Status.Terminal() || got.Failure != c.want {
			t.Errorf("%s: %s, %q, want %q", name, got.Status, got.Failure, c.want)
		}
	}
}

// The files come back beside the results and never among them: whoever installs what a
// build has returned looks only there.
func TestOnFailure_FilesComeBack(t *testing.T) {
	for _, st := range []workloadclient.State{
		{Status: "failed", ExitCode: 65, Failure: "command"},
		{Status: "timed_out", ExitCode: 124, Failure: "time_limit"},
	} {
		e := newRestartEnv(t)
		b := e.submitted(t, withLogs())
		if job, err := e.gateway().Job(bg, b.ID); err != nil || !reflect.DeepEqual(job.ArtifactPathsOnFailure, []string{"logs/**"}) {
			t.Fatalf("the Mac hears %+v, %v", job, err)
		}
		e.report(t, b.ID, builds.StatusRunning, 0)
		app := zipped(t, "Payload/App.app/App", "half an app")
		for name, content := range map[string]string{"run.log": "it broke", "App.ipa": app} {
			if err := e.onFailure(b.ID, name, content, 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.onFailure(b.ID, "run.log", "it broke here", 0); err != nil { // the answer got lost
			t.Fatal(err)
		}
		if err := e.onFailure(b.ID, "../run.log", "x", 0); err == nil {
			t.Error("a name with a folder was taken")
		}
		if err := e.onFailure(b.ID, "Broken.ipa", "no archive", 0); err == nil {
			t.Error("an app that is no archive was taken")
		}
		got := e.gateway().Views(bg, e.ends(t, b.ID, st))[0]
		if len(got.ArtifactsOnFailure) != 2 || len(got.Artifacts) != 0 || got.ResultsNote != "" || got.ExpiresAt == nil ||
			got.ExitCode != st.ExitCode || len(e.files.Keys("")) != 2 {
			t.Fatalf("%s: %+v, stored %v", st.Status, got, e.files.Keys(""))
		}
		a, f, err := e.gateway().OpenOnFailure(bg, "ws-1", b.ID, "run.log")
		if err != nil {
			t.Fatal(err)
		}
		if s := read(t, f); s != "it broke here" || a.SHA256 != sumOf(s) || a.BuildID != b.ID || a.ProviderID != "mac-1" || a.AttemptID != "attempt-1" {
			t.Errorf("%q, %+v", s, a)
		}
		if _, _, err := e.gateway().OpenResult(bg, "ws-1", b.ID, "App.ipa"); !errors.Is(err, builds.ErrNoSuchFile) {
			t.Errorf("a failed build has a result: %v", err)
		}
		if _, _, err := e.gateway().OpenOnFailure(bg, "ws-2", b.ID, "run.log"); err == nil {
			t.Error("another customer could download it")
		}
		if err := e.onFailure(b.ID, "late.log", "x", 0); !errors.Is(err, builds.ErrInvalidTransition) {
			t.Errorf("after the end: %v", err)
		}
		// No longer than the results, and nothing is left. A pod that has no store must not
		// say so.
		e.clock.Advance(4 * 24 * time.Hour)
		blind := builds.NewService(builds.Options{Store: e.store, Dispatcher: restartDispatcher{e.disp, e}, Now: e.clock.Now, Credit: e.credit})
		if err := blind.Purge(bg); !errors.Is(err, builds.ErrNoObjectStore) || len(e.stored(t, b.ID).ArtifactsOnFailure) != 2 {
			t.Errorf("deleted without a store: %v", err)
		}
		if err := e.gateway().Purge(bg); err != nil {
			t.Fatal(err)
		}
		if left := e.stored(t, b.ID); len(e.files.Keys("")) != 0 || len(left.ArtifactsOnFailure) != 0 || !strings.Contains(left.ResultsNote, "3 days") {
			t.Errorf("left: %v, %+v", e.files.Keys(""), left)
		}
	}
}

// Whatever a Mac has sent before: a build that ends in another way has no such files.
func TestOnFailure_NotForAnotherEnd(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, e *restartEnv, id string) *builds.Build{
		"it went well": func(t *testing.T, e *restartEnv, id string) *builds.Build {
			return e.ends(t, id, workloadclient.State{Status: "succeeded"})
		},
		"it was cancelled": func(t *testing.T, e *restartEnv, id string) *builds.Build {
			return e.report(t, id, builds.StatusCancelled, 0)
		},
		"the Mac is gone": func(t *testing.T, e *restartEnv, id string) *builds.Build {
			return e.ends(t, id, workloadclient.State{Status: "failed", ExitCode: -1, Abandoned: true})
		},
		"another Mac has it": func(t *testing.T, e *restartEnv, id string) *builds.Build {
			e.disp.SetState(id, workloadclient.State{Status: "queued", GivenBack: 1})
			return e.reconcile(t, id)
		},
	} {
		e := newRestartEnv(t)
		b := e.submitted(t, withLogs())
		e.report(t, b.ID, builds.StatusRunning, 0)
		if err := e.onFailure(b.ID, "run.log", "it broke", 0); err != nil {
			t.Fatal(err)
		}
		if got := end(t, e, b.ID); len(got.ArtifactsOnFailure) != 0 || len(e.files.Keys("")) != 0 {
			t.Errorf("%s: %s with %+v, stored %v", name, got.Status, got.ArtifactsOnFailure, e.files.Keys(""))
		}
	}
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	var ve *builds.ErrValidation
	if err := e.onFailure(b.ID, "run.log", "x", 0); !errors.As(err, &ve) || ve.Field != "artifact_paths_on_failure" {
		t.Errorf("a file that nobody asked for: %v", err)
	}
}

// The Mac signs the files of a failed build as what they are, and that stays with the build
// for as long as they do.
func TestOnFailure_SignedAsWhatTheyAre(t *testing.T) {
	sample := macSignedFailure(t)
	st := workloadclient.State{Status: "failed", ExitCode: 65, Failure: "command"}
	begun := func() (*restartEnv, string) {
		e := newRestartEnv(t)
		b := e.submitted(t, withLogs())
		e.report(t, b.ID, builds.StatusRunning, 0)
		// A part of the results may be there, when the time was over in between.
		for _, err := range []error{e.result(b.ID, "App.txt", "the app", 0), e.onFailure(b.ID, "run.log", "it broke", 0)} {
			if err != nil {
				t.Fatal(err)
			}
		}
		return e, b.ID
	}
	e, id := begun()
	right := about(t, sample, id, "attempt-1", "run.log", "it broke")
	noCode := *right
	noCode.Payload = []byte(strings.Replace(string(right.Payload), `"iogrid_exit_code":65`, `"iogrid_exit_code":0`, 1))
	for name, st := range map[string]*builds.Envelope{
		"another build":     about(t, sample, "b-2", "attempt-1", "run.log", "it broke"),
		"another attempt":   about(t, sample, id, "attempt-2", "run.log", "it broke"),
		"another file":      about(t, sample, id, "attempt-1", "run.log", "it works"),
		"with the result":   about(t, sample, id, "attempt-1", "App.txt", "the app", "run.log", "it broke"),
		"the result":        about(t, sample, id, "attempt-1", "App.txt", "the app"),
		"a file less":       about(t, sample, id, "attempt-1"),
		"no exit code":      &noCode,
		"as if it was good": about(t, macSigned(t), id, "attempt-1", "run.log", "it broke"),
	} {
		var ve *builds.ErrValidation
		if err := e.state(id, st, 0); !errors.As(err, &ve) || ve.Field != "statement" || e.stored(t, id).Statement != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := e.state(id, right, 0); err != nil {
		t.Fatal(err)
	}
	if got := e.ends(t, id, st); got.Statement == nil || string(got.Statement.Payload) != string(right.Payload) || len(got.ArtifactsOnFailure) != 1 {
		t.Errorf("the end: %+v", got)
	}
	e.clock.Advance(4 * 24 * time.Hour)
	if err := e.gateway().Purge(bg); err != nil || e.stored(t, id).Statement != nil {
		t.Errorf("the statement stays longer than the files: %v", err)
	}

	// Another file, or an end that has no such files: nobody has signed that.
	e, id = begun()
	if err := errors.Join(e.state(id, about(t, sample, id, "attempt-1", "run.log", "it broke"), 0), e.onFailure(id, "more.log", "x", 0)); err != nil {
		t.Fatal(err)
	}
	if e.stored(t, id).Statement != nil {
		t.Error("the statement does not name the file that came after it")
	}
	for name, end := range map[string]workloadclient.State{
		"it went well after all": {Status: "succeeded"},
		"the Mac is gone":        {Status: "failed", ExitCode: -1, Abandoned: true},
		"cancelled":              {Status: "cancelled"},
	} {
		e, id := begun()
		if err := e.state(id, about(t, sample, id, "attempt-1", "run.log", "it broke"), 0); err != nil {
			t.Fatal(err)
		}
		if got := e.ends(t, id, end); got.Statement != nil {
			t.Errorf("%s: it is signed as a failed one", name)
		}
	}

	// A build that has returned no such file.
	e = newRestartEnv(t)
	b := e.submitted(t, withLogs())
	e.report(t, b.ID, builds.StatusRunning, 0)
	if err := e.state(b.ID, about(t, sample, b.ID, "attempt-1"), 0); err == nil {
		t.Error("a statement about no file was taken")
	}
}

// What is signed as a good result never stands at a failed build.
func TestOnFailure_IsNoSignedResult(t *testing.T) {
	sample := macSigned(t)
	for _, signedFirst := range []bool{true, false} {
		e := newRestartEnv(t)
		b := e.submitted(t, withLogs())
		e.report(t, b.ID, builds.StatusRunning, 0)
		if err := e.result(b.ID, "App.txt", "the app", 0); err != nil {
			t.Fatal(err)
		}
		right := about(t, sample, b.ID, "attempt-1", "App.txt", "the app")
		if signedFirst {
			if err := e.state(b.ID, right, 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.onFailure(b.ID, "run.log", "it broke", 0); err != nil {
			t.Fatal(err)
		}
		if e.stored(t, b.ID).Statement != nil {
			t.Error("the statement is still there when the files of a failure come")
		}
		for _, st := range []*builds.Envelope{right, about(t, sample, b.ID, "attempt-1", "App.txt", "the app", "run.log", "it broke")} {
			if err := e.state(b.ID, st, 0); err == nil {
				t.Errorf("signed first: %v: a statement was taken for a failed build", signedFirst)
			}
		}
		if got := e.ends(t, b.ID, workloadclient.State{Status: "failed", ExitCode: 65, Failure: "command"}); got.Statement != nil {
			t.Errorf("signed first: %v: a failed build is signed", signedFirst)
		}
	}
	// A Mac that has signed and then reports a failure.
	e := newRestartEnv(t)
	b := e.submitted(t, withLogs())
	e.report(t, b.ID, builds.StatusRunning, 0)
	if err := e.result(b.ID, "App.txt", "the app", 0); err != nil {
		t.Fatal(err)
	}
	if err := e.state(b.ID, about(t, sample, b.ID, "attempt-1", "App.txt", "the app"), 0); err != nil {
		t.Fatal(err)
	}
	if got := e.ends(t, b.ID, workloadclient.State{Status: "failed", ExitCode: 65, Failure: "command"}); got.Statement != nil {
		t.Error("a failed build keeps its statement")
	}
}

// No list and no word: the customer reads why nothing came back.
func TestOnFailure_NoteSaysWhyThereAreNone(t *testing.T) {
	type state = workloadclient.State
	for name, c := range map[string]struct {
		st   state
		want string
	}{
		"nothing matched": {state{Status: "failed", ExitCode: 65, Failure: "command"}, "if the Mac has reported the end of the build, the log says why"},
		// The same state comes from workloads-svc when the Mac does not report the end.
		"nothing matched in time":     {state{Status: "timed_out", ExitCode: 124, Failure: "time_limit"}, "if the Mac has reported the end of the build, the log says why"},
		"the source did not come":     {state{Status: "failed", ExitCode: -1, Failure: "source"}, "ended by something else"},
		"cancelled":                   {state{Status: "cancelled"}, "was cancelled"},
		"the Mac says it is at fault": {state{Status: "failed", ExitCode: -1, Failure: "machine"}, "the machine of this build is gone"},
		"the Mac is gone":             {state{Status: "failed", ExitCode: -1, Abandoned: true}, "the machine of this build is gone"},
		// Its program does not read the list, or workloads-svc does not pass on its word.
		"an older Mac":                  {state{Status: "failed", ExitCode: 65}, "does not return files of a failed build yet"},
		"an older Mac and its time":     {state{Status: "timed_out", ExitCode: 124}, "does not return files of a failed build yet"},
		"it went well, without results": {state{Status: "succeeded"}, "no file that matches artifact_paths"},
	} {
		e := newRestartEnv(t)
		b := e.submitted(t, withLogs())
		e.report(t, b.ID, builds.StatusRunning, 0)
		got := e.ends(t, b.ID, c.st)
		if !strings.Contains(got.ResultsNote, c.want) || got.ExitCode != c.st.ExitCode {
			t.Errorf("%s: %q, exit code %d", name, got.ResultsNote, got.ExitCode)
		}
		plain := e.submitted(t, validSubmit())
		e.report(t, plain.ID, builds.StatusRunning, 0)
		if got := e.ends(t, plain.ID, c.st); c.st.Status != "succeeded" && got.ResultsNote != "" {
			t.Errorf("%s: nobody asked, and it says %q", name, got.ResultsNote)
		}
	}
}

// Our store is full or away: that is no reason to give the customer's own failure for free,
// nor to call it ours. The same store for a result is one.
func TestOnFailure_StoreAwayChangesNothing(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.Result, e.limits.StoredBytes = 1000*kb, 1500*kb
	b := e.submitted(t, withLogs())
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.files.Fail(errors.New("away"))
	if err := e.onFailure(b.ID, "a.log", "x", 0); !errors.Is(err, builds.ErrStoreAway) || strings.Contains(err.Error(), "costs nothing") {
		t.Errorf("away: %v", err)
	}
	e.files.Fail(nil)
	if err := e.onFailure(b.ID, "b.log", strings.Repeat("x", 900*kb), 0); err != nil {
		t.Fatal(err)
	}
	if err := e.onFailure(b.ID, "c.log", strings.Repeat("x", 900*kb), 0); !errors.Is(err, builds.ErrStoreFull) || strings.Contains(err.Error(), "costs nothing") {
		t.Errorf("full: %v", err)
	}
	e.clock.Advance(5 * time.Minute)
	got := e.ends(t, b.ID, workloadclient.State{Status: "failed", ExitCode: 65, Failure: "command"})
	if got.Failure != builds.FailureCommand || got.ResultsNote != "" || len(got.StoreFailed) != 0 || len(e.meter.Events()) != 1 {
		t.Errorf("%q, %q, %v, charged %d times", got.Failure, got.ResultsNote, got.StoreFailed, len(e.meter.Events()))
	}
}

// Files of a failure take the same room: of the build, of the customer, and of the store.
func TestOnFailure_SameLimits(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.Result, e.limits.BuildBytes, e.limits.BuildFiles, e.limits.CustomerBytes = 1000*kb, 2000*kb, 3, 5000*kb
	b := e.submitted(t, withLogs())
	large := strings.Repeat("x", 900*kb)
	if err := e.sized(b.ID, "a", 900*kb); err != nil {
		t.Fatal(err)
	}
	if err := e.onFailure(b.ID, "a", large, 0); err != nil {
		t.Fatal(err) // a name can be in both lists
	}
	if err := e.onFailure(b.ID, "b", large, 0); !errors.Is(err, builds.ErrTooLarge) {
		t.Errorf("more than a build may return: %v", err)
	}
	if err := e.onFailure(b.ID, "c", strings.Repeat("x", 1001*kb), 0); !errors.Is(err, builds.ErrTooLarge) {
		t.Errorf("a file that is too large: %v", err)
	}
	if err := e.onFailure(b.ID, "d", "x", 0); err != nil {
		t.Fatal(err)
	}
	if err := e.onFailure(b.ID, "e", "x", 0); !errors.Is(err, builds.ErrTooLarge) || !strings.Contains(err.Error(), "3 files") {
		t.Errorf("a fourth file: %v", err)
	}
	// Two files of one name are two files.
	both := e.submitted(t, withLogs())
	for _, name := range []string{"a", "b"} {
		if err := e.sized(both.ID, name, 900*kb); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.onFailure(both.ID, "a", large, 0); !errors.Is(err, builds.ErrTooLarge) {
		t.Errorf("a third file with the name of a result: %v", err)
	}
	e.ends(t, both.ID, workloadclient.State{Status: "cancelled"})
	e.limits.CustomerBytes = 2500 * kb
	second := e.submitted(t, func() builds.SubmitRequest { r := withLogs(); r.ArtifactPaths = []string{}; return r }())
	if err := e.onFailure(second.ID, "a", large, 0); !errors.Is(err, builds.ErrTooMuchStored) {
		t.Errorf("more than a customer may have: %v", err)
	}
	if n, err := e.store.CountOpen(bg, "ws-1"); err != nil || n != 2 {
		t.Errorf("%d builds may still need room, %v", n, err)
	}
	// What a stopped pod has left is deleted, and what a build has is not.
	e.clock.Advance(time.Hour)
	if keys, err := e.store.Unclaimed(bg, e.clock.Now(), 100); err != nil || len(keys) != 0 {
		t.Errorf("taken for what is left over: %v, %v", keys, err)
	}
}

// What a Mac says about itself is a claim: only what looks like it is shown.
func TestMeasured_WhatTheMacFound(t *testing.T) {
	commit := strings.Repeat("0a", 20)
	device := builds.Simulator{Name: "iPad Pro 13-inch (M4)", OS: "iOS 26.5"}
	for raw, want := range map[string]*builds.Measured{
		`{"commit":"` + commit + `","xcode":"26.5","xcode_build":"17F42","ios_sdk":"26.5","macos":"26.5","macos_build":"25F71","image":"ghcr.io/x/y:26.5",` +
			`"simulators":[{"name":"iPad Pro 13-inch (M4)","os":"iOS 26.5"}],"of_tomorrow":1}`: {Commit: commit, Xcode: "26.5", XcodeBuild: "17F42", IOSSDK: "26.5",
			MacOS: "26.5", MacOSBuild: "25F71", Image: "ghcr.io/x/y:26.5", Simulators: []builds.Simulator{device}},
		`{"source_sha256":"` + sumOf("x") + `","commit":"HEAD","xcode":"26\u0000","macos":"` + strings.Repeat("9", 201) + `"}`: {SourceSHA256: sumOf("x")},
		`{"simulators":[{"name":""},{"name":"a\nb"}]}`: nil,
		`{}`:      nil,
		``:        nil,
		`["x"]`:   nil,
		`{"xcode`: nil,
	} {
		e := newRestartEnv(t)
		b := e.submitted(t, validSubmit())
		e.report(t, b.ID, builds.StatusRunning, 0)
		e.ends(t, b.ID, workloadclient.State{Status: "failed", ExitCode: 65, Failure: "command", Measured: raw})
		if got := e.stored(t, b.ID).Measured; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", raw, got)
		}
		list, err := e.gateway().List(bg, builds.ListFilter{WorkspaceID: "ws-1"})
		if err != nil || len(list) != 1 || list[0].Measured != nil || list[0].Failure != builds.FailureCommand {
			t.Errorf("in a list: %+v, %v", list, err)
		}
	}
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.report(t, b.ID, builds.StatusRunning, 0)
	many := `{"simulators":[` + strings.Repeat(`{"name":"iPhone 17","os":"iOS 26.5"},`, 200) + `{"name":"x","os":"y"}]}`
	if got := e.ends(t, b.ID, workloadclient.State{Status: "succeeded", Measured: many}); len(got.Measured.Simulators) != 100 {
		t.Errorf("%d simulators", len(got.Measured.Simulators))
	}
}
