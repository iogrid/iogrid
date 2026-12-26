package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// The examples of the contract for Android (docs/contracts/builds-v1) that this service reads.
type contract struct {
	Polls struct {
		Cases []struct {
			Name, Query string
			Platforms   []string
			MemoryMiB   int `json:"memory_mib"`
			MachinesMiB int `json:"machines_mib"`
			Images      []string
		}
	}
	Choices struct {
		Cases []struct {
			Name, Query string
			Trusted     bool
			Order       struct {
				Platform, Image string
				MemoryMiB       uint32 `json:"memory_mib"`
				AnyOwner        bool   `json:"any_owner"`
			}
			Gets bool
		}
	}
	Assignments struct {
		Cases []struct {
			Name, Does, Platform string
			Assignment           map[string]any
		}
	}
}

func readContract(t *testing.T) (c contract) {
	t.Helper()
	raw, err := os.ReadFile("../../../../../docs/contracts/builds-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Polls.Cases) < 7 || len(c.Choices.Cases) < 16 || len(c.Assignments.Cases) < 7 {
		t.Fatalf("only %d polls, %d choices, %d assignments", len(c.Polls.Cases), len(c.Choices.Cases), len(c.Assignments.Cases))
	}
	return c
}

func TestPollsOfTheContract(t *testing.T) {
	for _, c := range readContract(t).Polls.Cases {
		q, err := url.ParseQuery(c.Query)
		if err != nil {
			t.Fatal(err)
		}
		m := macFromQuery("mac", q)
		if m.Platforms == nil || !slices.Equal(m.Platforms, c.Platforms) || m.MemoryMiB != c.MemoryMiB || m.MachinesMiB != c.MachinesMiB || !slices.Equal(m.Images, c.Images) {
			t.Errorf("%s: understood %+v", c.Name, m)
		}
	}
}

// onePoll puts one build into the queue and returns what a Mac that asks for the first time gets.
func onePoll(t *testing.T, w *store.Workload, job map[string]json.RawMessage, trusted bool, query string) []map[string]any {
	t.Helper()
	st := store.NewInMemory()
	w.ID, w.Status, w.SubmittedAt = uuid.NewString(), store.StatusQueued, time.Now()
	if w.Labels == nil {
		w.Labels = map[string]string{}
	}
	w.Labels["build_id"] = "bld_1"
	if err := st.CreateWorkload(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	d := dispatcher.New(st, nil)
	d.Trust = func(context.Context, string) (dispatcher.Trust, error) {
		return dispatcher.Trust{Trusted: trusted}, nil
	}
	d.Job = func(context.Context, string) (map[string]json.RawMessage, error) { return job, nil }
	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: d}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/providers/"+uuid.NewString()+"/assigned-workloads?"+query, nil))
	var got struct{ Assignments []map[string]any }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return got.Assignments
}

// A build that names no version, on a Mac that has another image than the first one: all that its program reads belongs to the image that it
// has. A program that finds a version beside an image with another one ends the build.
func TestAssignment_IsForTheImageThatTheMacHas(t *testing.T) {
	const newer, older = "ghcr.io/cirruslabs/macos-tahoe-xcode@sha256:5", "ghcr.io/cirruslabs/macos-sequoia-xcode@sha256:6"
	for _, c := range []struct{ has, image, version string }{{older, older, "26.6"}, {newer, newer, "26.5"}, {older + "," + newer, newer, "26.5"}} {
		w := &store.Workload{
			Type: store.TypeIOSBuild, IOSBuild: &store.IOSBuildSpec{RepoURL: "https://example.com/shop.git", BuildCommand: "make", TartImage: newer},
			Labels: map[string]string{store.LabelAnyOf: `[{"version":"26.5","image":"` + newer + `"},{"version":"26.6","image":"` + older + `"}]`},
		}
		job := map[string]json.RawMessage{"xcode_version": json.RawMessage(`"26.5"`), "source": json.RawMessage(`"git"`)}
		got := onePoll(t, w, job, false, url.Values{"protocol": {"2"}, "runner": {"tart"}, "max_builds": {"1"}, "images": {c.has}, "cannot_fetch": {"no space"}, "off_done": {"0"}}.Encode())
		if len(got) != 1 {
			t.Fatalf("a Mac with %s gets %v", c.has, got)
		}
		if one := got[0]; one["tart_image"] != c.image || one["image"] != c.image || one["xcode_version"] != c.version || one["source"] != "git" {
			t.Errorf("a Mac with %s reads %v", c.has, one)
		}
	}
}

func TestChoicesOfTheContract(t *testing.T) {
	for _, c := range readContract(t).Choices.Cases {
		w := &store.Workload{}
		switch c.Order.Platform {
		case "ios":
			w.Type, w.IOSBuild = store.TypeIOSBuild, &store.IOSBuildSpec{RepoURL: "https://example.com/shop.git", BuildCommand: "make", TartImage: c.Order.Image}
		case "android":
			w.Type, w.AndroidBuild = store.TypeAndroidBuild, &store.AndroidBuildSpec{
				RepoURL: "https://example.com/shop.git", BuildCommand: "make", Image: c.Order.Image, CPU: 4,
				MemoryMiB: c.Order.MemoryMiB, TimeoutSecs: 3600, AnyOwner: c.Order.AnyOwner,
			}
		default:
			t.Fatalf("%s: platform %q", c.Name, c.Order.Platform)
		}
		if got := onePoll(t, w, nil, c.Trusted, c.Query); len(got) == 1 != c.Gets {
			t.Errorf("%s: it gets %v, want %v", c.Name, got, c.Gets)
		}
	}
}

// What this service writes is what the program of the provider reads there: the fields of
// each example that names its platform and is good, with the same content.
func TestAssignmentsOfTheContract(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range readContract(t).Assignments.Cases {
		in := c.Assignment
		if c.Does != "build" || in["platform"] == nil {
			continue
		}
		seen[c.Platform] = true
		text := func(name string) string { s, _ := in[name].(string); return s }
		number := func(name string) uint32 { f, _ := in[name].(float64); return uint32(f) }
		job := map[string]json.RawMessage{}
		for _, name := range []string{"source", "source_sha256", "env", "secrets", "artifact_paths", "timeout_secs", "xcode_version"} {
			if v, ok := in[name]; ok {
				job[name], _ = json.Marshal(v)
			}
		}
		w := &store.Workload{Type: store.TypeIOSBuild}
		if c.Platform == "android" {
			w.Type, w.AndroidBuild = store.TypeAndroidBuild, &store.AndroidBuildSpec{
				Upload: text("source") == "upload", RepoURL: text("repo_url"), GitRef: text("git_ref"), BuildCommand: text("build_command"),
				Image: text("image"), CPU: number("cpu"), MemoryMiB: number("memory_mib"), TimeoutSecs: number("timeout_secs"),
			}
			// An older build-gateway could add it, and a program could take it for an order of its own.
			job["xcode_version"], job["tart_image"] = json.RawMessage(`"26.5"`), json.RawMessage(`"iogrid-ios:5"`)
		} else {
			w.IOSBuild = &store.IOSBuildSpec{RepoURL: text("repo_url"), GitRef: text("git_ref"), BuildCommand: text("build_command"), TartImage: text("tart_image"), CPU: number("cpu")}
		}
		all := onePoll(t, w, job, true, "protocol=2&runner=tart&max_builds=2&platforms=ios%2Candroid&memory_mib=12288&images=iogrid-android%3A1")
		if len(all) != 1 {
			t.Fatalf("%s: %d assignments", c.Name, len(all))
		}
		got := all[0]
		for name, want := range in {
			if name != "attempt_id" && !reflect.DeepEqual(got[name], want) {
				t.Errorf("%s: %s is %v, want %v", c.Name, name, got[name], want)
			}
		}
		more := []string{"attempt_id", "workload_id", "deadline"}
		if c.Platform == "ios" { // older programs know them
			more = append(more, "upload_url", "artifact_guest_path", "artifact_bucket", "artifact_prefix")
		}
		for name := range got {
			if _, ok := in[name]; !ok && !slices.Contains(more, name) {
				t.Errorf("%s: %s is no field of it", c.Name, name)
			}
		}
	}
	if !seen["ios"] || !seen["android"] {
		t.Fatalf("no good example for each platform: %v", seen)
	}
}
