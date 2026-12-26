package builds_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// With the integration tag the tests with restartEnv run on Postgres.

func androidRequest() builds.SubmitRequest {
	return builds.SubmitRequest{Platform: builds.PlatformAndroid, GitURL: "https://example.com/shop.git", GitRef: "main",
		BuildCommand: "./gradlew assembleRelease"}
}

func TestAndroid_OffByDefault(t *testing.T) {
	e := newRestartEnv(t)
	if _, err := e.gateway().Submit(bg, "ws-1", "u-1", "free", androidRequest()); !errors.Is(err, builds.ErrPlatformOff) {
		t.Fatalf("an order for Android: %v", err)
	}
	wrong := androidRequest()
	wrong.Platform = "windows"
	var ve *builds.ErrValidation
	if _, err := e.gateway().Submit(bg, "ws-1", "u-1", "free", wrong); !errors.As(err, &ve) || ve.Field != "platform" {
		t.Fatalf("an order for another platform: %v", err)
	}
	if n := len(e.disp.Submissions()); n != 0 {
		t.Fatalf("%d submissions", n)
	}
}

// An order for Android from its beginning to its bill, each call by a pod that knows only
// what is stored.
func TestAndroid_FromTheOrderToTheBill(t *testing.T) {
	e := newRestartEnv(t)
	e.android = true
	e.disp.FailNextSubmit(errors.New("workloads-svc is away"))
	b := e.submitted(t, androidRequest())
	if b.Platform != builds.PlatformAndroid || b.XcodeVersion != "" || b.Status != builds.StatusQueued || len(b.ArtifactPaths) != 5 {
		t.Fatalf("build = %+v", b)
	}

	// Switched off in between: the order goes on, and as what it is.
	e.android = false
	e.clock.Advance(2 * time.Minute)
	if got := e.reconcile(t, b.ID); got.Status != builds.StatusDispatched || got.Platform != builds.PlatformAndroid {
		t.Fatalf("build = %+v", got)
	}
	subs := e.disp.Submissions()
	if len(subs) != 1 || subs[0].Android == nil || *subs[0].Android != (workloadclient.Machine{Image: "iogrid-android:1", CPU: 4, MemoryMiB: 12288}) ||
		subs[0].TartImage != "" || subs[0].NeedsTrustedMac {
		t.Fatalf("submissions = %+v", subs)
	}
	job, err := e.gateway().Job(bg, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := json.Marshal(job); err != nil || strings.Contains(string(raw), "xcode") || job.TimeoutSecs != builds.DefaultTimeoutSecs {
		t.Fatalf("job = %s, %v", raw, err)
	}

	e.report(t, b.ID, builds.StatusRunning, 0)
	e.clock.Advance(time.Minute)
	e.disp.SetState(b.ID, workloadclient.State{Status: "dispatched", GivenBack: 1})
	if got := e.reconcile(t, b.ID); got.StatusNote != "the machine that had the build disappeared, another one starts it anew" {
		t.Fatalf("the customer reads %q", got.StatusNote)
	}
	e.disp.SetState(b.ID, workloadclient.State{Status: "running", ProviderID: "mac-1", GivenBack: 1, StartedAt: e.clock.Now()})
	e.report(t, b.ID, builds.StatusRunning, 0)
	e.clock.Advance(5*time.Minute + time.Second)

	apk := func(names ...string) string {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for _, name := range names {
			if _, err := w.Create(name); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if err := e.result(b.ID, "app-release-unsigned.apk", apk("AndroidManifest.xml", "res/a.xml", "res/A.xml"), 1); err != nil {
		t.Fatalf("a shrunk app: %v", err)
	}
	for name, content := range map[string]string{"app-release.aab": apk("base/dex/a", "base/dex/a"), "App.APK": apk("../a")} {
		var p *archive.Problem
		if err := e.result(b.ID, name, content, 1); !errors.As(err, &p) {
			t.Errorf("%s: %v", name, err)
		}
	}

	e.report(t, b.ID, builds.StatusSucceeded, 0)
	events := e.meter.Events()
	if len(events) != 1 || events[0].Platform != builds.PlatformAndroid || events[0].BillableMinutes != 6 {
		t.Fatalf("metered %+v", events)
	}
	if got := e.stored(t, b.ID); len(got.Artifacts) != 1 || got.Platform != builds.PlatformAndroid {
		t.Fatalf("build = %+v", got)
	}
}

// taker is workloads-svc, which writes down what it gets.
type taker struct {
	workloadsv1connect.UnimplementedWorkloadSubmissionServiceHandler
	got *workloadsv1.Workload
}

func (f *taker) SubmitWorkload(_ context.Context, r *connect.Request[workloadsv1.SubmitWorkloadRequest]) (*connect.Response[workloadsv1.SubmitWorkloadResponse], error) {
	f.got = r.Msg.GetWorkload()
	return connect.NewResponse(&workloadsv1.SubmitWorkloadResponse{Workload: &workloadsv1.Workload{
		Id: f.got.GetId(), Labels: map[string]string{"understands_protocol": "2"},
	}}), nil
}

// readContract reads the examples of docs/contracts/builds-v1.
func readContract(t *testing.T, into any) {
	t.Helper()
	raw, err := os.ReadFile("../../../../../docs/contracts/builds-v1/vectors.json")
	if err == nil {
		err = json.Unmarshal(raw, into)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Each hand-over that workloads-svc takes is what an order of ours becomes.
func TestAndroid_HandoversOfTheContract(t *testing.T) {
	var c struct {
		Handovers struct {
			Cases []struct {
				Name     string
				Refused  bool
				Workload json.RawMessage
			}
		}
	}
	readContract(t, &c)
	const workspace = "7d3f1c52-0b2e-4c0a-9d55-6f1f6a1c0001"
	orders := map[string]builds.SubmitRequest{
		"public code":                {GitURL: "https://example.com/shop.git", GitRef: "main", BuildCommand: "./gradlew assembleRelease"},
		"the source of the customer": {Source: builds.SourceUpload, BuildCommand: "./gradlew bundleRelease"},
		"a demo": {Source: builds.SourceUpload, BuildCommand: "bash demo/run.sh", DemoID: "demo-1", TimeoutSecs: builds.NoTimeLimit,
			EnvVars: map[string]string{"DEMO_ID": "demo-1"}, Secrets: map[string]string{"DEMO_DEVICE_KEY": "made-up"}},
	}
	f := &taker{}
	_, h := workloadsv1connect.NewWorkloadSubmissionServiceHandler(f)
	srv := httptest.NewServer(h)
	defer srv.Close()
	e := newRestartEnv(t)
	gateway := builds.NewService(builds.Options{Store: e.store, Dispatcher: workloadclient.NewConnect(srv.URL, srv.Client()),
		Storage: e.files, Sealer: testSealer, Limits: e.limits, Now: e.clock.Now, Android: true, Credit: e.credit})
	seen := 0
	for _, want := range c.Handovers.Cases {
		if want.Refused {
			continue
		}
		seen++
		req, ok := orders[want.Name]
		if !ok {
			t.Errorf("%s: this test has no order for it", want.Name)
			continue
		}
		req.Platform = builds.PlatformAndroid
		b, err := gateway.Submit(bg, workspace, "", "free", req)
		if send := gateway.PutSource; err == nil && b.Source == builds.SourceUpload {
			if b.DemoID != "" {
				send = gateway.PutDemoSource
			}
			_, err = send(bg, workspace, b.ID, sumOf("code"), -1, strings.NewReader("code"))
		}
		if err != nil || f.got.GetLabels()["build_id"] != b.ID {
			t.Fatalf("%s: %v, %+v", want.Name, err, f.got)
		}
		w := &workloadsv1.Workload{}
		if err := protojson.Unmarshal(want.Workload, w); err != nil {
			t.Fatal(err)
		}
		// The example has a number of its own, and says nothing about the rest.
		w.Id, w.Priority, w.Labels["build_id"] = f.got.GetId(), f.got.GetPriority(), b.ID
		if !proto.Equal(w, f.got) {
			t.Errorf("%s:\n got %s\nwant %s", want.Name, protojson.Format(f.got), protojson.Format(w))
		}
	}
	if seen != len(orders) {
		t.Fatalf("%d hand-overs in the contract, %d orders here", seen, len(orders))
	}
}

func TestAndroid_KeysOfTheContract(t *testing.T) {
	var c struct {
		Keys struct {
			Cases []struct {
				Name, Value string
				Refused     bool
			}
		}
		Results struct {
			Patterns          []string
			PatternsOnFailure []string `json:"patterns_on_failure"`
		}
	}
	readContract(t, &c)
	if len(c.Keys.Cases) == 0 || len(c.Results.Patterns) == 0 || len(c.Results.PatternsOnFailure) == 0 {
		t.Fatal("the contract has no example")
	}
	e := newRestartEnv(t)
	e.android = true
	e.limits.OpenBuilds = 100
	for _, k := range c.Keys.Cases {
		for _, platform := range []string{builds.PlatformAndroid, builds.PlatformIOS} {
			req := builds.SubmitRequest{Platform: platform, Source: builds.SourceUpload, BuildCommand: "make", Secrets: map[string]string{k.Name: k.Value}}
			b, err := e.gateway().Submit(bg, "ws-1", "u-1", "free", req)
			var ve *builds.ErrValidation
			switch {
			case k.Refused && platform == builds.PlatformAndroid:
				if !errors.As(err, &ve) || ve.Field != "secrets" || strings.Contains(fmt.Sprint(err), k.Value) {
					t.Errorf("%s in an order for %s: %v", k.Name, platform, err)
				}
			case err != nil:
				t.Errorf("%s in an order for %s: %v", k.Name, platform, err)
			case platform == builds.PlatformAndroid && !slices.Equal(b.ArtifactPaths, c.Results.Patterns):
				t.Errorf("an order without patterns has %q", b.ArtifactPaths)
			case b.ArtifactPathsOnFailure != nil:
				t.Errorf("an order for %s that names no files of a failed build has %q", platform, b.ArtifactPathsOnFailure)
			}
		}
	}
	// What the order tool names for a failed build is an order that the service takes as it is.
	req := androidRequest()
	req.ArtifactPathsOnFailure = c.Results.PatternsOnFailure
	if b := e.submitted(t, req); !slices.Equal(b.ArtifactPathsOnFailure, c.Results.PatternsOnFailure) {
		t.Errorf("the patterns of the tool have become %q", b.ArtifactPathsOnFailure)
	}
}

// The customer pays for the time that these files take. So only who names them gets them, and an
// order from before there were any ends as it always has: with nothing kept, and no word about it.
func TestAndroid_FilesOfAFailedBuild(t *testing.T) {
	failed := workloadclient.State{Status: "failed", ExitCode: 1, Failure: "command"}
	none, own := []string{}, []string{"logs/**"}
	for name, c := range map[string]struct{ paths, onFailure, want []string }{
		"nothing is said, as v0.1.5-cli": {},
		"other results":                  {paths: own},
		"no results":                     {paths: none},
		"no results, but these":          {paths: none, onFailure: own, want: own},
		"nothing of a failed build":      {onFailure: none},
		"these of a failed build":        {onFailure: own, want: own},
	} {
		e := newRestartEnv(t)
		e.android = true
		req := androidRequest()
		req.ArtifactPaths, req.ArtifactPathsOnFailure = c.paths, c.onFailure
		b := e.submitted(t, req)
		job, err := e.gateway().Job(bg, b.ID)
		if err != nil || !slices.Equal(job.ArtifactPathsOnFailure, c.want) {
			t.Fatalf("%s: the program hears %q, %v", name, job.ArtifactPathsOnFailure, err)
		}
		if raw, err := json.Marshal(job); err != nil || strings.Contains(string(raw), "on_failure") != (len(c.want) > 0) {
			t.Errorf("%s: the program reads %s, %v", name, raw, err)
		}
		e.report(t, b.ID, builds.StatusRunning, 0)
		if len(c.want) == 0 {
			var ve *builds.ErrValidation
			if err := e.onFailure(b.ID, "tests.zip", "the film", 0); !errors.As(err, &ve) || ve.Field != "artifact_paths_on_failure" {
				t.Errorf("%s: a file that nobody asked for: %v", name, err)
			}
		}
		got := e.ends(t, b.ID, failed)
		if note := "if the machine has reported the end"; strings.Contains(got.ResultsNote, note) != (len(c.want) > 0) || strings.Contains(got.ResultsNote, "Mac") {
			t.Errorf("%s: the customer reads %q", name, got.ResultsNote)
		}
		if len(c.want) == 0 && (len(got.ArtifactsOnFailure) != 0 || got.ResultsNote != "" || len(e.files.Keys("")) != 0) {
			t.Errorf("%s: left are %+v with %q, stored %v", name, got.ArtifactsOnFailure, got.ResultsNote, e.files.Keys(""))
		}
	}
}

// Both platforms go through the same machines and the same calls. A statement says what was
// built, so one about the other platform is not about this build.
func TestAndroid_SignedAsWhatItIs(t *testing.T) {
	for _, c := range []struct {
		order       builds.SubmitRequest
		right, bad  string
		rightFailed string
		badFailed   string
	}{
		{androidRequest(), "android", "git", "android_failed", "failed"},
		{validSubmit(), "git", "android", "failed", "android_failed"},
	} {
		e := newRestartEnv(t)
		e.android = true
		c.order.ArtifactPathsOnFailure = []string{"logs/**"}
		for _, end := range []struct {
			right, bad string
			put        func(id, name, content string, round int) error
			state      workloadclient.State
		}{
			{c.right, c.bad, e.result, workloadclient.State{Status: "succeeded"}},
			{c.rightFailed, c.badFailed, e.onFailure, workloadclient.State{Status: "failed", ExitCode: 65, Failure: "command"}},
		} {
			b := e.submitted(t, c.order)
			e.report(t, b.ID, builds.StatusRunning, 0)
			if err := end.put(b.ID, "a.txt", "the file", 0); err != nil {
				t.Fatal(err)
			}
			var ve *builds.ErrValidation
			if err := e.state(b.ID, about(t, macSample(t, end.bad), b.ID, "attempt-1", "a.txt", "the file"), 0); !errors.As(err, &ve) ||
				!strings.Contains(ve.Message, "is not about a build for "+b.Platform) {
				t.Errorf("%s at a build for %s: %v", end.bad, b.Platform, err)
			}
			if err := e.state(b.ID, about(t, macSample(t, end.right), b.ID, "attempt-1", "a.txt", "the file"), 0); err != nil {
				t.Errorf("%s at a build for %s: %v", end.right, b.Platform, err)
			}
			if got := e.ends(t, b.ID, end.state); got.Statement == nil {
				t.Errorf("%s: the end took the statement away", end.right)
			}
		}
	}
}
