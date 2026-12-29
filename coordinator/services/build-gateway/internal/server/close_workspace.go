package server

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// closeWorkspace is DELETE /internal/v1/workspaces/{workspace}. gateway-bff calls it when the owner
// of the workspace deletes the account: from here on its API keys are refused, its phones, programs, links and
// builds end, the apps on the phones of its testers are taken back, and the files go with the next
// round of Purge. 204, also for a workspace without a build and for one that is closed. After 503
// the same call goes on where this one stopped.
func (h *handlers) closeWorkspace(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "workspace")
	var withdraw func(context.Context, string) error
	if h.deps.Installs != nil {
		withdraw = func(ctx context.Context, build string) error {
			return h.deps.Installs.Withdraw(ctx, workspace, build, "")
		}
	}
	if err := h.deps.Service.CloseWorkspace(r.Context(), workspace, withdraw); err != nil {
		h.deps.Logger.ErrorContext(r.Context(), "a workspace is not closed yet",
			slog.String("workspace_id", workspace), slog.String("error", err.Error()))
		writeError(w, http.StatusServiceUnavailable, "unavailable", "not everything of this workspace has ended yet; send the same request again")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// endPerson is DELETE /internal/v1/people/{person}. gateway-bff calls it when a person deletes the
// account, beside closeWorkspace for the workspaces that go with it: what they have begun in the
// workspaces of others and what is not over yet ends. 204, also for whoever has nothing here.
func (h *handlers) endPerson(w http.ResponseWriter, r *http.Request) {
	person, err := uuid.Parse(chi.URLParam(r, "person"))
	if err != nil || person == uuid.Nil {
		writeError(w, http.StatusBadRequest, "bad_request", "no id of a person")
		return
	}
	if err := h.deps.Service.EndPerson(r.Context(), person.String()); err != nil {
		h.deps.Logger.ErrorContext(r.Context(), "not everything of a person has ended yet",
			slog.String("user_id", person.String()), slog.String("error", err.Error()))
		writeError(w, http.StatusServiceUnavailable, "unavailable", "not everything of this person has ended yet; send the same request again")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
