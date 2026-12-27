package workloadclient

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
)

// ProgramRun is one copy of a customer's program on one computer, as it goes into the queue
// (docs/contracts/programs-v1.md, section 3).
type ProgramRun struct {
	RunID, WorkspaceID, UserID string
	// Request has the names of the settings and never their values, nor the arguments.
	Request *workloadsv1.ProgramRequest
	// Ours: one of ioGrid's own programs, which go first.
	Ours bool
	// Income is what its minute brings the owner of a computer, in 0.000000001 GRID. The queue gives a
	// computer what brings the most.
	Income int64
}

// ProgramState is what the queue knows of a run.
type ProgramState struct {
	// Status is that of the queue: queued, dispatched, running and the final ones.
	Status string
	// Stage is fetching, starting or ready, once a computer has said so.
	Stage      string
	ProviderID string
	// ReadyAt is when it was ready, FinishedAt when it ended: at the last sign of life, if its computer is gone.
	ReadyAt, FinishedAt time.Time
	LastSeen            time.Time
	// Waits says what a run in the queue waits for.
	Waits    string
	ExitCode int32
	// Failure is one word: program, image, start, ready, memory, owner, gone or time.
	Failure string
	Note    string
	// Retry: the fault was the computer's, another one may do it.
	Retry bool
}

// SubmitProgram gives a run to the queue, which keeps one that it has already. It returns the id there.
// ErrRefused: the queue will never take it.
func (c *ConnectClient) SubmitProgram(ctx context.Context, run ProgramRun) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	w := &workloadsv1.Workload{
		Id:       &commonv1.UUID{Value: workloadID(run.RunID)},
		Type:     commonv1.WorkloadType_WORKLOAD_TYPE_PROGRAM,
		Priority: workloadsv1.WorkloadPriority_WORKLOAD_PRIORITY_NORMAL,
		Labels:   map[string]string{"build_id": run.RunID, "income_per_minute": strconv.FormatInt(run.Income, 10)},
		Payload:  &workloadsv1.Workload_Program{Program: run.Request},
	}
	if run.Ours {
		w.Priority = workloadsv1.WorkloadPriority_WORKLOAD_PRIORITY_HIGH
	}
	if run.WorkspaceID != "" {
		w.WorkspaceId = &commonv1.UUID{Value: run.WorkspaceID}
	}
	if run.UserID != "" {
		w.SubmittedByUserId = &commonv1.UUID{Value: run.UserID}
	}
	resp, err := c.client.SubmitWorkload(ctx, connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: w}))
	switch {
	case connect.CodeOf(err) == connect.CodeInvalidArgument:
		return "", fmt.Errorf("%w: %w", ErrRefused, err)
	case err != nil:
		return "", fmt.Errorf("workloadclient: submit a program: %w", err)
	case resp.Msg.GetWorkload().GetId().GetValue() == "":
		return "", errors.New("workloadclient: workloads-svc returned no program")
	}
	return resp.Msg.GetWorkload().GetId().GetValue(), nil
}

// LookupProgram asks how far a run is. ErrUnknownBuild: the queue never got it.
func (c *ConnectClient) LookupProgram(ctx context.Context, runID string) (ProgramState, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.client.GetWorkload(ctx, connect.NewRequest(&workloadsv1.GetWorkloadRequest{Id: &commonv1.UUID{Value: workloadID(runID)}}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return ProgramState{}, ErrUnknownBuild
	}
	if err != nil {
		return ProgramState{}, fmt.Errorf("workloadclient: look up a program: %w", err)
	}
	w, labels := resp.Msg.GetWorkload(), resp.Msg.GetWorkload().GetLabels()
	st := ProgramState{
		Status: w.GetStatus(), Stage: labels["stage"], ProviderID: labels["dispatched_provider_id"], Waits: labels["waiting_reason"],
		ExitCode: resp.Msg.GetResult().GetExitCode(), Failure: labels["result_failure"], Note: labels["result_note"],
		Retry: labels["result_retry"] == "true",
	}
	if t := w.GetStartedAt(); t != nil {
		st.ReadyAt = t.AsTime()
	}
	if t := w.GetFinishedAt(); t != nil {
		st.FinishedAt = t.AsTime()
	}
	// Left out until a computer has it.
	st.LastSeen, _ = time.Parse(time.RFC3339Nano, labels["last_seen_at"])
	return st, nil
}
