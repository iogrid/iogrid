package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/mails"
	"github.com/iogrid/iogrid/coordinator/shared/news"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalNews takes from another service that something has happened of which a person gets a mail.
// The same event may be told as often as one likes: there is one mail.
//
//	POST /internal/v1/mails, a news.Event
//	200 {"state":"taken"|"waits"|"known"|"enough"|"old"|"nobody"|"off"}; 400 there is no such event
func (a *API) InternalNews(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.BillingSvc, workload.BuildGateway)
		var e news.Event
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&e) != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		state, err := a.Mails.Tell(r.Context(), e)
		switch {
		case errors.Is(err, mails.ErrBad):
			writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
		case err != nil:
			writeFault(w, r, err)
		default:
			writeJSON(w, http.StatusOK, map[string]string{"state": state})
		}
	}
}
