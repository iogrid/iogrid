package workloadclient

import (
	"context"
	"errors"
	"net/http/httptest"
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
	started              time.Time
	cancelErr            error
}

func (f *fakeWorkloads) SubmitWorkload(_ context.Context, r *connect.Request[workloadsv1.SubmitWorkloadRequest]) (*connect.Response[workloadsv1.SubmitWorkloadResponse], error) {
	f.submitted = r.Msg.GetWorkload().GetId().GetValue()
	return connect.NewResponse(&workloadsv1.SubmitWorkloadResponse{Workload: r.Msg.GetWorkload()}), nil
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
			Labels: map[string]string{"dispatched_provider_id": "mac-1", "result_note": "why", "result_abandoned": "true"},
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

	resp, err := c.Submit(ctx, SubmitRequest{BuildID: testBuildID, GitURL: "https://x/y.git", BuildCommand: "make"})
	if err != nil || f.submitted != testWorkloadID || resp.AttemptID != testWorkloadID {
		t.Fatalf("Submit: id %q, attempt %q, err %v", f.submitted, resp.AttemptID, err)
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
	want := State{Status: "failed", ProviderID: "mac-1", Note: "why", ExitCode: -1, StartedAt: f.started, Abandoned: true}
	if err != nil || st != want {
		t.Fatalf("Lookup = %+v, %v; want %+v", st, err, want)
	}
	if _, err := c.Lookup(ctx, "ffffffffffffffffffffffffffffffff"); !errors.Is(err, ErrUnknownBuild) {
		t.Fatalf("Lookup of an unknown build: %v", err)
	}
	srv.Close()
	if _, err := c.Lookup(ctx, testBuildID); err == nil || errors.Is(err, ErrUnknownBuild) {
		t.Fatalf("Lookup with workloads-svc away: %v, must not read as unknown", err)
	}
}
