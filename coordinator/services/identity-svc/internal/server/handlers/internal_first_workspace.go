package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalFirstWorkspace names the workspace that what a person earned goes into: the oldest of his
// own, the same one that the website adds his earnings to. billing-svc asks before it moves money.
//
//	GET /internal/v1/users/{id}/workspace
//	{"workspace_id":"…"}, or null when he owns none
//
// "None" is an answer of its own and not a 404: an identity-svc from before this path answers 404,
// and that must not read as "he owns none".
func (a *API) InternalFirstWorkspace(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.BillingSvc)
		user, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid user id")
			return
		}
		first, err := a.Store.FirstOwnWorkspace(r.Context(), nil, user)
		if err != nil {
			writeFault(w, r, err)
			return
		}
		var out struct {
			WorkspaceID *uuid.UUID `json:"workspace_id"`
		}
		if first != uuid.Nil {
			out.WorkspaceID = &first
		}
		writeJSON(w, http.StatusOK, out)
	}
}
