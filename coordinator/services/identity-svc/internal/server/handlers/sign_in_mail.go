package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// InternalSignInMail is asked by the website and the admin console before each
// mail with a sign-in link that they send themselves, and counts it.
//
//	POST /internal/v1/sign-in-mails, with the X-Forwarded-For of the person's request
//	{"email":"…", "console":false}
//	204 send it
//	400 when this is not one address, 429 when a limit is reached: send none
func (a *API) InternalSignInMail(serviceToken string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		var in struct {
			Email   string `json:"email"`
			Console bool   `json:"console"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		err := a.Auth.CountSignInMail(r.Context(), in.Email, server.ClientIP(r.Header, r.RemoteAddr), in.Console)
		switch {
		case writeTooManyMails(w, err):
		case err != nil:
			writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// writeTooManyMails answers 429 when that is what the error says.
func writeTooManyMails(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, auth.ErrTooManyMails) {
		return false
	}
	writeError(w, http.StatusTooManyRequests, "rate_limited", err.Error())
	return true
}
