package server

import (
	"context"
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
func CloseWorkspace(st store.Closer) http.HandlerFunc { return ending("workspace", st.CloseWorkspace) }

// EndPerson is for gateway-bff, when a person has deleted the account:
//
//	DELETE /internal/v1/people/{person} -> 204
//
// What they have ordered in the workspaces of others and what is not over yet is cancelled.
func EndPerson(st store.Closer) http.HandlerFunc { return ending("person", st.EndPerson) }

func ending(whose string, end func(ctx context.Context, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(chi.URLParam(r, whose))
		if err != nil || id == uuid.Nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "no "+whose+" id")
			return
		}
		if err := end(r.Context(), id.String()); err != nil {
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
