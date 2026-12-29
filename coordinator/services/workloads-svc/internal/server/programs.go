package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// What a computer says about a customer's program (docs/contracts/programs-v1.md, section 4).

const programOver = "the program has already ended here"

// lastWords is how long after its end a run may still bring what it has written: it has some seconds to end
// when its customer stops it, and writes something then.
const lastWords = 2 * time.Minute

// longAgo, in seconds, is longer than any program runs: a run ends at the earliest when it was ready.
const longAgo = int64(10 * 365 * 24 * time.Hour / time.Second)

func programStatus(deps Deps, w http.ResponseWriter, r *http.Request, a *store.Assignment, said dispatcher.ProgramReport) {
	switch {
	case said.Status == store.StatusRunning && !dispatcher.KnownStage(said.Stage):
		http.Error(w, "stage must be fetching, starting or ready", http.StatusBadRequest)
		return
	case said.Status == store.StatusRejected:
		http.Error(w, "unknown status", http.StatusBadRequest)
		return
	}
	said.Failure = shortened(said.Failure, 32)
	switch err := deps.Dispatcher.ReportProgram(r.Context(), a.WorkloadID, a.ID, said); {
	case errors.Is(err, store.ErrInvalidState):
		http.Error(w, programOver, http.StatusConflict)
	case err != nil:
		fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("status of attempt %s not stored: %w", a.ID, err))
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"attempt_id": a.ID, "status": string(said.Status), "drained": true})
	}
}

func programLogs(deps Deps, w http.ResponseWriter, r *http.Request, a *store.Assignment, wl *store.Workload, from *uint64, text string) {
	over := wl.Status.Terminal() && time.Since(wl.Result.CompletedAt) > lastWords
	forwarded := 0
	if !over && text != "" && deps.ProgramLogs != nil {
		err := deps.ProgramLogs.ForwardProgramLog(r.Context(), wl.Labels["build_id"], from, text)
		if over = errors.Is(err, handlers.ErrBuildOver); !over && err != nil {
			fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("%w: log of attempt %s: %w", errNotPassedOn, a.ID, err))
			return
		}
		forwarded = 1
	}
	if over {
		http.Error(w, programOver, http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"attempt_id": a.ID, "forwarded": forwarded})
}
