package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

type part struct {
	run  string
	from uint64
	text string
}

type keptLogs struct {
	parts []part
	err   error
}

func (k *keptLogs) ForwardProgramLog(_ context.Context, run string, from *uint64, text string) error {
	p := part{run: run, text: text}
	if from != nil {
		p.from = *from
	}
	k.parts = append(k.parts, p)
	return k.err
}

// The poll and the reports of a computer are those of the contract, all the way from its first question.
func TestPrograms_PollsAndReportsOfTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/programs-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Polls []struct {
			Offer struct {
				Processor                             string
				CPUs                                  int
				Memory_mib, Card_memory_mib, Disk_mib int
				Internet, Only_ends                   bool
				AI                                    []string
			}
			Runs  []string
			Query string
		}
		Late []struct {
			Ago  int
			Body json.RawMessage
		}
		Reports []struct {
			Stage string
			End   *struct {
				Exit_code *int32
				Failure   string
			}
			Body json.RawMessage
		}
		Ends []struct {
			Why                  string
			Stays, Ready, Before bool
			Body                 json.RawMessage
			Copy                 string
			Again                bool
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Polls) == 0 || len(v.Reports) == 0 || len(v.Ends) == 0 || len(v.Late) == 0 {
		t.Fatal("the vectors have no polls, no reports, no ends or no late ones")
	}
	for _, c := range v.Polls {
		q, err := url.ParseQuery(c.Query)
		if err != nil {
			t.Fatal(err)
		}
		o := c.Offer
		want := store.Offer{Processor: o.Processor, CPUs: o.CPUs, MemoryMiB: o.Memory_mib, CardMemoryMiB: o.Card_memory_mib, DiskMiB: o.Disk_mib, Internet: o.Internet, Guard: 1, AI: o.AI, OnlyEnds: o.Only_ends}
		if m := macFromQuery("a", q); !reflect.DeepEqual(m.Program, want) || !m.Takes(store.PlatformProgram) || m.Takes(store.PlatformIOS) {
			t.Errorf("%s is read as %+v, %v", c.Query, m.Program, m.Platforms)
		} else if m.Runs == nil || strings.Join(m.Runs, ",") != strings.Join(c.Runs, ",") {
			t.Errorf("%s: %q run there", c.Query, m.Runs)
		}
		q.Del("program_guard")
		if m := macFromQuery("a", q); m.Program.Guard != 0 {
			t.Errorf("a program from before says nothing of its protections: %d", m.Program.Guard)
		}
		q.Del("runs")
		if m := macFromQuery("a", q); m.Runs != nil {
			t.Errorf("a program from before says nothing of what runs there: %q", m.Runs)
		}
	}

	logs := &keptLogs{}
	st := store.NewInMemory()
	d := dispatcher.New(st, nil)
	d.Trust = func(context.Context, string) (dispatcher.Trust, error) {
		return dispatcher.Trust{OwnerUserID: "owner"}, nil
	}
	d.ProgramJob = func(context.Context, string) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"arguments": json.RawMessage(`["--fast"]`)}, nil
	}
	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: d, ProgramLogs: logs}))
	srv := httptest.NewServer(r)
	defer srv.Close()
	call := func(method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+"/v1/providers/a/assigned-workloads"+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	ends := uint32(0)
	begin := func() (*store.Workload, string) {
		t.Helper()
		id := uuid.NewString()
		w := &store.Workload{ID: id, Type: store.TypeProgram, SubmittedByUserID: "owner", Labels: map[string]string{"build_id": "run of " + id},
			Program: &store.ProgramSpec{ProgramID: id, Copy: 1, Copies: 1, Image: "x@sha256:1", CPUs: 1, MemoryMiB: 512, EndsAfterSecs: ends}}
		if err := st.CreateWorkload(context.Background(), w); err != nil {
			t.Fatal(err)
		}
		_, body := call(http.MethodGet, "?"+v.Polls[0].Query, "")
		var got struct{ Assignments []map[string]any }
		if err := json.Unmarshal([]byte(body), &got); err != nil || len(got.Assignments) != 1 || got.Assignments[0]["run_id"] != "run of "+id || got.Assignments[0]["processor"] != "amd64" || got.Assignments[0]["arguments"] == nil {
			t.Fatalf("it gets %s", body)
		}
		return w, "/" + got.Assignments[0]["attempt_id"].(string)
	}
	state := func(w *store.Workload) *store.Workload {
		t.Helper()
		got, err := st.GetWorkload(context.Background(), w.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	w, attempt := begin()
	for _, bad := range []string{`{"status":"running"}`, `{"status":"running","stage":"flying"}`, `{"status":"rejected"}`} {
		if code, _ := call(http.MethodPost, attempt+"/status", bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	for _, c := range v.Reports {
		if c.End != nil && state(w).Status.Terminal() {
			w, attempt = begin()
		}
		if code, body := call(http.MethodPost, attempt+"/status", string(c.Body)); code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.Body, code, body)
		}
		got := state(w)
		if c.Stage != "" {
			a, err := st.AssignmentsForWorkload(context.Background(), w.ID)
			if err != nil || got.Status != store.StatusRunning || a[0].Stage != c.Stage || got.StartedAt.IsZero() != (c.Stage != "ready") {
				t.Errorf("%s: %s, %+v (%v)", c.Body, got.Status, a[0], err)
			}
			continue
		}
		if !got.Status.Terminal() || got.Result.Failure != c.End.Failure && c.End.Failure != "" || c.End.Exit_code != nil && got.Result.ExitCode != *c.End.Exit_code {
			t.Errorf("%s: %s, %+v", c.Body, got.Status, got.Result)
		}
	}

	// An end that is heard late, of a run that was ready two hours ago.
	for _, c := range v.Late {
		w, attempt := begin()
		if code, body := call(http.MethodPost, attempt+"/status", `{"status":"running","stage":"ready"}`); code != http.StatusOK {
			t.Fatalf("%d %s", code, body)
		}
		ready := time.Now().Add(-2 * time.Hour)
		if err := st.UpdateAttempt(context.Background(), w.ID, attempt[1:], func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
			w.StartedAt = ready
			return a, nil
		}); err != nil {
			t.Fatal(err)
		}
		if code, body := call(http.MethodPost, attempt+"/status", string(c.Body)); code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.Body, code, body)
		}
		if ran := state(w).FinishedAt.Sub(ready).Round(time.Minute); ran != 2*time.Hour-time.Duration(c.Ago)*time.Second {
			t.Errorf("%s: it ran for %v", c.Body, ran)
		}
	}

	// How a run ends: build-gateway reads the words of the computer as they are, and the computer does not get a
	// program again that it has not kept for long.
	for _, c := range v.Ends {
		ends = 0
		if !c.Stays {
			ends = 3600
		}
		w, attempt := begin()
		if c.Ready {
			if code, body := call(http.MethodPost, attempt+"/status", `{"status":"running","stage":"ready"}`); code != http.StatusOK {
				t.Fatalf("%s: %d %s", c.Why, code, body)
			}
		}
		if code, body := call(http.MethodPost, attempt+"/status", string(c.Body)); code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.Why, code, body)
		}
		var said struct {
			Status, Failure string
			Retry           bool
		}
		if err := json.Unmarshal(c.Body, &said); err != nil {
			t.Fatal(err)
		}
		got := state(w)
		if string(got.Status) != said.Status || got.Result.Failure != said.Failure || got.Result.Retry != said.Retry || got.StartedAt.IsZero() == c.Ready {
			t.Errorf("%s: %s, %+v", c.Why, got.Status, got.Result)
		}
		if c.Copy == "waiting" && got.Result.HandedBack == c.Again {
			t.Errorf("%s: may the computer have it again? %+v", c.Why, got.Result)
		}
	}
	ends = 0

	// What it has written, also in the seconds in which it ends.
	w, attempt = begin()
	if code, body := call(http.MethodPost, attempt+"/logs", `{"from":0,"text":"one"}`); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, body)
	}
	if err := st.CancelWorkload(context.Background(), w.ID, "stopped"); err != nil {
		t.Fatal(err)
	}
	if code, body := call(http.MethodPost, attempt+"/logs", `{"from":3,"text":"two"}`); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, body)
	}
	run := w.Labels["build_id"]
	if len(logs.parts) != 2 || logs.parts[0] != (part{run, 0, "one"}) || logs.parts[1] != (part{run, 3, "two"}) {
		t.Errorf("passed on: %+v", logs.parts)
	}
	logs.err = handlers.ErrBuildOver
	if code, _ := call(http.MethodPost, attempt+"/logs", `{"from":6,"text":"three"}`); code != http.StatusConflict {
		t.Errorf("nobody wants it any more: %d", code)
	}
}
