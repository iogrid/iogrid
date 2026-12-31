package handlers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

func newTestSubmission() (*SubmissionHandler, store.Store) {
	s := store.NewInMemory()
	d := dispatcher.New(s, nil)
	return NewSubmissionHandler(s, d, nil), s
}

func TestSubmitWorkload_Bandwidth_QueuedWhenNoDaemons(t *testing.T) {
	h, _ := newTestSubmission()
	resp, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{
		Workload: &workloadsv1.Workload{
			WorkspaceId: &commonv1.UUID{Value: "ws-1"},
			Type:        commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
			Payload: &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{
				TargetUrl: "https://example.com/feed",
				Category:  "e_commerce",
			}},
		},
	}))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if resp.Msg.Workload.GetId().GetValue() == "" {
		t.Fatalf("expected id")
	}
	// No daemons connected ⇒ dispatcher rejects ⇒ status REJECTED.
	if got := resp.Msg.Workload.GetStatus(); got != "rejected" {
		t.Fatalf("expected rejected (no daemons), got %q", got)
	}
}

func TestSubmitWorkload_MissingPayload(t *testing.T) {
	h, _ := newTestSubmission()
	_, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{
		Workload: &workloadsv1.Workload{
			Type: commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
		},
	}))
	if err == nil {
		t.Fatalf("expected error")
	}
	if ce, ok := err.(*connect.Error); !ok || ce.Code() != connect.CodeInvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}
}

func TestSubmitWorkload_TypeMismatch(t *testing.T) {
	h, _ := newTestSubmission()
	_, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{
		Workload: &workloadsv1.Workload{
			Type: commonv1.WorkloadType_WORKLOAD_TYPE_DOCKER,
			Payload: &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{
				TargetUrl: "https://example.com",
			}},
		},
	}))
	if err == nil {
		t.Fatalf("expected error")
	}
}

// No provider can run a container or a GPU job (#864). The customer is told so,
// and nothing is stored that would wait for ever.
func TestSubmitWorkload_RefusesWhatCannotBeOrdered(t *testing.T) {
	for _, tc := range []struct {
		workload *workloadsv1.Workload
		says     string
	}{
		{&workloadsv1.Workload{
			Type:    commonv1.WorkloadType_WORKLOAD_TYPE_DOCKER,
			Payload: &workloadsv1.Workload_Docker{Docker: &workloadsv1.DockerRequest{Image: "docker.io/library/alpine:3.20"}},
		}, "containers cannot be ordered yet"},
		{&workloadsv1.Workload{
			Type:    commonv1.WorkloadType_WORKLOAD_TYPE_GPU,
			Payload: &workloadsv1.Workload_Gpu{Gpu: &workloadsv1.GpuRequest{Image: "docker.io/library/alpine:3.20"}},
		}, "GPU jobs cannot be ordered yet"},
	} {
		h, s := newTestSubmission()
		_, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: tc.workload}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: want InvalidArgument with %q, got %v", tc.workload.GetType(), tc.says, err)
		}
		if stored, _, _ := s.ListWorkloads(context.Background(), store.ListOptions{}); len(stored) != 0 {
			t.Errorf("%s: %d workloads stored", tc.workload.GetType(), len(stored))
		}
	}
}

func TestGetWorkload_NotFound(t *testing.T) {
	h, _ := newTestSubmission()
	_, err := h.GetWorkload(context.Background(), connect.NewRequest(&workloadsv1.GetWorkloadRequest{
		Id: &commonv1.UUID{Value: "ghost"},
	}))
	if err == nil {
		t.Fatalf("expected error")
	}
	if ce, ok := err.(*connect.Error); !ok || ce.Code() != connect.CodeNotFound {
		t.Fatalf("expected NotFound, got %v", err)
	}
}

func TestListWorkloads_FilterByWorkspace(t *testing.T) {
	h, s := newTestSubmission()
	ctx := context.Background()
	for _, ws := range []string{"a", "a", "b"} {
		_ = s.CreateWorkload(ctx, &store.Workload{
			WorkspaceID: ws,
			Type:        store.TypeBandwidth,
			Bandwidth:   &store.BandwidthSpec{TargetURL: "x"},
		})
	}
	resp, err := h.ListWorkloads(ctx, connect.NewRequest(&workloadsv1.ListWorkloadsRequest{
		WorkspaceId: &commonv1.UUID{Value: "a"},
	}))
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(resp.Msg.Workloads) != 2 {
		t.Fatalf("expected 2, got %d", len(resp.Msg.Workloads))
	}
}

// When a daemon is registered with an EndpointHint, the SubmitWorkload
// response must surface the chosen provider + endpoint via the workload
// labels so the proxy-gateway's ConnectDispatcher can build its
// dispatch.Assignment. This is the fix for #217 — without these labels
// the proxy falls back to DEV_PROVIDER_ENDPOINT and the founder-Mac
// smoke is blocked.
func TestSubmitWorkload_LabelsCarryDispatchEndpoint(t *testing.T) {
	s := store.NewInMemory()
	d := dispatcher.New(s, nil)
	h := NewSubmissionHandler(s, d, nil)

	// Register a fake daemon whose Send always succeeds and which
	// advertises a public endpoint via EndpointHint.
	d.Register(&dispatcher.Connection{
		ProviderID:       "11111111-1111-1111-1111-111111111111",
		EndpointHint:     "workloads-svc.iogrid.svc.cluster.local:9090",
		SessionTokenSeed: "tok-abc",
		Snapshot: scheduler.ProviderSnapshot{
			ID: "11111111-1111-1111-1111-111111111111", Status: "active",
			State:             "SCHEDULER_STATE_ACTIVE",
			SupportedTypes:    []string{"bandwidth"},
			RegionSlug:        "us-east-1",
			AllowedCategories: []string{"e_commerce"},
		},
		Send: func(_ *dispatcher.Assignment) error { return nil },
	})

	resp, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{
		Workload: &workloadsv1.Workload{
			WorkspaceId: &commonv1.UUID{Value: "ws-1"},
			Type:        commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
			Payload: &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{
				TargetUrl:       "https://example.com/feed",
				Category:        "e_commerce",
				PreferredRegion: &commonv1.Region{Slug: "us-east-1"},
			}},
		},
	}))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	labels := resp.Msg.GetWorkload().GetLabels()
	if labels == nil {
		t.Fatalf("expected response labels populated")
	}
	if got := labels["dispatched_provider_id"]; got != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("dispatched_provider_id=%q", got)
	}
	if got := labels["dispatched_provider_endpoint"]; got != "workloads-svc.iogrid.svc.cluster.local:9090" {
		t.Fatalf("dispatched_provider_endpoint=%q", got)
	}
	if got := labels["dispatched_session_token"]; got != "tok-abc" {
		t.Fatalf("dispatched_session_token=%q", got)
	}
	if labels["dispatched_attempt_id"] == "" {
		t.Fatalf("dispatched_attempt_id empty")
	}
}

func TestCancelWorkload(t *testing.T) {
	h, s := newTestSubmission()
	ctx := context.Background()
	w := &store.Workload{
		WorkspaceID: "w",
		Type:        store.TypeBandwidth,
		Bandwidth:   &store.BandwidthSpec{TargetURL: "x"},
	}
	_ = s.CreateWorkload(ctx, w)
	resp, err := h.CancelWorkload(ctx, connect.NewRequest(&workloadsv1.CancelWorkloadRequest{
		Id:     &commonv1.UUID{Value: w.ID},
		Reason: "user clicked cancel",
	}))
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if got := resp.Msg.Workload.GetStatus(); got != "cancelled" {
		t.Fatalf("expected cancelled, got %q", got)
	}
}

// #843: the build-gateway reads a build back after a restart. The proto has no
// field for the provider, the reason or "given up", so they travel as labels.
// The service is reachable without credentials: nothing else may be in there.
func TestGetWorkload_BuildCarriesOnlyItsOutcome(t *testing.T) {
	h, s := newTestSubmission()
	ctx := context.Background()
	const mac, attempt = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	get := func(status store.Status, res *store.Result) *workloadsv1.GetWorkloadResponse {
		t.Helper()
		w := &store.Workload{
			Type: store.TypeIOSBuild, Status: status, Result: res,
			WorkspaceID: "secret-ws", SubmittedByUserID: "secret-user", Labels: map[string]string{"build_id": "secret-label"},
			IOSBuild: &store.IOSBuildSpec{RepoURL: "secret-repo", BuildCommand: "secret-command", UploadURL: "secret-upload"},
		}
		_ = s.CreateWorkload(ctx, w)
		if err := s.CreateAssignment(ctx, &store.Assignment{ID: attempt, WorkloadID: w.ID, ProviderID: mac, LatestStatus: status}); err != nil {
			t.Fatal(err)
		}
		resp, err := h.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{Id: &commonv1.UUID{Value: w.ID}}))
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Msg.String(); strings.Contains(got, "secret") || strings.Contains(got, attempt) {
			t.Errorf("%s: more than the build-gateway needs: %s", status, got)
		}
		if got := resp.Msg.GetWorkload().GetStatus(); got != string(status) {
			t.Errorf("status = %q, want %q", got, status)
		}
		return resp.Msg
	}

	// An older Mac says neither who failed nor what it has.
	if got := get(store.StatusFailed, &store.Result{TerminalStatus: "failed", ExitCode: 65}).String(); strings.Contains(got, "result_failure") || strings.Contains(got, "result_measured") {
		t.Errorf("labels that nobody has set: %s", got)
	}
	if got := get(store.StatusRunning, nil); strings.Contains(got.String(), mac) {
		t.Errorf("names the provider of a running build: %s", got)
	}
	got := get(store.StatusFailed, &store.Result{
		TerminalStatus: "failed", ExitCode: -1, Note: "lost contact", Abandoned: true, LogsS3Key: "secret-logs",
		Failure: "machine", Measured: `{"xcode":"26.5"}`,
	})
	for k, want := range map[string]string{
		"dispatched_provider_id": mac, "result_note": "lost contact", "result_abandoned": "true",
		"result_failure": "machine", "result_measured": `{"xcode":"26.5"}`,
	} {
		if got := got.GetWorkload().GetLabels()[k]; got != want {
			t.Errorf("label %s = %q, want %q", k, got, want)
		}
	}
	if got := got.GetResult().GetExitCode(); got != -1 {
		t.Errorf("exit code = %d, want -1", got)
	}
}

// A build that names no version: with which one it runs is known as soon as a Mac has it.
func TestGetWorkload_TellsTheVersionThatWasTaken(t *testing.T) {
	h, s := newTestSubmission()
	ctx := context.Background()
	const anyOf = `[{"version":"26.5","image":"new"},{"version":"26.6","image":"old"}]`
	for _, c := range []struct {
		status             store.Status
		label, image, want string
	}{
		{store.StatusRunning, anyOf, "old", "26.6"},
		{store.StatusSucceeded, anyOf, "old", "26.6"},
		{store.StatusRunning, anyOf, "new", "26.5"},
		{store.StatusRunning, anyOf, "", ""},      // from a pod of the release before
		{store.StatusQueued, anyOf, "old", ""},    // given back: the next Mac may have another one
		{store.StatusRunning, "", "whatever", ""}, // it names its version itself
	} {
		w := &store.Workload{
			Type: store.TypeIOSBuild, Status: c.status, Labels: map[string]string{store.LabelAnyOf: c.label},
			IOSBuild: &store.IOSBuildSpec{TartImage: "new"},
		}
		if err := s.CreateWorkload(ctx, w); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateAssignment(ctx, &store.Assignment{WorkloadID: w.ID, ProviderID: "11111111-1111-1111-1111-111111111111", LatestStatus: c.status, Image: c.image}); err != nil {
			t.Fatal(err)
		}
		resp, err := h.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{Id: &commonv1.UUID{Value: w.ID}}))
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Msg.GetWorkload().GetLabels()["xcode_version"]; got != c.want {
			t.Errorf("%s with %q: %q, want %q", c.status, c.image, got, c.want)
		}
	}
}

// A phone is charged until its Mac was last heard of, also when that Mac has lost it and another one has the order.
// A Mac that had not begun has shown no phone.
func TestGetWorkload_TellsWhenItsMacWasLastHeardOf(t *testing.T) {
	h, s := newTestSubmission()
	ctx := context.Background()
	at := func(minute int) time.Time { return time.Date(2026, 12, 30, 9, minute, 0, 500_000_000, time.UTC) }
	attempt := func(minute int, status store.Status, accepted bool) store.Assignment {
		return store.Assignment{ProviderID: "11111111-1111-1111-1111-111111111111", CreatedAt: at(minute - 1), LastSeenAt: at(minute), LatestStatus: status, Accepted: accepted}
	}
	silent := attempt(10, store.StatusRejected, true)
	for name, c := range map[string]struct {
		status     store.Status
		givenBack  int
		attempts   []store.Assignment
		last, left string
	}{
		"it runs":                     {store.StatusRunning, 0, []store.Assignment{attempt(10, store.StatusRunning, true)}, "2026-12-30T09:10:00.5Z", ""},
		"it was given back":           {store.StatusQueued, 1, []store.Assignment{silent}, "", "2026-12-30T09:10:00.5Z"},
		"another Mac has it":          {store.StatusDispatched, 1, []store.Assignment{silent, attempt(30, store.StatusDispatched, false)}, "", "2026-12-30T09:10:00.5Z"},
		"another Mac runs it":         {store.StatusRunning, 1, []store.Assignment{silent, attempt(30, store.StatusRunning, true)}, "2026-12-30T09:30:00.5Z", "2026-12-30T09:10:00.5Z"},
		"the first Mac did not begin": {store.StatusRunning, 0, []store.Assignment{attempt(10, store.StatusRejected, false), attempt(30, store.StatusRunning, true)}, "2026-12-30T09:30:00.5Z", ""},
		"nobody has it":               {store.StatusQueued, 0, nil, "", ""},
	} {
		w := &store.Workload{Type: store.TypeIOSBuild, Status: c.status, GivenBack: c.givenBack}
		if err := s.CreateWorkload(ctx, w); err != nil {
			t.Fatal(err)
		}
		for _, a := range c.attempts {
			a.WorkloadID = w.ID
			if err := s.CreateAssignment(ctx, &a); err != nil {
				t.Fatal(err)
			}
		}
		resp, err := h.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{Id: &commonv1.UUID{Value: w.ID}}))
		if err != nil {
			t.Fatal(err)
		}
		labels := resp.Msg.GetWorkload().GetLabels()
		if labels["last_seen_at"] != c.last || labels["left_at"] != c.left {
			t.Errorf("%s: last heard of %q, the one before %q; want %q and %q", name, labels["last_seen_at"], labels["left_at"], c.last, c.left)
		}
	}
}

// The build-gateway must know of every Mac that had the build, also of one that did not
// begin: it may have sent a file.
func TestGetWorkload_TellsHowManyMacsHadTheBuild(t *testing.T) {
	h, s := newTestSubmission()
	ctx := context.Background()
	for _, c := range []struct {
		begun, not int
		want       string
	}{{0, 0, ""}, {1, 0, "1"}, {0, 1, "1"}, {1, 2, "3"}} {
		w := &store.Workload{Type: store.TypeIOSBuild, Status: store.StatusRunning, GivenBack: c.begun, NotBegun: c.not}
		if err := s.CreateWorkload(ctx, w); err != nil {
			t.Fatal(err)
		}
		resp, err := h.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{Id: &commonv1.UUID{Value: w.ID}}))
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Msg.GetWorkload().GetLabels()["given_back"]; got != c.want {
			t.Errorf("%d had begun, %d had not: %q, want %q", c.begun, c.not, got, c.want)
		}
	}
}

// The visitor of a demo reads how many builds are before him. A customer reads his place.
func TestGetWorkload_TellsADemoWhatIsBeforeIt(t *testing.T) {
	ctx := context.Background()
	h, s := newTestSubmission()
	build := &store.Workload{Type: store.TypeIOSBuild, Status: store.StatusQueued}
	demo := &store.Workload{Type: store.TypeIOSBuild, Status: store.StatusQueued, Labels: map[string]string{"demo": "true"}}
	begun := &store.Workload{Type: store.TypeIOSBuild, Status: store.StatusRunning, Labels: map[string]string{"demo": "true"}}
	over := &store.Workload{Type: store.TypeIOSBuild, Status: store.StatusCancelled, Labels: map[string]string{"demo": "true"}}
	for _, w := range []*store.Workload{build, demo, begun, over} {
		if err := s.CreateWorkload(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		w    *store.Workload
		want []string
	}{{build, []string{"", "", "true"}}, {demo, []string{"1", "1", "true"}}, {begun, []string{"0", "1", ""}}, {over, []string{"", "", ""}}} {
		resp, err := h.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{Id: &commonv1.UUID{Value: c.w.ID}}))
		if err != nil {
			t.Fatal(err)
		}
		labels := resp.Msg.GetWorkload().GetLabels()
		// No Mac is connected here, so none can run the one that waits.
		if got := []string{labels["builds_before"], labels["builds_before_next"], labels["none_can"]}; !slices.Equal(got, c.want) {
			t.Errorf("%s %v: %q, want %q", c.w.Status, c.w.Labels, got, c.want)
		}
	}
}

// A phone on a Mac whose owner has changed something is to open elsewhere. A build goes to its end.
func TestGetWorkload_TellsADemoThatItsMacRenews(t *testing.T) {
	ctx := context.Background()
	h, s := newTestSubmission()
	for i, c := range []struct {
		demo, renews bool
		status       store.Status
		want         string
	}{
		{true, true, store.StatusRunning, "true"},
		{true, false, store.StatusRunning, ""},
		{true, true, store.StatusDispatched, ""},
		{false, true, store.StatusRunning, ""},
	} {
		mac := fmt.Sprintf("mac-%d", i)
		w := &store.Workload{Type: store.TypeIOSBuild, Status: c.status, Labels: map[string]string{"demo": strconv.FormatBool(c.demo)}}
		if err := errors.Join(
			s.CreateWorkload(ctx, w),
			s.CreateAssignment(ctx, &store.Assignment{ID: mac, WorkloadID: w.ID, ProviderID: mac, LatestStatus: c.status}),
			s.SaveMac(ctx, &store.Mac{ProviderID: mac, Renews: c.renews, LastPollAt: time.Now()}),
		); err != nil {
			t.Fatal(err)
		}
		resp, err := h.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{Id: &commonv1.UUID{Value: w.ID}}))
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Msg.GetWorkload().GetLabels()["mac_renews"]; got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// Only the pod that carries a proxy connection says how it stands: every program out there declines its order.
func TestAckAssignment_ADeclinedProxyConnectionGoesOn(t *testing.T) {
	s, ctx := store.NewInMemory(), t.Context()
	w := &store.Workload{Type: store.TypeBandwidth, Status: store.StatusRunning}
	if err := s.CreateWorkload(ctx, w); err != nil {
		t.Fatal(err)
	}
	a := &store.Assignment{ID: "11111111-1111-1111-1111-111111111111", WorkloadID: w.ID, ProviderID: "22222222-2222-2222-2222-222222222222", LatestStatus: store.StatusRunning}
	if err := s.CreateAssignment(ctx, a); err != nil {
		t.Fatal(err)
	}
	h := NewDispatchHandler(s, dispatcher.New(s, nil), nil)
	if _, err := h.AckAssignment(ctx, connect.NewRequest(&workloadsv1.AckAssignmentRequest{AttemptId: &commonv1.UUID{Value: a.ID}, RejectionReason: "no"})); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetAssignment(ctx, a.ID); err != nil || got.LatestStatus != store.StatusRunning {
		t.Errorf("the attempt is %+v, %v", got, err)
	}
}

// AckAssignment on a build goes through the same guards as every other report.
// Before, declining a running build gave it to a second Mac.
func TestAckAssignment_BuildFollowsTheRules(t *testing.T) {
	const mac1, mac2 = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	s := store.NewInMemory()
	ctx := context.Background()
	d := dispatcher.New(s, nil)
	h := NewDispatchHandler(s, d, nil)
	submit := func(mac string) (workloadID, attemptID string) {
		t.Helper()
		w := &store.Workload{Type: store.TypeIOSBuild, Status: store.StatusQueued,
			SubmittedAt: time.Now().Add(-time.Minute), IOSBuild: &store.IOSBuildSpec{RepoURL: "x"}}
		_ = s.CreateWorkload(ctx, w)
		_, got, err := d.Poll(ctx, store.Mac{ProviderID: mac, Protocol: 2})
		if err != nil || len(got) != 1 || got[0].Build.ID != w.ID {
			t.Fatalf("poll: %+v, %v", got, err)
		}
		return w.ID, got[0].Attempt.ID
	}
	ack := func(attemptID string, accepted bool) error {
		_, err := h.AckAssignment(ctx, connect.NewRequest(&workloadsv1.AckAssignmentRequest{
			AttemptId: &commonv1.UUID{Value: attemptID}, Accepted: accepted, RejectionReason: "busy",
		}))
		return err
	}
	check := func(workloadID string, want store.Status) {
		t.Helper()
		if err := d.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
		w, _ := s.GetWorkload(ctx, workloadID)
		all, _ := s.AssignmentsForWorkload(ctx, workloadID)
		if w.Status != want || len(all) != 1 || all[0].LatestStatus != want {
			t.Fatalf("build is %s with %d attempts (%+v), want %s with one", w.Status, len(all), all[0], want)
		}
	}

	w, a := submit(mac1)
	if err := ack(a, true); err != nil {
		t.Fatal(err)
	}
	check(w, store.StatusRunning)
	if err := ack(a, false); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("declining a running build: %v, want failed_precondition", err)
	}
	check(w, store.StatusRunning)

	w, a = submit(mac2)
	if err := ack(a, false); err != nil {
		t.Fatal(err)
	}
	check(w, store.StatusRejected)
	if err := ack(a, true); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("accepting a build that has ended: %v, want failed_precondition", err)
	}
	check(w, store.StatusRejected)
}

// #811 on the workloads-svc side: a daemon's stream declining a build that its
// poller runs must not end the build in the durable record.
func TestStreamSchedulerPausedDoesNotEndBuild(t *testing.T) {
	for _, status := range []store.Status{store.StatusDispatched, store.StatusRunning} {
		s := store.NewInMemory()
		ctx := context.Background()
		h := NewDispatchHandler(s, dispatcher.New(s, nil), nil)
		w := &store.Workload{Type: store.TypeIOSBuild, IOSBuild: &store.IOSBuildSpec{RepoURL: "x"}, Status: status}
		_ = s.CreateWorkload(ctx, w)
		_ = s.CreateAssignment(ctx, &store.Assignment{ID: "att-1", WorkloadID: w.ID, ProviderID: "mac-1", LatestStatus: status})

		if h.reportBuild(ctx, w.ID, "att-1", "mac-1", store.StatusRejected, "scheduler_paused", nil) {
			t.Error("scheduler_paused counts as a report")
		}
		if h.reportBuild(ctx, w.ID, "att-1", "mac-2", store.StatusFailed, "", nil) {
			t.Error("another provider can report on the attempt")
		}
		if got, _ := s.GetWorkload(ctx, w.ID); got.Status != status {
			t.Fatalf("build is %q, want %s", got.Status, status)
		}
		if !h.reportBuild(ctx, w.ID, "att-1", "mac-1", store.StatusSucceeded, "", nil) {
			t.Error("the real outcome was not recorded")
		}
	}
}
