package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// CloseWorkspace is for gateway-bff, when the owner of a workspace has deleted the account:
//
//	DELETE /internal/v1/workspaces/{workspace} -> 204
//
// What runs there is cancelled, and nothing in its orders names the customer any more.
func CloseWorkspace(st store.Closer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(chi.URLParam(r, "workspace"))
		if err != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "no workspace id")
			return
		}
		if err := st.CloseWorkspace(r.Context(), id.String()); err != nil {
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
