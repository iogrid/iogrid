package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalInvited says whether an address is on the list of the invited. The
// website asks while it is closed: before it makes a ready sign-in link, and again
// and again about the address of an open session, which is a cookie of its own and
// ends no other way. The answer is about the list alone, also when this service
// itself is open: a website that is closed never lets in more than its list.
//
//	POST /internal/v1/invited
//	{"email":"…"}, the address as it was proven
//	204 it is on the list, 403 it is not
//
// The path must never be public: it would tell who is invited.
func (a *API) InternalInvited(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.Web)
		var about struct {
			Email string `json:"email"`
		}
		if err := json.NewDecoder(r.Body).Decode(&about); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		invited, err := a.Store.Invited(r.Context(), nil, about.Email)
		switch {
		case err != nil:
			writeFault(w, r, err)
		case !invited:
			writeError(w, http.StatusForbidden, "permission_denied", "this address is not invited")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}
