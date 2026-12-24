package builds_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// What one customer, or one build, may take (builds.Limits). With the integration tag
// these run on PostgreSQL too.

const kb = 1 << 10

func (e *restartEnv) submit2(workspace string, req builds.SubmitRequest) (*builds.Build, error) {
	return e.gateway().Submit(bg, workspace, "u-1", "free", req)
}

// sized sends a result of n bytes and says before how large it is.
func (e *restartEnv) sized(id, name string, n int) error {
	content := strings.Repeat("x", n)
	_, err := e.gateway().PutResult(bg, id, name, sumOf(content), int64(n), builds.Origin{ProviderID: "mac-1"}, strings.NewReader(content))
	return err
}

func (e *restartEnv) used(t *testing.T, workspace string) builds.Usage {
	t.Helper()
	u, err := e.store.Usage(bg, workspace)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// untouched is a body that nobody may read.
func untouched(t *testing.T) io.Reader {
	return readFunc(func([]byte) (int, error) { t.Error("the file was read"); return 0, io.EOF })
}

type readFunc func(p []byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestLimits_OpenBuildsOfACustomer(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.OpenBuilds = 3
	var wg sync.WaitGroup
	var taken atomic.Int32
	for range 12 { // at the same time, on several pods
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.submit2("ws-1", validSubmit())
			if err == nil {
				taken.Add(1)
			} else if !errors.Is(err, builds.ErrTooManyBuilds) || !strings.Contains(err.Error(), "at most 3") {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := taken.Load(); n != 3 || len(e.disp.Submissions()) != 3 {
		t.Fatalf("%d builds taken, %d handed over, want 3", n, len(e.disp.Submissions()))
	}
	if _, err := e.submit2("ws-2", validSubmit()); err != nil {
		t.Errorf("another customer: %v", err)
	}
	e.report(t, e.disp.Submissions()[0].BuildID, builds.StatusFailed, 1)
	if _, err := e.submit2("ws-1", validSubmit()); err != nil {
		t.Errorf("when one has ended: %v", err)
	}
	if _, err := e.submit2("ws-1", uploadRequest()); !errors.Is(err, builds.ErrTooManyBuilds) {
		t.Errorf("one more: %v", err)
	}
}

func TestLimits_ListsAreShortAndWithoutVariables(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.List = 3
	req := validSubmit()
	req.EnvVars = map[string]string{"LONG": strings.Repeat("x", 200*kb)}
	var last *builds.Build
	for range 5 {
		last = e.submitted(t, req)
		e.clock.Advance(time.Second)
	}
	for limit, want := range map[int]int{0: 3, 2: 2, 1000: 3} {
		list, err := e.gateway().List(bg, builds.ListFilter{WorkspaceID: "ws-1", Limit: limit})
		if err != nil || len(list) != want || list[0].ID != last.ID || len(list[0].EnvVars) != 0 {
			t.Errorf("limit %d: %d builds, want %d; %v", limit, len(list), want, err)
		}
	}
	open, err := e.store.ListOpen(bg)
	if err != nil || len(open) != 5 || len(open[0].EnvVars) != 0 {
		t.Fatalf("the reaper reads %d builds with %d variables, %v", len(open), len(open[0].EnvVars), err)
	}
	// They are left out of the lists only.
	e.clock.Advance(2 * time.Minute)
	e.reconcile(t, last.ID)
	e.report(t, last.ID, builds.StatusRunning, 0)
	if job, err := e.gateway().Job(bg, last.ID); err != nil || len(job.Env["LONG"]) != 200*kb {
		t.Errorf("the Mac gets %d variables, %v", len(job.Env), err)
	}
}

func TestLimits_PagesOfALog(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	lines := []string{strings.Repeat("a", 60*kb), "", "b"}
	for range 10 {
		if _, err := e.gateway().AppendLog(bg, b.ID, "stdout", lines); err != nil {
			t.Fatal(err)
		}
	}
	var after uint64
	pages := 0
	for ; ; pages++ {
		page, err := e.gateway().Logs(bg, b.ID, after)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		bytes := 0
		for _, l := range page {
			bytes += len(l.Text)
			if after++; l.Seq != after || l.Text != lines[(after-1)%3] {
				t.Fatalf("line %d after %d", l.Seq, after-1)
			}
		}
		if bytes > builds.LogPageBytes {
			t.Errorf("a page of %d KB", bytes/kb)
		}
	}
	if after != 30 || pages != 3 {
		t.Errorf("%d lines on %d pages", after, pages)
	}
}

func TestLimits_ResultsOfOneBuild(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.Result, e.limits.BuildBytes, e.limits.BuildFiles = 1000*kb, 2000*kb, 3
	b := e.submitted(t, validSubmit())
	for _, name := range []string{"a", "b", "b", "b"} { // the answer got lost twice
		if err := e.sized(b.ID, name, 900*kb); err != nil {
			t.Fatal(name, err)
		}
	}
	// It is refused before it comes, if its size is known.
	for name, size := range map[string]int64{"c": 300 * kb, "a": 1001 * kb} {
		_, err := e.gateway().PutResult(bg, b.ID, name, sumOf("x"), size, builds.Origin{}, untouched(t))
		if !errors.Is(err, builds.ErrTooLarge) {
			t.Errorf("%s with %d KB: %v", name, size/kb, err)
		}
	}
	content := strings.Repeat("x", 300*kb)
	if _, err := e.gateway().PutResult(bg, b.ID, "c", sumOf(content), -1, builds.Origin{}, strings.NewReader(content)); !errors.Is(err, builds.ErrTooLarge) {
		t.Errorf("without a size: %v", err)
	}
	if err := e.sized(b.ID, "c", 1); err != nil {
		t.Errorf("a small one: %v", err)
	}
	if err := e.sized(b.ID, "d", 1); !errors.Is(err, builds.ErrTooLarge) || !strings.Contains(err.Error(), "3 files") {
		t.Errorf("a fourth file: %v", err)
	}
	if got := e.stored(t, b.ID); len(got.Artifacts) != 3 || len(e.files.Keys("")) != 3 || e.used(t, "ws-1").All != 1800*kb+1 {
		t.Errorf("%d results, %d objects, %+v", len(got.Artifacts), len(e.files.Keys("")), e.used(t, "ws-1"))
	}
}

// What is kept for a customer is their affair, a store that is full is not: that costs
// them nothing.
func TestLimits_WhatIsKept(t *testing.T) {
	for name, c := range map[string]struct {
		customer, all int64
		want          error
		charged       bool
	}{
		"for one customer": {2500 * kb, 9000 * kb, builds.ErrTooMuchStored, true},
		"for all":          {9000 * kb, 2500 * kb, builds.ErrStoreFull, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestartEnv(t)
			e.limits.Result, e.limits.CustomerBytes, e.limits.StoredBytes = 1000*kb, c.customer, c.all
			first, second := e.submitted(t, validSubmit()), e.submitted(t, validSubmit())
			e.report(t, first.ID, builds.StatusRunning, 0)
			e.report(t, second.ID, builds.StatusRunning, 0)
			for _, name := range []string{"a", "b"} {
				if err := e.sized(first.ID, name, 900*kb); err != nil {
					t.Fatal(err)
				}
			}
			// 1800 of 2500 are taken: nothing new begins, for there may be no room for its result.
			if _, err := e.submit2("ws-1", validSubmit()); !errors.Is(err, c.want) {
				t.Errorf("a new build: %v", err)
			}
			if _, err := e.submit2("ws-2", validSubmit()); c.charged != (err == nil) {
				t.Errorf("a new build of another customer: %v", err)
			}
			none := validSubmit()
			none.ArtifactPaths = []string{}
			if b, err := e.submit2("ws-1", none); err != nil {
				t.Errorf("a build that returns nothing: %v", err)
			} else {
				e.report(t, b.ID, builds.StatusFailed, 1)
			}
			if _, err := e.gateway().PutResult(bg, second.ID, "c", sumOf("x"), 800*kb, builds.Origin{}, untouched(t)); !errors.Is(err, c.want) {
				t.Errorf("a result: %v", err)
			}
			e.clock.Advance(5 * time.Minute)
			got := e.report(t, second.ID, builds.StatusFailed, -1)
			if charged := len(e.meter.Events()) == 1; charged != c.charged {
				t.Errorf("charged %v, want %v", charged, c.charged)
			}
			if said := strings.Contains(got.ResultsNote, "costs nothing"); said == c.charged {
				t.Errorf("results_note = %q", got.ResultsNote)
			}
			// It passes when the results of others are deleted.
			e.report(t, first.ID, builds.StatusFailed, 1)
			e.clock.Advance(4 * 24 * time.Hour)
			if err := e.gateway().Purge(bg); err != nil || e.used(t, "ws-1") != (builds.Usage{}) {
				t.Fatalf("after the retention time: %+v, %v", e.used(t, "ws-1"), err)
			}
			if _, err := e.submit2("ws-1", validSubmit()); err != nil {
				t.Errorf("then: %v", err)
			}
		})
	}
}

// The Mac, or the tool, sends a file again: its connection was lost and the first transfer
// still hangs here, only the answer got lost, or the pod was stopped in the middle. The
// first try must not take the room of the second.
func TestLimits_TheSameFileAgain(t *testing.T) {
	for limit, l := range map[string]builds.Limits{
		"for one customer": {Source: 1000 * kb, Result: 1000 * kb, CustomerBytes: 1900 * kb, StoredBytes: 9000 * kb},
		"for all":          {Source: 1000 * kb, Result: 1000 * kb, CustomerBytes: 9000 * kb, StoredBytes: 1900 * kb},
	} {
		for what, send := range map[string]func(pod *builds.Service, id, sum string, body io.Reader) error{
			"a source": func(pod *builds.Service, id, sum string, body io.Reader) error {
				_, err := pod.PutSource(bg, "ws-1", id, sum, 900*kb, body)
				return err
			},
			"a result": func(pod *builds.Service, id, sum string, body io.Reader) error {
				_, err := pod.PutResult(bg, id, "App.txt", sum, 900*kb, builds.Origin{ProviderID: "mac-1"}, body)
				return err
			},
		} {
			for why, first := range map[string]func(t *testing.T, e *restartEnv, id string){
				"the first hangs": func(t *testing.T, e *restartEnv, id string) {
					body, over := newBlocked(), make(chan error)
					go func() { over <- send(e.gateway(), id, sumOf("x"), body) }()
					<-body.begun
					t.Cleanup(func() {
						close(body.end)
						if err := <-over; !errors.Is(err, builds.ErrBrokenOff) || e.used(t, "ws-1").All != 1800*kb {
							t.Errorf("the first one: %v, counted %+v", err, e.used(t, "ws-1"))
						}
					})
				},
				"the answer was lost": func(t *testing.T, e *restartEnv, id string) {
					if err := send(e.gateway(), id, sumOf(strings.Repeat("x", 900*kb)), strings.NewReader(strings.Repeat("x", 900*kb))); err != nil {
						t.Fatal(err)
					}
				},
				"the pod was stopped": func(t *testing.T, e *restartEnv, id string) {
					place := map[string]string{"a source": "source", "a result": "results/App.txt"}[what]
					err := e.store.Reserve(bg, builds.StoredFile{Key: "builds/" + id + "/dead", Place: place, BuildID: id, WorkspaceID: "ws-1", Bytes: 900 * kb},
						func(builds.Usage) error { return nil })
					if err != nil {
						t.Fatal(err)
					}
				},
			} {
				t.Run(limit+"/"+what+"/"+why, func(t *testing.T) {
					e := newRestartEnv(t)
					e.limits = l
					req := validSubmit()
					if what == "a source" {
						req = uploadRequest()
					}
					b, other := e.submitted(t, req), e.submitted(t, validSubmit())
					first(t, e, b.ID)
					content := strings.Repeat("x", 900*kb)
					if err := send(e.gateway(), b.ID, sumOf(content), strings.NewReader(content)); err != nil {
						t.Errorf("the second try: %v", err)
					}
					// Nor that of another file, and that one finds what is really left.
					if err := e.sized(other.ID, "Other.txt", 900*kb); err != nil || e.used(t, "ws-1").All != 1800*kb {
						t.Errorf("another file: %v, counted %+v", err, e.used(t, "ws-1"))
					}
					if err := e.sized(other.ID, "One-more.txt", 200*kb); err == nil {
						t.Error("there was room for one more")
					}
				})
			}
		}
	}
}

// What a stopped pod has left is gone after some minutes. What is still on its way is not,
// however long it takes.
func TestLimits_WhatIsLeftOfATransfer(t *testing.T) {
	defer builds.SetTouchEvery(time.Millisecond)()
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	lost := "builds/" + b.ID + "/results/lost/b"
	if err := errors.Join(e.files.Put(bg, lost, "", strings.NewReader("12345")),
		e.store.Reserve(bg, builds.StoredFile{Key: lost, Place: "results/b", BuildID: b.ID, WorkspaceID: "ws-1", Bytes: 5}, func(builds.Usage) error { return nil })); err != nil {
		t.Fatal(err)
	}
	// Its file is stored, but workloads-svc does not answer yet.
	begun, goOn, over := make(chan struct{}), make(chan struct{}), make(chan error)
	e.beforeLookup = func() { close(begun); <-goOn }
	go func() { over <- e.sized(b.ID, "a", 4) }()
	<-begun
	sweep := func(want int64) {
		t.Helper()
		if err := e.gateway().Sweep(bg); err != nil || e.used(t, "ws-1").All != want {
			t.Errorf("counted %+v, want %d; %v", e.used(t, "ws-1"), want, err)
		}
	}
	e.clock.Advance(4 * time.Minute)
	sweep(4 + 5)
	for range 10 {
		e.clock.Advance(4 * time.Minute)
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			silent, err := e.store.Unclaimed(bg, e.clock.Now(), 10)
			if err != nil || time.Now().After(end) {
				t.Fatalf("nothing says that the transfer is alive: %v, %v", silent, err)
			}
			if !slices.ContainsFunc(silent, func(key string) bool { return key != lost }) {
				break
			}
		}
		sweep(4)
	}
	if keys := e.files.Keys(""); len(keys) != 1 {
		t.Errorf("left %v", keys)
	}
	close(goOn)
	if err := <-over; err != nil || len(e.stored(t, b.ID).Artifacts) != 1 {
		t.Errorf("the slow one: %v", err)
	}
	sweep(4)

	// The store does not delete: it still counts, and goes the next time.
	old := e.stored(t, b.ID).Artifacts[0].Key
	if _, err := e.store.Update(bg, b.ID, func(b *builds.Build) error { b.Artifacts = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(6 * time.Minute)
	e.files.Fail(errors.New("away"))
	if err := e.gateway().Sweep(bg); err == nil || !strings.Contains(err.Error(), old) || e.used(t, "ws-1").All != 4 {
		t.Errorf("the store does not delete: %v, counted %+v", err, e.used(t, "ws-1"))
	}
	e.files.Fail(nil)
	sweep(4) // others would come first
	e.clock.Advance(6 * time.Minute)
	sweep(0)
}

// At the end of the program the transfers are cut off. It must not be gone before they have
// said so.
func TestWait(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, uploadRequest())
	pod, bodies := e.gateway(), []*blocked{newBlocked(), newBlocked()}
	go func() { _, _ = pod.PutSource(bg, "ws-1", b.ID, sumOf("x"), 5, bodies[0]) }()
	go func() { _, _ = pod.PutResult(bg, b.ID, "a", sumOf("x"), 5, builds.Origin{}, bodies[1]) }()
	for _, body := range bodies {
		<-body.begun
		ctx, cancel := context.WithTimeout(bg, 50*time.Millisecond)
		if err := pod.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a transfer is under way: %v", err)
		}
		cancel()
	}
	for _, body := range bodies {
		close(body.end)
	}
	if err := pod.Wait(bg); err != nil || e.used(t, "ws-1").All != 0 {
		t.Errorf("%v, counted %+v", err, e.used(t, "ws-1"))
	}
}

// Our store is away, or loses what it has. A build that ends by that costs nothing. One
// whose file goes through after all is charged, whatever it ends by.
func TestStoreAway(t *testing.T) {
	why := errors.New("dial tcp 10.0.0.7:9000: refused")
	source := func(e *restartEnv, id string) error {
		_, f, err := e.gateway().OpenSource(bg, id)
		if err == nil {
			_, err = io.Copy(io.Discard, f)
		}
		return err
	}
	result := func(name string) func(e *restartEnv, id string) error {
		content := zipped(t, "Payload/App.app/App", "x")
		return func(e *restartEnv, id string) error {
			_, err := e.gateway().PutResult(bg, id, name, sumOf(content), int64(len(content)), builds.Origin{}, strings.NewReader(content))
			return err
		}
	}
	away := func(e *restartEnv) { e.files.Fail(why) }
	for name, c := range map[string]struct {
		fail func(e *restartEnv)
		do   func(e *restartEnv, id string) error
	}{
		"a result is not taken":           {away, result("App.txt")},
		"an archive cannot be read again": {func(e *restartEnv) { e.files.FailReads(0, why) }, result("App.ipa")},
		"the source is not there":         {away, source},
		"the source ends in the middle":   {func(e *restartEnv) { e.files.FailReads(3, why) }, source},
	} {
		for _, later := range []bool{false, true} {
			e := newRestartEnv(t)
			b := e.submitted(t, uploadRequest())
			if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf("the code"), 8, strings.NewReader("the code")); err != nil {
				t.Fatal(err)
			}
			e.report(t, b.ID, builds.StatusRunning, 0)
			c.fail(e)
			if err := c.do(e, b.ID); !errors.Is(err, builds.ErrStoreAway) || strings.Contains(err.Error(), "10.0.0.7") {
				t.Errorf("%s: %v", name, err)
			}
			e.files.Fail(nil)
			e.files.FailReads(0, nil)
			exit := int32(-1)
			if later {
				exit = 1
				if err := c.do(e, b.ID); err != nil {
					t.Errorf("%s, later: %v", name, err)
				}
			}
			e.clock.Advance(5 * time.Minute)
			got := e.report(t, b.ID, builds.StatusFailed, exit)
			if charged := len(e.meter.Events()) == 1; charged != later || strings.Contains(got.ResultsNote, "costs nothing") == later {
				t.Errorf("%s, goes through later: %v: charged %v, results_note %q", name, later, charged, got.ResultsNote)
			}
		}
	}
}

// Another file that goes through does not make up for the one that did not.
func TestStoreAway_OneOfTwoFiles(t *testing.T) {
	e := newRestartEnv(t)
	b := e.submitted(t, validSubmit())
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.files.Fail(errors.New("away"))
	_ = e.sized(b.ID, "a", 5)
	e.files.Fail(nil)
	if err := e.sized(b.ID, "b", 5); err != nil {
		t.Fatal(err)
	}
	if e.report(t, b.ID, builds.StatusFailed, -1); len(e.meter.Events()) != 0 {
		t.Error("the customer pays for it")
	}
}

// The room is not kept for a build, so whoever orders many is told in time.
func TestRoomLeft(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.Result, e.limits.CustomerBytes = 1<<20, 5<<20
	first := e.submitted(t, validSubmit())
	if err := e.sized(first.ID, "a", 512*kb); err != nil {
		t.Fatal(err)
	}
	none := validSubmit()
	none.ArtifactPaths = []string{}
	for range 5 {
		if left, warning, err := e.gateway().RoomLeft(bg, e.submitted(t, none)); err != nil || left != 4608*kb || warning != "" {
			t.Errorf("a build that returns nothing: %d KB left, %q, %v", left/kb, warning, err)
		}
	}
	for n := 1; n <= 5; n++ {
		left, warning, err := e.gateway().RoomLeft(bg, e.submitted(t, validSubmit()))
		// Four results of 1 MB fit, and the first build may still have one.
		if err != nil || left != 4608*kb || (warning != "") != (n > 3) {
			t.Errorf("order %d: %d KB left, %q, %v", n, left/kb, warning, err)
		}
		if n == 4 && warning != "4 MB are left for the files of your builds, and 4 others of yours that have not ended may need them too. "+
			"A result may have 1 MB. A build whose result finds no room fails and is charged all the same; room comes back 3 days after the end of a build" {
			t.Errorf("warning = %q", warning)
		}
	}
}

// Whose readers are too many decides what the customer can do about it.
func TestLimits_ReadersOfALog(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.LogReaders = 30
	pod := e.gateway()
	for n := range 100 {
		if _, err := pod.FollowLog("ws-" + string(rune('a'+n/30))); err != nil {
			t.Fatal(n, err)
		}
	}
	if _, err := pod.FollowLog("ws-a"); !errors.Is(err, builds.ErrTooManyReaders) || !strings.Contains(err.Error(), "at most 30") {
		t.Errorf("one with 30: %v", err)
	}
	if _, err := pod.FollowLog("ws-z"); !errors.Is(err, builds.ErrBusy) || strings.Contains(err.Error(), "yours") {
		t.Errorf("one with none: %v", err)
	}
}

// A build whose result found no room at first is charged if it succeeds after all, or if
// another Mac makes it.
func TestLimits_StoreFullOnlyForAWhile(t *testing.T) {
	for _, again := range []bool{false, true} {
		e := newRestartEnv(t)
		b := e.submitted(t, validSubmit())
		e.report(t, b.ID, builds.StatusRunning, 0)
		e.files.Fail(s3artifact.ErrFull) // the server itself says so
		if err := e.sized(b.ID, "App.txt", 10); !errors.Is(err, builds.ErrStoreFull) || e.used(t, "ws-1").All != 0 || len(e.stored(t, b.ID).StoreFailed) != 1 {
			t.Fatalf("%v, counted %+v", err, e.used(t, "ws-1"))
		}
		e.files.Fail(nil)
		st := workloadclient.State{Status: "succeeded", ProviderID: "mac-1", StartedAt: e.clock.Now()}
		if again {
			st.GivenBack = 1
		}
		e.clock.Advance(time.Minute)
		st.FinishedAt = e.clock.Now()
		if again {
			st.Status, st.ExitCode = "failed", 1
		} else if err := e.sized(b.ID, "App.txt", 10); err != nil {
			t.Fatal(err)
		}
		e.disp.SetState(b.ID, st)
		if got := e.reconcile(t, b.ID); len(e.meter.Events()) != 1 || strings.Contains(got.ResultsNote, "costs nothing") {
			t.Errorf("again %v: charged %d times, %+v", again, len(e.meter.Events()), got)
		}
	}
}

// Two files on their way do not both get the last room, and one that breaks off gives its
// room back.
func TestLimits_FilesOnTheirWayCount(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.Result, e.limits.StoredBytes = 1000*kb, 1500*kb
	one, other := e.submitted(t, validSubmit()), e.submitted(t, validSubmit())
	pod, body, over := e.gateway(), newBlocked(), make(chan error)
	go func() {
		_, err := pod.PutResult(bg, one.ID, "App.txt", sumOf("x"), 900*kb, builds.Origin{}, body)
		over <- err
	}()
	<-body.begun
	if u := e.used(t, "ws-1"); u.All != 900*kb || u.Customer != 900*kb {
		t.Errorf("counted %+v", u)
	}
	if err := e.sized(other.ID, "App.txt", 700*kb); !errors.Is(err, builds.ErrStoreFull) {
		t.Errorf("a second one: %v", err)
	}
	close(body.end)
	if err := <-over; !errors.Is(err, builds.ErrBrokenOff) || e.used(t, "ws-1").All != 0 {
		t.Errorf("%v, counted %+v", err, e.used(t, "ws-1"))
	}
	if err := e.sized(other.ID, "App.txt", 700*kb); err != nil {
		t.Errorf("then: %v", err)
	}
}

// Whatever becomes of a file, the count is what the store holds.
func TestLimits_TheCountFollowsTheStore(t *testing.T) {
	e := newRestartEnv(t)
	code := strings.Repeat("c", 100)
	b := e.submitted(t, uploadRequest())
	if _, err := e.gateway().PutSource(bg, "ws-1", b.ID, sumOf(code), 100, strings.NewReader(code)); err != nil {
		t.Fatal(err)
	}
	count := func(what string, want int64) {
		t.Helper()
		if u := e.used(t, "ws-1"); u.All != want || u.Customer != want || e.used(t, "ws-2").Customer != 0 {
			t.Errorf("%s: counted %+v, want %d", what, u, want)
		}
	}
	count("a source", 100)
	_ = e.sized(b.ID, "App.ipa", 40)
	count("an archive that is none", 100)
	if err := errors.Join(e.sized(b.ID, "a", 30), e.sized(b.ID, "b", 30), e.sized(b.ID, "b", 20)); err != nil {
		t.Fatal(err)
	}
	count("two results, one sent twice", 150)
	e.files.Fail(errors.New("unavailable"))
	_ = e.sized(b.ID, "b", 25)
	count("the store is away", 150)
	e.files.Fail(nil)

	e.report(t, b.ID, builds.StatusFailed, 1)
	count("the source goes with the end", 50)
	e.clock.Advance(4 * 24 * time.Hour)
	if err := e.gateway().Purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	count("after the retention time", 0)
}
