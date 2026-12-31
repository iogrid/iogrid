package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalInvited says whether an address is on the list of the invited. The
// website asks while it is closed: before it makes a ready sign-in link, and again
// and again about the address of an open session, which is a cookie of its own and
// ends no other way. The answer is about the list alone, also when this service
// itself is open: a website that is closed never lets in more than its list.
//
// With a user it is about that session: an account that is deleted has none, also
// when its address was invited anew. A website that is open asks for this alone.
//
//	POST /internal/v1/invited
//	{"email":"…", "user":"…"}, the address as it was proven, and whose session it is
//	204 it is on the list, 403 permission_denied it is not, 403 gone the account is deleted
//
// The console asks about the addresses of the operators, to say in its log which of them gets no code.
//
// The path must never be public: it would tell who is invited.
func (a *API) InternalInvited(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.Web, workload.Admin)
		var about struct {
			Email string    `json:"email"`
			User  uuid.UUID `json:"user"`
		}
		if err := json.NewDecoder(r.Body).Decode(&about); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		var gone bool
		var err error
		if about.User != uuid.Nil {
			gone, err = a.Store.Deleted(r.Context(), about.User)
		}
		var invited bool
		if err == nil && !gone {
			invited, err = a.Store.Invited(r.Context(), nil, about.Email)
		}
		switch {
		case err != nil:
			writeFault(w, r, err)
		case gone:
			writeError(w, http.StatusForbidden, "gone", "this account is deleted")
		case !invited:
			writeError(w, http.StatusForbidden, "permission_denied", "this address is not invited")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}
