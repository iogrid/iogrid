package workloadclient

import (
	"context"
	"errors"
	"maps"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
)

const (
	testBuildID    = "0123456789abcdef0123456789abcdef"
	testWorkloadID = "01234567-89ab-cdef-0123-456789abcdef"
)

// fakeWorkloads knows one workload and records what it is asked.
type fakeWorkloads struct {
	workloadsv1connect.UnimplementedWorkloadSubmissionServiceHandler
	submitted, cancelled string
	labels               map[string]string // of the last submission
	outdated             bool              // from before ADR 0003
	started              time.Time
	submitErr, cancelErr error
}

func (f *fakeWorkloads) SubmitWorkload(_ context.Context, r *connect.Request[workloadsv1.SubmitWorkloadRequest]) (*connect.Response[workloadsv1.SubmitWorkloadResponse], error) {
	w := r.Msg.GetWorkload()
	f.submitted, f.labels = w.GetId().GetValue(), maps.Clone(w.GetLabels())
	if !f.outdated {
		w.Labels["understands_protocol"] = "2"
	}
	return connect.NewResponse(&workloadsv1.SubmitWorkloadResponse{Workload: w}), f.submitErr
}

func (f *fakeWorkloads) CancelWorkload(_ context.Context, r *connect.Request[workloadsv1.CancelWorkloadRequest]) (*connect.Response[workloadsv1.CancelWorkloadResponse], error) {
	f.cancelled = r.Msg.GetId().GetValue()
	return connect.NewResponse(&workloadsv1.CancelWorkloadResponse{}), f.cancelErr
}

func (f *fakeWorkloads) GetWorkload(_ context.Context, r *connect.Request[workloadsv1.GetWorkloadRequest]) (*connect.Response[workloadsv1.GetWorkloadResponse], error) {
	if r.Msg.GetId().GetValue() != testWorkloadID {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such workload"))
	}
	return connect.NewResponse(&workloadsv1.GetWorkloadResponse{
		Workload: &workloadsv1.Workload{
			Id: &commonv1.UUID{Value: testWorkloadID}, Status: "failed", StartedAt: timestamppb.New(f.started),
			Labels: map[string]string{"dispatched_provider_id": "mac-1", "result_note": "why", "result_abandoned": "true",
				"queue_position": "3", "waiting_reason": "busy", "given_back": "1", "builds_before": "0", "mac_renews": "true", "none_can": "true", "could_run": "a Mac with macOS 26 or newer",
				"result_failure": "machine", "result_measured": `{"xcode":"26.5"}`,
				"last_seen_at": f.started.Add(6 * time.Minute).Format(time.RFC3339Nano), "left_at": f.started.Add(-time.Minute).Format(time.RFC3339Nano)},
		},
		Result: &workloadsv1.WorkloadResult{ExitCode: -1},
	}), nil
}

// #843: build and workload share one id, in the form workloads-svc stores it.
// Before, workloads-svc made up its own, and the gateway could neither cancel a
// build nor look it up.
func TestConnectClient_AddressesTheBuildsWorkload(t *testing.T) {
	f := &fakeWorkloads{started: time.Date(2026, 6, 24, 14, 0, 0, 0, time.UTC)}
	_, h := workloadsv1connect.NewWorkloadSubmissionServiceHandler(f)
	srv := httptest.NewServer(h)
	defer srv.Close()
	c, ctx := NewConnect(srv.URL, srv.Client()), context.Background()

	resp, err := c.Submit(ctx, SubmitRequest{BuildID: testBuildID, GitURL: "https://x/y.git", BuildCommand: "make", TimeoutSecs: 600})
	if err != nil || f.submitted != testWorkloadID || resp.AttemptID != testWorkloadID {
		t.Fatalf("Submit: id %q, attempt %q, err %v", f.submitted, resp.AttemptID, err)
	}
	if !resp.Understood || !maps.Equal(f.labels, map[string]string{"build_id": testBuildID, "timeout_secs": "600"}) {
		t.Fatalf("Submit of a plain build: %+v, labels %v", resp, f.labels)
	}
	f.outdated = true
	resp, err = c.Submit(ctx, SubmitRequest{BuildID: testBuildID, BuildCommand: "make", Upload: true, NeedsTrustedMac: true,
		NeedsVM: true, HasSecrets: true, Demo: true, TimeoutSecs: 7200})
	want := map[string]string{"build_id": testBuildID, "source": "upload", "needs_trusted_mac": "true", "timeout_secs": "7200",
		"needs_vm": "true", "has_secrets": "true", "demo": "true"}
	if err != nil || resp.Understood || !maps.Equal(f.labels, want) {
		t.Fatalf("Submit of private code: %+v, %v, labels %v", resp, err, f.labels)
	}
	for code, refused := range map[connect.Code]bool{connect.CodeInvalidArgument: true, connect.CodeUnavailable: false, connect.CodeInternal: false} {
		f.submitErr = connect.NewError(code, errors.New("no"))
		if _, err := c.Submit(ctx, SubmitRequest{BuildID: testBuildID}); err == nil || errors.Is(err, ErrRefused) != refused {
			t.Fatalf("Submit answered with %s: %v", code, err)
		}
	}
	if err := c.Cancel(ctx, testBuildID, "why"); err != nil || f.cancelled != testWorkloadID {
		t.Fatalf("Cancel: id %q, err %v", f.cancelled, err)
	}
	f.cancelErr = connect.NewError(connect.CodeFailedPrecondition, errors.New("ended"))
	if err := c.Cancel(ctx, testBuildID, "why"); !errors.Is(err, ErrAlreadyTerminal) {
		t.Fatalf("Cancel of an ended build: %v", err)
	}
	f.cancelErr = connect.NewError(connect.CodeNotFound, errors.New("no such workload"))
	if err := c.Cancel(ctx, testBuildID, "why"); !errors.Is(err, ErrUnknownBuild) {
		t.Fatalf("Cancel of an unknown build: %v, must not read as done", err)
	}
	st, err := c.Lookup(ctx, testBuildID)
	wantState := State{Status: "failed", ProviderID: "mac-1", Note: "why", ExitCode: -1, StartedAt: f.started, Abandoned: true,
		QueuePosition: 3, WaitingReason: "busy", MacRenews: true, NoneCan: true, CouldRun: "a Mac with macOS 26 or newer", GivenBack: 1, BuildsBefore: new(int), Failure: "machine", Measured: `{"xcode":"26.5"}`,
		LastSeen: f.started.Add(6 * time.Minute), LeftAt: f.started.Add(-time.Minute)}
	if err != nil || !reflect.DeepEqual(st, wantState) { // 0 builds is not the same as not known
		t.Fatalf("Lookup = %+v, %v; want %+v", st, err, wantState)
	}
	if _, err := c.Lookup(ctx, "ffffffffffffffffffffffffffffffff"); !errors.Is(err, ErrUnknownBuild) {
		t.Fatalf("Lookup of an unknown build: %v", err)
	}
	srv.Close()
	if _, err := c.Lookup(ctx, testBuildID); err == nil || errors.Is(err, ErrUnknownBuild) {
		t.Fatalf("Lookup with workloads-svc away: %v, must not read as unknown", err)
	}
}
