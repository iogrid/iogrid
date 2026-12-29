package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Who has made which API key, so that it ends with the membership of its maker. gateway-bff says it
// here when it has made one, and ends those that this service names. build-gateway only says it, of a
// key for a program that its maker has said yes to:
//
//	POST   /internal/v1/keys {"id", "workspace_id", "maker"}   204; 403 permission_denied: end it at once
//	GET    /internal/v1/keys/to-end?workspace={id}             200 {"keys":[{"id","workspace_id"}]}; without one: of all.
//	                                                           500 at most: ask again until there is none
//	GET    /internal/v1/keys/made?workspace={id}               200 {"keys":["id"]}, those whose maker is known
//	DELETE /internal/v1/keys/{id}                              204 it has ended

// MountKeys attaches them, outside of the bearer tokens of people.
func (a *API) MountKeys(r chi.Router, serviceToken string, callers *workload.Receiver) {
	from := func(do http.HandlerFunc, services ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !svcauth.Allowed(r, serviceToken) {
				svcauth.Refuse(w, serviceToken)
				return
			}
			callers.Count(r, append(services, workload.GatewayBFF)...)
			do(w, r)
		}
	}
	r.Post("/internal/v1/keys", from(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			store.MadeKey
			Maker uuid.UUID `json:"maker"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.ID == uuid.Nil || in.WorkspaceID == uuid.Nil || in.Maker == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", `the body is {"id", "workspace_id", "maker"}`)
			return
		}
		if err := a.Store.NoteKey(r.Context(), in.MadeKey, in.Maker); err != nil {
			writeTeam(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}, workload.BuildGateway))
	r.Get("/internal/v1/keys/to-end", from(func(w http.ResponseWriter, r *http.Request) {
		of := uuid.Nil
		if q := r.URL.Query().Get("workspace"); q != "" {
			var err error
			if of, err = uuid.Parse(q); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_argument", "invalid workspace id")
				return
			}
		}
		keys, err := a.Store.KeysToEnd(r.Context(), of)
		if err != nil {
			writeFault(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"keys": append([]store.MadeKey{}, keys...)})
	}))
	r.Get("/internal/v1/keys/made", from(func(w http.ResponseWriter, r *http.Request) {
		workspace, err := uuid.Parse(r.URL.Query().Get("workspace"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid workspace id")
			return
		}
		keys, err := a.Store.KeysWithMaker(r.Context(), workspace)
		if err != nil {
			writeFault(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"keys": append([]uuid.UUID{}, keys...)})
	}))
	r.Delete("/internal/v1/keys/{id}", from(func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid key id")
			return
		}
		if err := a.Store.KeyEnded(r.Context(), id); err != nil {
			writeFault(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}
