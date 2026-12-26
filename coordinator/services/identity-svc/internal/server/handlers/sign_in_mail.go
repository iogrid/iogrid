package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalSignInMail is asked by the website and the admin console before each
// link that they mail themselves. callers counts who asks, here and in the two
// below.
//
//	POST /internal/v1/sign-in-mails, with the X-Forwarded-For of the person's request
//	{"email":"…", "console":false}
//	204 make the link, its mail is counted and leaves
//	202 make the link, and ask after the answer whether its mail leaves
//	400 when this is not one address, 429 when it has had its mails or, while the
//	installation is closed, the caller has asked too often: make none
func (a *API) InternalSignInMail(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return aboutMail(serviceToken, callers, func(r *http.Request, about signInMail) (int, error) {
		caller := server.ClientIP(r.Header, r.RemoteAddr)
		counted, err := a.Auth.CountMail(r.Context(), about.door(), about.Email, caller)
		if err != nil || !counted {
			return http.StatusAccepted, err
		}
		if r.Context().Err() != nil { // the site no longer waits for the answer, and makes no link
			return http.StatusNoContent, a.Auth.MailFailed(r.Context(), about.door(), about.Email, caller, true)
		}
		return http.StatusNoContent, nil
	})
}

// InternalSignInMailLeaves is asked after a 202, when the person has the answer
// and before the mail leaves. Nobody is told what it says: it depends on whether
// the address has an account. The console asks only for an administrator.
//
//	POST /internal/v1/sign-in-mails/leaves
//	{"email":"…", "console":false}
//	204 send it, 429 send none
func (a *API) InternalSignInMailLeaves(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return aboutMail(serviceToken, callers, func(r *http.Request, about signInMail) (int, error) {
		leaves, err := a.Auth.MailLeaves(r.Context(), about.door(), about.Email)
		if err != nil {
			return 0, err
		}
		if !leaves {
			return 0, auth.ErrTooManyMails
		}
		if r.Context().Err() != nil { // as above
			return http.StatusNoContent, a.Auth.MailFailed(r.Context(), about.door(), about.Email, "", false)
		}
		return http.StatusNoContent, nil
	})
}

// InternalSignInMailFailed is told that a counted mail has not left, so that it
// does not count: "counted" says whether the first question has counted it, or
// the second.
//
//	POST /internal/v1/sign-in-mails/failed, with the X-Forwarded-For of the person's request
//	{"email":"…", "console":false, "counted":true}
//	204
func (a *API) InternalSignInMailFailed(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return aboutMail(serviceToken, callers, func(r *http.Request, about signInMail) (int, error) {
		caller := server.ClientIP(r.Header, r.RemoteAddr)
		return http.StatusNoContent, a.Auth.MailFailed(r.Context(), about.door(), about.Email, caller, about.Counted)
	})
}

type signInMail struct {
	Email   string `json:"email"`
	Console bool   `json:"console"`
	Counted bool   `json:"counted"`
}

func (m signInMail) door() auth.Door {
	if m.Console {
		return auth.DoorConsole
	}
	return auth.DoorWebsite
}

func aboutMail(serviceToken string, callers *workload.Receiver, answer func(*http.Request, signInMail) (status int, err error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.Web, workload.Admin)
		var about signInMail
		if err := json.NewDecoder(r.Body).Decode(&about); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		status, err := answer(r, about)
		switch {
		case err == nil:
			w.WriteHeader(status)
		case writeTooManyMails(w, r, err):
		case errors.Is(err, mail.ErrNotOneAddress):
			writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
		default:
			writeFault(w, r, err)
		}
	}
}

// writeTooManyMails answers 429 when that is what the error says.
func writeTooManyMails(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, auth.ErrTooManyMails) {
		return false
	}
	writeFailure(w, r, http.StatusTooManyRequests, "rate_limited", err)
	return true
}
