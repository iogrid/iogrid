package store

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// theirs stands in every text of the workloads below, whatever field holds it.
const theirs = "ada"

var then = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// fill gives every field of v a value, so that a field that is added later is in these tests too.
func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(then))
			return
		}
		for i := range v.NumField() {
			fill(v.Field(i))
		}
	case reflect.Map:
		key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(key)
		fill(value)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, value)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.String:
		v.SetString(theirs)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint32, reflect.Uint64:
		v.SetUint(7)
	default:
		panic("fill does not know " + v.Kind().String())
	}
}

func full(workspace, kind string, status Status) *Workload {
	w := &Workload{}
	fill(reflect.ValueOf(w).Elem())
	w.ID, w.WorkspaceID, w.SubmittedByUserID, w.Priority = uuid.NewString(), workspace, uuid.NewString(), "high"
	w.Type, w.Status = kind, status
	// A new order has none of these, and PostgreSQL does not take them from one.
	w.GivenBack, w.NotBegun, w.GivenBackAt = 0, 0, time.Time{}
	return w
}

// What is left of a filled workload. No field with a word of the customer is in it.
var (
	leftBandwidth = &BandwidthSpec{Method: theirs, PreferredRegion: theirs, Category: theirs, MaxSpendCurrency: theirs, MaxSpendMicros: 7}
	leftDocker    = &DockerSpec{Timeout: 7, MinCPUCores: 7, MinMemoryMiB: 7, MinGPUMemoryMiB: 7}
	leftGPU       = &GPUSpec{Timeout: 7, MinVRAMMiB: 7, AllowedVendors: []string{theirs}}
	leftIOS       = &IOSBuildSpec{TartImage: theirs, CPU: 7, MemoryMiB: 7, BootTimeoutSecs: 7}
	leftAndroid   = &AndroidBuildSpec{Image: theirs, CPU: 7, MemoryMiB: 7, TimeoutSecs: 7, AnyOwner: true, Demo: true, Upload: true}
	leftProgram   = &ProgramSpec{ProgramID: theirs, Copy: 7, Copies: 7, Processor: theirs, CPUs: 7, MemoryMiB: 7, CardMemoryMiB: 7, EndsAfterSecs: 7, Port: 7,
		Internet: true, Checked: true, Country: theirs, ImageMiB: 7}
	leftResult = &Result{TerminalStatus: theirs, ExitCode: 7, BytesIn: 7, BytesOut: 7, Currency: theirs, CostMicros: 7, CompletedAt: then, Abandoned: true,
		Retry: true, HandedBack: true}
)

// left is what w has when nothing in it names its customer any more, but for its result.
func left(w *Workload) *Workload {
	return &Workload{
		ID: w.ID, WorkspaceID: w.WorkspaceID, SubmittedByUserID: w.SubmittedByUserID, Type: w.Type, Priority: w.Priority, Status: w.Status,
		SubmittedAt: w.SubmittedAt, StartedAt: w.StartedAt, FinishedAt: w.FinishedAt,
		Bandwidth: leftBandwidth, Docker: leftDocker, GPU: leftGPU, IOSBuild: leftIOS, AndroidBuild: leftAndroid, Program: leftProgram,
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), `"Labels":null`, `"Labels":{}`)
}

type shelf struct {
	*testing.T
	Store
	attempts map[string]string // of a workload
}

func (s shelf) put(w *Workload) *Workload {
	s.Helper()
	kept := *w // the store in memory keeps what it is given
	if err := s.CreateWorkload(s.Context(), &kept); err != nil {
		s.Fatal(err)
	}
	a := &Assignment{WorkloadID: w.ID, ProviderID: uuid.NewString(), LatestStatus: w.Status, RejectionReason: theirs}
	if err := s.CreateAssignment(s.Context(), a); err != nil {
		s.Fatal(err)
	}
	s.attempts[w.ID] = a.ID
	return w
}

func (s shelf) get(id string) (*Workload, *Assignment) {
	s.Helper()
	w, err := s.GetWorkload(s.Context(), id)
	if err != nil {
		s.Fatal(err)
	}
	a, err := s.GetAssignment(s.Context(), s.attempts[id])
	if err != nil {
		s.Fatal(err)
	}
	// PostgreSQL gives the times in the zone of the machine.
	w.SubmittedAt, w.StartedAt, w.FinishedAt = w.SubmittedAt.UTC(), w.StartedAt.UTC(), w.FinishedAt.UTC()
	return w, a
}

// untouched reports whether nothing at all has changed in a workload and its attempt.
func (s shelf) untouched(what string, w *Workload) {
	s.Helper()
	got, a := s.get(w.ID)
	if g, want := asJSON(s.T, got), asJSON(s.T, w); g != want {
		s.Errorf("%s:\n got %s\nwant %s", what, g, want)
	}
	if a.LatestStatus != w.Status || a.RejectionReason != theirs {
		s.Errorf("%s: its attempt is %+v", what, a)
	}
}

func testCloseWorkspace(t *testing.T, store Store) {
	s := shelf{T: t, Store: store, attempts: map[string]string{}}
	ctx := t.Context()
	others, mine := uuid.NewString(), uuid.NewString()

	over := s.put(full(mine, TypeDocker, StatusSucceeded))
	live := []*Workload{
		s.put(full(mine, TypeBandwidth, StatusDispatched)),
		s.put(full(mine, TypeDocker, StatusQueued)),
		s.put(full(mine, TypeGPU, StatusRunning)),
		s.put(full(mine, TypeIOSBuild, StatusQueued)),
		s.put(full(mine, TypeAndroidBuild, StatusRunning)),
		s.put(full(mine, TypeProgram, StatusQueued)),
	}
	other := []*Workload{
		s.put(full(others, TypeDocker, StatusRunning)), s.put(full(others, TypeIOSBuild, StatusQueued)), s.put(full(others, TypeBandwidth, StatusSucceeded)),
	}

	for _, round := range []string{"the first call", "the same call again"} {
		if err := store.(Closer).CloseWorkspace(ctx, mine); err != nil {
			t.Fatalf("%s: %v", round, err)
		}
		want := left(over)
		want.Result = leftResult
		got, a := s.get(over.ID)
		if g, w := asJSON(t, got), asJSON(t, want); g != w {
			t.Errorf("%s, what was over:\n got %s\nwant %s", round, g, w)
		}
		if a.LatestStatus != StatusSucceeded || a.RejectionReason != "" {
			t.Errorf("%s, what was over: its attempt is %+v", round, a)
		}
		for _, w := range live {
			got, a := s.get(w.ID)
			if got.Status != StatusCancelled || got.FinishedAt.IsZero() || a.LatestStatus != StatusCancelled {
				t.Errorf("%s: %s is %s, ended %v, its attempt %s; want it cancelled", round, w.Type, got.Status, got.FinishedAt, a.LatestStatus)
			}
			if r := got.Result; r == nil || r.TerminalStatus != string(StatusCancelled) || r.ExitCode != -1 || r.CompletedAt.IsZero() || r.Note != "" || r.BytesIn != 0 {
				t.Errorf("%s: the result of the cancelled %s is %+v", round, w.Type, r)
			}
			want := left(got)
			want.Result = got.Result
			if g, w := asJSON(t, got), asJSON(t, want); g != w || a.RejectionReason != "" {
				t.Errorf("%s, a live %s:\n got %s\nwant %s\n its attempt says %q", round, got.Type, g, w, a.RejectionReason)
			}
		}
		for _, w := range other {
			s.untouched(round+", somebody else's "+w.Type, w)
		}
	}

	if err := store.(Closer).CloseWorkspace(ctx, uuid.NewString()); err != nil {
		t.Errorf("a workspace without a workload: %v", err)
	}
}

func TestCloseWorkspace(t *testing.T) { testCloseWorkspace(t, NewInMemory()) }

// testEndPerson: what the person has ordered ends in every workspace, and nothing else changes.
func testEndPerson(t *testing.T, store Store) {
	s := shelf{T: t, Store: store, attempts: map[string]string{}}
	she := uuid.NewString()
	hers := func(kind string, status Status) *Workload {
		w := full(uuid.NewString(), kind, status)
		w.SubmittedByUserID = she
		return s.put(w)
	}
	live := []*Workload{hers(TypeDocker, StatusRunning), hers(TypeGPU, StatusQueued), hers(TypeBandwidth, StatusDispatched)}
	stays := []*Workload{hers(TypeDocker, StatusSucceeded), hers(TypeIOSBuild, StatusRunning), hers(TypeAndroidBuild, StatusQueued), hers(TypeProgram, StatusRunning),
		s.put(full(live[0].WorkspaceID, TypeDocker, StatusRunning))}
	for range 2 {
		if err := store.(Closer).EndPerson(t.Context(), she); err != nil {
			t.Fatal(err)
		}
		for _, w := range live {
			if got, a := s.get(w.ID); got.Status != StatusCancelled || a.LatestStatus != StatusCancelled || got.Labels["ada"] != theirs {
				t.Errorf("%s is %s, its attempt %s, with the labels %v", w.Type, got.Status, a.LatestStatus, got.Labels)
			}
		}
		for _, w := range stays {
			s.untouched(w.Type+" "+string(w.Status), w)
		}
	}
}

func TestEndPerson(t *testing.T) { testEndPerson(t, NewInMemory()) }

// What a caller still holds does not change in their hands.
func TestCloseWorkspace_LeavesWhatACallerHolds(t *testing.T) {
	s, w := NewInMemory(), full("ws", TypeDocker, StatusSucceeded)
	if err := s.CreateWorkload(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	held, err := s.GetWorkload(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.(Closer).CloseWorkspace(context.Background(), "ws"); err != nil {
		t.Fatal(err)
	}
	if held.Docker.Image != theirs || held.Result.Note != theirs {
		t.Errorf("the caller now reads %+v, %+v", held.Docker, held.Result)
	}
}

// Of a computer that is taken out nobody can read where it was, or when it was there. Of another one nothing goes.
func testForgetPlace(t *testing.T, s Store) {
	ctx, now := t.Context(), time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []string{"out", "stays"} {
		if err := s.SaveMac(ctx, &Mac{ProviderID: id, Protocol: 2, Platforms: []string{PlatformProgram}, OwnerUserID: "me", OffDone: -1, Country: "DE", Address: "a home",
			Program: Offer{Processor: "arm64"}, LastPollAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := s.ForgetPlace(ctx, "out"); err != nil {
			t.Fatal(err)
		}
		if m, err := s.Mac(ctx, "out"); err != nil || m.Address != "" || m.Country != "" || m.Program.Processor != "arm64" {
			t.Errorf("%+v, %v", m, err)
		}
		if m, err := s.Mac(ctx, "stays"); err != nil || m.Address != "a home" || m.Country != "DE" {
			t.Errorf("another one: %+v, %v", m, err)
		}
		if hours, err := s.HoursThere(ctx, []string{"out", "stays"}, now.Add(-2*time.Hour)); err != nil || hours["out"] != 0 || hours["stays"] != 1 {
			t.Errorf("the hours are %v, %v", hours, err)
		}
	}
	if err := s.ForgetPlace(ctx, "nobody knows it"); err != nil {
		t.Error(err)
	}
}
