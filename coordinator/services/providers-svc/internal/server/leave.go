package server

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// EndOwner is for gateway-bff, when an owner has deleted the account:
//
//	DELETE /internal/v1/owners/{owner} -> 200 {"machines": ["<id>", ...]}
//
// Every computer is given back, and nothing says any more who had it and where. The answer names
// all of them, so that workloads-svc can let go what one of them still works on.
func EndOwner(st store.Leaver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		owner, err := uuid.Parse(chi.URLParam(r, "owner"))
		if err != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "no id of an owner")
			return
		}
		machines, err := st.EndOwner(r.Context(), owner.String())
		if err != nil {
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string][]string{"machines": machines})
	}
}
