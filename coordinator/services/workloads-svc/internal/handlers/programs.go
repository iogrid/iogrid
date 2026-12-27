package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// What build-gateway and this service tell each other about the runs of customers' programs
// (docs/contracts/programs-v1.md): POST /internal/v1/programs/runs/{run}/status says that something has
// changed, and build-gateway asks GetWorkload what it is. There is one way to learn the state of a run.

// ProgramLogs takes what a program has written.
type ProgramLogs interface {
	// ForwardProgramLog passes one part on. from is where it begins in all that the program has written, nil
	// if its computer did not say. ErrBuildOver: nobody wants more of this run.
	ForwardProgramLog(ctx context.Context, run string, from *uint64, text string) error
}

func (f *HTTPBuildGatewayForwarder) programURL(run, what string) string {
	return f.BaseURL + "/internal/v1/programs/runs/" + url.PathEscape(run) + "/" + what
}

// ProgramJob is dispatcher.D.ProgramJob.
func (f *HTTPBuildGatewayForwarder) ProgramJob(ctx context.Context, run string) (map[string]json.RawMessage, error) {
	job := map[string]json.RawMessage{}
	err := f.callAt(ctx, http.MethodGet, f.programURL(run, "job"), "job of a program", nil, &job)
	if errors.Is(err, ErrBuildOver) {
		err = store.ErrInvalidState
	}
	return job, err
}

// TellProgram is dispatcher.D.TellProgram.
func (f *HTTPBuildGatewayForwarder) TellProgram(ctx context.Context, run string) error {
	return f.callAt(ctx, http.MethodPost, f.programURL(run, "status"), "news of a program", struct{}{}, nil)
}

// ForwardProgramLog implements ProgramLogs.
func (f *HTTPBuildGatewayForwarder) ForwardProgramLog(ctx context.Context, run string, from *uint64, text string) error {
	return f.callAt(ctx, http.MethodPost, f.programURL(run, "logs"), "log of a program", struct {
		From *uint64 `json:"from,omitempty"`
		Text string  `json:"text"`
	}{from, text}, nil)
}

// programState adds to the state of a run what build-gateway charges by: which computer has it, how far it
// is, and when that was last heard of. started_at is when it was ready, and finished_at when it ended.
func (h *SubmissionHandler) programState(ctx context.Context, w *store.Workload, labels map[string]string) error {
	attempts, err := h.Store.AssignmentsForWorkload(ctx, w.ID)
	if err != nil || len(attempts) == 0 {
		return err
	}
	a := attempts[len(attempts)-1]
	labels["dispatched_provider_id"], labels["stage"] = a.ProviderID, a.Stage
	if !a.LastSeenAt.IsZero() {
		labels["last_seen_at"] = a.LastSeenAt.UTC().Format(time.RFC3339Nano)
	}
	if w.Result != nil && w.Result.Retry {
		labels["result_retry"] = "true"
	}
	return nil
}
