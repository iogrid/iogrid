package builds_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// The website shows each member what was ordered: his own builds only, neither the phones that ran nor a file from a device, and
// nothing of the order that could hold a secret.
func TestOrdered(t *testing.T) {
	st := store.NewInMemory(nil)
	svc := builds.NewService(builds.Options{Store: st, Dispatcher: workloadclient.NewInMemory(nil), Credit: credittest.New()})
	now := time.Now().UTC().Truncate(time.Second)
	done := now.Add(-time.Hour)
	made := []builds.Artifact{{Name: "Notes.apk", Key: "key-in-the-store"}}
	for i, b := range []builds.Build{
		{ID: "done", WorkspaceID: "ws", Status: builds.StatusSucceeded, GitURL: "https://me:hunter2@example.com/team/notes.git?token=hunter2", GitRef: "main", FinishedAt: &done,
			BuildCommand: "TOKEN=hunter2 make", EnvVars: map[string]string{"TOKEN": "hunter2"}, Job: builds.Job{Platform: "android", Source: builds.SourceGit, Artifacts: made}},
		{ID: "gone", WorkspaceID: "ws", Status: builds.StatusSucceeded, FinishedAt: &done, Job: builds.Job{Platform: "android", Source: builds.SourceUpload, Artifacts: made, PurgedAt: &now}},
		{ID: "failed", WorkspaceID: "ws", Status: builds.StatusFailed, FinishedAt: &done, StatusNote: "hunter2",
			Job: builds.Job{Platform: "ios", Source: builds.SourceUpload, Failure: builds.FailureCommand, ArtifactsOnFailure: made}},
		{ID: "a phone", WorkspaceID: "ws", Status: builds.StatusRunning, Job: builds.Job{Platform: "android", Source: builds.SourceUpload, DemoID: "d"}},
		{ID: "a file", WorkspaceID: "ws", Status: builds.StatusSucceeded, Job: builds.Job{Platform: "android", Source: builds.SourceDevice, Artifacts: made}},
		{ID: "theirs", WorkspaceID: "other", Status: builds.StatusSucceeded, Job: builds.Job{Platform: "android", Source: builds.SourceGit, Artifacts: made}},
	} {
		b.SubmittedAt = now.Add(-time.Duration(i) * time.Minute)
		if err := st.Create(t.Context(), &b, 5); err != nil {
			t.Fatal(b.ID, err)
		}
	}
	got, err := svc.Ordered(t.Context(), "ws")
	if err != nil || len(got) != 3 {
		t.Fatalf("%d builds, %v", len(got), err)
	}
	if o := got[0]; o.ID != "done" || o.Name != "notes" || o.GitRef != "main" || len(o.Results) != 1 || o.Results[0] != "Notes.apk" || o.ExpiresAt == nil {
		t.Errorf("done: %+v", o)
	}
	if o := got[1]; o.ID != "gone" || o.Name != "" || len(o.Results) != 0 || o.ExpiresAt != nil {
		t.Errorf("its results are deleted: %+v", o)
	}
	if o := got[2]; o.ID != "failed" || o.Failure != builds.FailureCommand || len(o.Results) != 0 {
		t.Errorf("failed: %+v", o)
	}
	raw, _ := json.Marshal(got)
	for _, secret := range []string{"hunter2", "TOKEN", "example.com", "key-in-the-store"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%q is in the answer", secret)
		}
	}
	if none, err := svc.Ordered(t.Context(), "nobody"); err != nil || none == nil || len(none) != 0 {
		t.Errorf("a workspace without builds: %v, %v", none, err)
	}
}

// No connected Mac can run it: the website, and whoever asks for the build, say that and what kind could.
func TestOrdered_NoneCan(t *testing.T) {
	st, macs := store.NewInMemory(nil), workloadclient.NewInMemory(nil)
	svc := builds.NewService(builds.Options{Store: st, Dispatcher: macs, Credit: credittest.New()})
	b := builds.Build{ID: "b", WorkspaceID: "ws", Status: builds.StatusQueued, SubmittedAt: time.Now(), Job: builds.Job{Platform: "ios", Source: builds.SourceGit}}
	if err := st.Create(t.Context(), &b, 5); err != nil {
		t.Fatal(err)
	}
	for _, none := range []bool{true, false} {
		state, want := workloadclient.State{Status: "queued", QueuePosition: 1}, ""
		if none {
			state.NoneCan, state.CouldRun, want = true, "a Mac with macOS 26 or newer", `"none_can":true,"could_run":"a Mac with macOS 26 or newer"`
		}
		macs.SetState("b", state)
		all, err := svc.Ordered(t.Context(), "ws")
		if err != nil {
			t.Fatal(err)
		}
		for what, v := range map[string]any{"the list": all, "the build": svc.Views(t.Context(), &b)} {
			raw, _ := json.Marshal(v)
			if strings.Contains(string(raw), "none_can") != none || !strings.Contains(string(raw), want) {
				t.Errorf("%s, %t: %s", what, none, raw)
			}
		}
	}
}

func TestOrdered_TheNameOfARepository(t *testing.T) {
	st := store.NewInMemory(nil)
	svc := builds.NewService(builds.Options{Store: st, Dispatcher: workloadclient.NewInMemory(nil), Credit: credittest.New()})
	for address, want := range map[string]string{
		"https://example.com/team/notes.git":    "notes",
		"https://example.com/team/notes/":       "notes",
		"https://example.com/notes#main":        "notes",
		"https://secret@example.com":            "",
		"https://secret@example.com/":           "",
		"https://example.com/a?at=/team/secret": "a",
		"secret":                                "",
		"":                                      "",
	} {
		ws := "ws " + address
		if err := st.Create(t.Context(), &builds.Build{ID: ws, WorkspaceID: ws, GitURL: address, Status: builds.StatusFailed}, 5); err != nil {
			t.Fatal(err)
		}
		if got, err := svc.Ordered(t.Context(), ws); err != nil || len(got) != 1 || got[0].Name != want {
			t.Errorf("%s: %+v, %v; want %q", address, got, err, want)
		}
	}
}

// The page of one build shows the film and the pictures of its tests, also when they have failed, and nothing else of its files.
func TestOneOrdered(t *testing.T) {
	st := store.NewInMemory(nil)
	svc := builds.NewService(builds.Options{Store: st, Dispatcher: workloadclient.NewInMemory(nil), Credit: credittest.New()})
	now := time.Now().UTC().Truncate(time.Second)
	files := []builds.Artifact{{Name: "tests.mp4", SizeBytes: 7}, {Name: "Demo.ipa"}, {Name: "1 Start.PNG", SizeBytes: 3}, {Name: "report.html"}, {Name: "drawing.svg"}}
	ios := func(j builds.Job) builds.Job {
		j.Platform = "ios"
		return j
	}
	for _, b := range []builds.Build{
		{ID: "done", Status: builds.StatusSucceeded, Job: ios(builds.Job{Source: builds.SourceUpload, Artifacts: files})},
		{ID: "failed", Status: builds.StatusFailed, Job: ios(builds.Job{Source: builds.SourceUpload, ArtifactsOnFailure: files})},
		{ID: "running", Status: builds.StatusRunning, Job: ios(builds.Job{Source: builds.SourceUpload, ArtifactsOnFailure: files})},
		{ID: "gone", Status: builds.StatusFailed, Job: ios(builds.Job{Source: builds.SourceUpload, ArtifactsOnFailure: files, PurgedAt: &now})},
		{ID: "going", Status: builds.StatusSucceeded, Job: ios(builds.Job{Source: builds.SourceUpload, Artifacts: files, Purging: true})},
		{ID: "a phone", Status: builds.StatusSucceeded, Job: ios(builds.Job{Source: builds.SourceUpload, DemoID: "d", Artifacts: files})},
		{ID: "a file", Status: builds.StatusSucceeded, Job: ios(builds.Job{Source: builds.SourceDevice, Artifacts: files})},
	} {
		b.WorkspaceID, b.SubmittedAt = "ws", now
		if b.Status.Terminal() {
			b.FinishedAt = &now
		}
		if err := st.Create(t.Context(), &b, 5); err != nil {
			t.Fatal(b.ID, err)
		}
	}
	for id, there := range map[string]bool{"done": true, "failed": true, "running": false, "gone": false, "going": false} {
		o, err := svc.OneOrdered(t.Context(), "ws", id)
		if err != nil || o.ID != id {
			t.Fatalf("%s: %+v, %v", id, o, err)
		}
		if there != (len(o.Shown) == 2) || there != (o.ShownUntil != nil) || o.Shown == nil {
			t.Fatalf("%s: %+v until %v", id, o.Shown, o.ShownUntil)
		}
		if there && (o.Shown[0] != builds.Shown{Name: "tests.mp4", Type: "video/mp4", SizeBytes: 7} || o.Shown[1] != builds.Shown{Name: "1 Start.PNG", Type: "image/png", SizeBytes: 3}) {
			t.Errorf("%s: %+v", id, o.Shown)
		}
		if _, _, err := svc.OpenShown(t.Context(), "ws", id, "Demo.ipa"); !errors.Is(err, builds.ErrNoSuchFile) {
			t.Errorf("%s: the app: %v", id, err)
		}
		if _, _, err := svc.OpenShown(t.Context(), "ws", id, "tests.mp4"); !there && !errors.Is(err, builds.ErrNoSuchFile) {
			t.Errorf("%s: the film: %v", id, err)
		}
	}
	for _, c := range [][2]string{{"ws", "a phone"}, {"ws", "a file"}, {"ws", "none"}, {"other", "done"}} {
		if o, err := svc.OneOrdered(t.Context(), c[0], c[1]); !errors.Is(err, builds.ErrNotFound) {
			t.Errorf("%q: %+v, %v", c, o, err)
		}
		if _, _, err := svc.OpenShown(t.Context(), c[0], c[1], "tests.mp4"); !errors.Is(err, builds.ErrNotFound) {
			t.Errorf("the film of %q: %v", c, err)
		}
	}
}
