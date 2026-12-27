package handlers

import (
	"log/slog"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalFindPerson tells an operator, whom gateway-bff has checked, who is behind an address:
// exactly this one, in small or big letters. There is no search for a part of one and no list. It
// changes nothing.
//
//	POST /internal/v1/people/find {"mail":"…", "by":"<user id>"}
//	200 {"user":"…", "workspace":"…", "invited":true, "since":"…"}, each only where it is so:
//	{} for an address that is not known here; 400 this is not one address
//
// The address stands in the body, since a path is written into logs.
func (a *API) InternalFindPerson(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.wishes(serviceToken, callers, func(w http.ResponseWriter, r *http.Request, in aboutWishes) error {
		person, err := a.Auth.FindPerson(r.Context(), in.Mail)
		if err != nil {
			return err
		}
		a.Auth.Logger.Info("an operator has looked for a person", slog.String("by", in.By), slog.Bool("found", person.User != nil))
		writeJSON(w, http.StatusOK, person)
		return nil
	})
}
