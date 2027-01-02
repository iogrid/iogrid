package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalMailbox tells a mailbox from another without naming it: a one-way fingerprint that is the same for all
// spellings of an address. billing-svc asks before it gives somebody the first GRID of the VPN.
//
//	GET /internal/v1/users/{id}/mailbox
//	{"mailbox":"…"}, or "" when the person signs in without a mail address
func (a *API) InternalMailbox(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.BillingSvc)
		person, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid user id")
			return
		}
		mark, err := a.Auth.MailboxMark(r.Context(), person)
		if err != nil {
			writeFault(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"mailbox": mark})
	}
}
