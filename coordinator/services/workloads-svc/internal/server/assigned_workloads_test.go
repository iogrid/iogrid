package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// recordingForwarder is a fake handlers.BuildGatewayForwarder that captures
// every ForwardStatus / ForwardLogs call so a test can assert the poll path
// propagates.
type recordingForwarder struct {
	calls    []fwdCall
	logCalls []logCall
	logErr   error
	from     handlers.Attempt // of the last file
}

type fwdCall struct {
	buildID    string
	providerID string
	status     string
	note       string
	exitCode   int32
}

type logCall struct {
	buildID string
	stream  string
	lines   []string
}

func (f *recordingForwarder) ServeFile(w http.ResponseWriter, r *http.Request, from handlers.Attempt, file string) {
	body, _ := io.ReadAll(r.Body)
	f.from = from
	fmt.Fprintf(w, "%s %s/%s round %d: %s", r.Method, from.BuildID, file, from.Round, body)
}

func (f *recordingForwarder) ForwardStatus(_ context.Context, buildID, providerID, status, note string, exitCode int32) error {
	f.calls = append(f.calls, fwdCall{buildID, providerID, status, note, exitCode})
	return nil
}

func (f *recordingForwarder) ForwardLogs(_ context.Context, buildID, stream string, lines []string) error {
	f.logCalls = append(f.logCalls, logCall{buildID, stream, lines})
	return f.logErr
}

// #740: the poll-dispatch status callback must forward to the build-gateway
// (routing key = the workload's "build_id" label). Without it a build that ran
// to exit 0 via poll stayed "dispatched" in the gateway forever, so metering +
// settle never fired. Mirrors the dispatch-stream forward (dispatch.go).
func TestAssignedWorkloadStatusForwardsToBuildGateway(t *testing.T) {
	st := store.NewInMemory()
	ctx := context.Background()
	const prov = "33333333-3333-3333-3333-333333333333"

	wl := &store.Workload{
		ID:     "wl-fwd",
		Type:   store.TypeIOSBuild,
		Status: store.StatusDispatched,
		Labels: map[string]string{"build_id": "bld-1"},
		IOSBuild: &store.IOSBuildSpec{
			RepoURL:      "https://github.com/iogrid/iogrid.git",
			GitRef:       "main",
			BuildCommand: "xcodebuild build",
		},
	}
	if err := st.CreateWorkload(ctx, wl); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAssignment(ctx, &store.Assignment{
		ID: "att-fwd", WorkloadID: "wl-fwd", ProviderID: prov, LatestStatus: store.StatusDispatched,
	}); err != nil {
		t.Fatal(err)
	}

	fwd := &recordingForwarder{}
	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, nil), BuildGateway: fwd, Log: slog.Default()}))
	srv := httptest.NewServer(r)
	defer srv.Close()

	body := `{"status":"succeeded","exit_code":0,"note":"done"}`
	resp, err := http.Post(srv.URL+"/v1/providers/"+prov+"/assigned-workloads/att-fwd/status",
		"application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status POST: want 200, got %d", resp.StatusCode)
	}

	if len(fwd.calls) != 1 {
		t.Fatalf("want exactly 1 forward to build-gateway, got %d", len(fwd.calls))
	}
	if c := fwd.calls[0]; c.buildID != "bld-1" || c.providerID != prov || c.status != "succeeded" || c.exitCode != 0 {
		t.Fatalf("unexpected forward: %+v", c)
	}
}

// Every poll reads the attempts of the last hours.
func TestNoteOfAMacHasALimit(t *testing.T) {
	st, ctx := store.NewInMemory(), context.Background()
	const mac = "55555555-5555-4555-8555-555555555555"
	if err := errors.Join(st.CreateWorkload(ctx, &store.Workload{ID: "wl", Type: store.TypeIOSBuild, Status: store.StatusRunning}),
		st.CreateAssignment(ctx, &store.Assignment{ID: "attempt", WorkloadID: "wl", ProviderID: mac, LatestStatus: store.StatusRunning})); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, nil)}))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/providers/"+mac+"/assigned-workloads/attempt/status",
		strings.NewReader(`{"status":"failed","exit_code":1,"note":"a\u0000b`+strings.Repeat("x", 1<<20)+`"}`)))
	wl, err := st.GetWorkload(ctx, "wl")
	if w.Code != 200 || err != nil || wl.Result == nil || !strings.HasPrefix(wl.Result.Note, "abx") || len(wl.Result.Note) > 5000 {
		t.Fatalf("%d, %v, %.300v", w.Code, err, wl)
	}
}

// What a Mac says about a build that has ended is kept for the build-gateway, which asks for
// it. Nothing of it makes a report fail: then nobody would know how the build has ended.
func TestReportSaysWhoFailedAndWhatTheMacHas(t *testing.T) {
	const mac = "55555555-5555-4555-8555-555555555555"
	for body, want := range map[string]store.Result{
		`"failure":"command","measured":{"xcode":"26.5"}`: {Failure: "command", Measured: `{"xcode":"26.5"}`},
		// A program from before that.
		`"note":""`: {},
		`"failure":"` + strings.Repeat("x", 500) + `","measured":"` + strings.Repeat("x", 40<<10) + `"`: {Failure: strings.Repeat("x", 32) + " (cut)"},
		`"failure":"a\u0000b"`: {Failure: "ab"}, // the database takes no zero byte
	} {
		st, ctx := store.NewInMemory(), context.Background()
		if err := errors.Join(st.CreateWorkload(ctx, &store.Workload{ID: "wl", Type: store.TypeIOSBuild, Status: store.StatusRunning}),
			st.CreateAssignment(ctx, &store.Assignment{ID: "attempt", WorkloadID: "wl", ProviderID: mac, LatestStatus: store.StatusRunning})); err != nil {
			t.Fatal(err)
		}
		r := chi.NewRouter()
		r.Group(Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, nil)}))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/providers/"+mac+"/assigned-workloads/attempt/status",
			strings.NewReader(`{"status":"failed","exit_code":65,`+body+`}`)))
		wl, err := st.GetWorkload(ctx, "wl")
		if w.Code != 200 || err != nil || wl.Status != store.StatusFailed || wl.Result == nil || wl.Result.ExitCode != 65 ||
			wl.Result.Failure != want.Failure || wl.Result.Measured != want.Measured {
			t.Errorf("%.80s: %d, %v, %+v", body, w.Code, err, wl.Result)
		}
	}
}

// A file comes with the number of Macs that had the build before, also of those that did
// not begin: the build-gateway tells by it whose files count.
func TestResultSaysWhoseItIs(t *testing.T) {
	st, ctx := store.NewInMemory(), context.Background()
	const mac = "55555555-5555-4555-8555-555555555555"
	if err := errors.Join(st.CreateWorkload(ctx, &store.Workload{
		ID: "wl", Type: store.TypeIOSBuild, Status: store.StatusRunning, GivenBack: 1, NotBegun: 2, Labels: map[string]string{"build_id": "bld"},
	}), st.CreateAssignment(ctx, &store.Assignment{ID: "attempt", WorkloadID: "wl", ProviderID: mac, LatestStatus: store.StatusRunning})); err != nil {
		t.Fatal(err)
	}
	fwd := &recordingForwarder{}
	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, nil), BuildGateway: fwd}))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("PUT", "/v1/providers/"+mac+"/assigned-workloads/attempt/artifacts/App.ipa", strings.NewReader("app")))
	if want := (handlers.Attempt{BuildID: "bld", ProviderID: mac, ID: "attempt", Round: 3}); w.Code != 200 || fwd.from != want {
		t.Errorf("%d, from %+v, want %+v", w.Code, fwd.from, want)
	}
}

// #763: the poll-dispatch log relay must forward build stdout/stderr to the
// build-gateway, routed by the workload's "build_id" label, so the customer's
// GET /v1/builds/{id}/logs SSE tail is non-empty (it was empty before — the
// runner captured logs but nothing forwarded them).
func TestAssignedWorkloadLogsForwardsToBuildGateway(t *testing.T) {
	st := store.NewInMemory()
	ctx := context.Background()
	const prov = "44444444-4444-4444-4444-444444444444"

	wl := &store.Workload{
		ID:       "wl-logs",
		Type:     store.TypeIOSBuild,
		Status:   store.StatusRunning,
		Labels:   map[string]string{"build_id": "bld-logs"},
		IOSBuild: &store.IOSBuildSpec{RepoURL: "https://github.com/iogrid/iogrid.git", GitRef: "main", BuildCommand: "xcodebuild build"},
	}
	if err := st.CreateWorkload(ctx, wl); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAssignment(ctx, &store.Assignment{
		ID: "att-logs", WorkloadID: "wl-logs", ProviderID: prov, LatestStatus: store.StatusRunning,
	}); err != nil {
		t.Fatal(err)
	}

	fwd := &recordingForwarder{}
	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, nil), BuildGateway: fwd, Log: slog.Default()}))
	srv := httptest.NewServer(r)
	defer srv.Close()

	body := `{"stream":"stdout","lines":["Xcode 26.5","Build version 17F42"]}`
	resp, err := http.Post(srv.URL+"/v1/providers/"+prov+"/assigned-workloads/att-logs/logs",
		"application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("logs POST: want 202, got %d", resp.StatusCode)
	}
	if len(fwd.logCalls) != 1 {
		t.Fatalf("want exactly 1 log forward, got %d", len(fwd.logCalls))
	}
	c := fwd.logCalls[0]
	if c.buildID != "bld-logs" || c.stream != "stdout" || len(c.lines) != 2 || c.lines[0] != "Xcode 26.5" {
		t.Fatalf("unexpected log forward: %+v", c)
	}
}

// #705: the poll endpoint serves a provider's dispatched-but-not-running
// iOS-build assignments so a remote daemon (whose server→client push half
// the edge drops) can pick them up by polling.
func TestAssignedWorkloadsPoll(t *testing.T) {
	st := store.NewInMemory()
	ctx := context.Background()
	const provA = "11111111-1111-1111-1111-111111111111"
	const provB = "22222222-2222-2222-2222-222222222222"

	// An iOS build dispatched to provider A.
	wl := &store.Workload{
		ID:     "wl-1",
		Type:   store.TypeIOSBuild,
		Status: store.StatusDispatched,
		IOSBuild: &store.IOSBuildSpec{
			RepoURL:      "https://github.com/iogrid/iogrid.git",
			GitRef:       "main",
			BuildCommand: "xcodebuild build",
		},
	}
	if err := st.CreateWorkload(ctx, wl); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAssignment(ctx, &store.Assignment{
		ID: "att-1", WorkloadID: "wl-1", ProviderID: provA, LatestStatus: store.StatusDispatched,
	}); err != nil {
		t.Fatal(err)
	}
	// An assignment already RUNNING (must NOT be served).
	if err := st.CreateAssignment(ctx, &store.Assignment{
		ID: "att-2", WorkloadID: "wl-1", ProviderID: provA, LatestStatus: store.StatusRunning,
	}); err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, nil)}))
	srv := httptest.NewServer(r)
	defer srv.Close()

	t.Run("provider A gets its pending iOS build", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/v1/providers/" + provA + "/assigned-workloads?protocol=2")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("want 200, got %d", resp.StatusCode)
		}
		var out struct {
			Count       int `json:"count"`
			Assignments []struct {
				AttemptID    string `json:"attempt_id"`
				RepoURL      string `json:"repo_url"`
				BuildCommand string `json:"build_command"`
			} `json:"assignments"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if out.Count != 1 {
			t.Fatalf("count = %d, want 1 (only the dispatched one; the RUNNING one is excluded)", out.Count)
		}
		if out.Assignments[0].AttemptID != "att-1" || out.Assignments[0].BuildCommand != "xcodebuild build" {
			t.Fatalf("unexpected assignment payload: %+v", out.Assignments[0])
		}
	})

	t.Run("status report drains the assignment from the poll list", func(t *testing.T) {
		// report terminal status for att-1 → it should leave the poll list.
		body := `{"status":"succeeded","exit_code":0}`
		resp, err := http.Post(srv.URL+"/v1/providers/"+provA+"/assigned-workloads/att-1/status",
			"application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status POST: want 200, got %d", resp.StatusCode)
		}
		// poll again → att-1 no longer dispatched.
		r2, err := http.Get(srv.URL + "/v1/providers/" + provA + "/assigned-workloads?protocol=2")
		if err != nil {
			t.Fatal(err)
		}
		defer r2.Body.Close()
		var out struct {
			Count int `json:"count"`
		}
		_ = json.NewDecoder(r2.Body).Decode(&out)
		if out.Count != 0 {
			t.Fatalf("after status drain, count = %d, want 0", out.Count)
		}
	})

	t.Run("the slash at the end changes nothing", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/v1/providers/" + provB + "/assigned-workloads/")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got %d", resp.StatusCode)
		}
	})

	t.Run("provider B gets nothing", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/v1/providers/" + provB + "/assigned-workloads?protocol=2")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Count int `json:"count"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if out.Count != 0 {
			t.Fatalf("provider B count = %d, want 0", out.Count)
		}
	})
}

// #843: a build that ended while its provider was away keeps its outcome. The
// late report is refused and does not reach the build-gateway, which would settle
// it, even if it names the status that was recorded.
func TestAssignedWorkloadStatus_LateReportRefused(t *testing.T) {
	const prov = "55555555-5555-5555-5555-555555555555"
	for _, tc := range []struct {
		name, report string
		// end ends the attempt without the provider; want is the build then.
		end  func(st store.Store) error
		want store.Status
	}{
		{"cancelled", "succeeded", func(st store.Store) error {
			return st.CancelWorkload(context.Background(), "wl-late", "customer")
		}, store.StatusCancelled},
		{"given up by the sweep", "failed", func(st store.Store) error {
			return st.UpdateAttempt(context.Background(), "wl-late", "att-late", func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
				w.Status, a.LatestStatus = store.StatusFailed, store.StatusFailed
				w.Result = &store.Result{TerminalStatus: "failed", ExitCode: -1, Abandoned: true}
				a.DeliveredAt = a.CreatedAt
				return a, nil
			})
		}, store.StatusFailed},
		{"taken back", "rejected", func(st store.Store) error {
			return st.UpdateAttempt(context.Background(), "wl-late", "att-late", func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
				w.Status, a.LatestStatus = store.StatusQueued, store.StatusRejected
				return a, nil
			})
		}, store.StatusQueued},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := store.NewInMemory()
			ctx := context.Background()
			if err := st.CreateWorkload(ctx, &store.Workload{
				ID: "wl-late", Type: store.TypeIOSBuild, Status: store.StatusDispatched,
				Labels: map[string]string{"build_id": "bld-late"}, IOSBuild: &store.IOSBuildSpec{RepoURL: "https://x/y.git"},
			}); err != nil {
				t.Fatal(err)
			}
			if err := st.CreateAssignment(ctx, &store.Assignment{
				ID: "att-late", WorkloadID: "wl-late", ProviderID: prov, LatestStatus: store.StatusDispatched,
			}); err != nil {
				t.Fatal(err)
			}
			if err := tc.end(st); err != nil {
				t.Fatal(err)
			}

			fwd := &recordingForwarder{}
			r := chi.NewRouter()
			r.Group(Mount(Deps{Store: st, Dispatcher: dispatcher.New(st, nil), BuildGateway: fwd, Log: slog.Default()}))
			srv := httptest.NewServer(r)
			defer srv.Close()
			resp, err := http.Post(srv.URL+"/v1/providers/"+prov+"/assigned-workloads/att-late/status",
				"application/json", strings.NewReader(`{"status":"`+tc.report+`","exit_code":0}`))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusConflict {
				t.Errorf("late report: got %d, want 409", resp.StatusCode)
			}
			if len(fwd.calls) != 0 {
				t.Errorf("late report was forwarded: %+v", fwd.calls)
			}
			if w, _ := st.GetWorkload(ctx, "wl-late"); w.Status != tc.want {
				t.Errorf("build is %q, want %s", w.Status, tc.want)
			}
		})
	}
}
