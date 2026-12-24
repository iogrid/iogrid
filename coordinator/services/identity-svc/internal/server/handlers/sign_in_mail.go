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
// link that they mail themselves, and counts the mail for its mailbox. callers
// counts who asks, here and in the two below.
//
//	POST /internal/v1/sign-in-mails
//	{"email":"…", "console":false}
//	204 make the link
//	400 when this is not one address, 429 when the mailbox has had its mails: make none
func (a *API) InternalSignInMail(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return aboutMail(serviceToken, callers, []string{workload.Web, workload.Admin}, func(r *http.Request, about signInMail) (bool, error) {
		return true, a.Auth.CountMail(r.Context(), about.door(), about.Email)
	})
}

// InternalSignInMailLeaves is asked by the website when the person has the
// answer, before the mail leaves. Nobody is told what it says: it depends on
// whether the address has an account.
//
//	POST /internal/v1/sign-in-mails/leaves, with the X-Forwarded-For of the person's request
//	{"email":"…"}
//	204 send it, 429 send none
func (a *API) InternalSignInMailLeaves(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return aboutMail(serviceToken, callers, []string{workload.Web}, func(r *http.Request, about signInMail) (bool, error) {
		return a.Auth.MailLeaves(r.Context(), auth.DoorWebsite, about.Email, server.ClientIP(r.Header, r.RemoteAddr))
	})
}

// InternalSignInMailFailed is told that a counted mail did not reach the mail
// server, so that it does not count: "left" says whether it was allowed to leave,
// or the mail server was away before that.
//
//	POST /internal/v1/sign-in-mails/failed, with the X-Forwarded-For of the person's request
//	{"email":"…", "console":false, "left":false}
//	204
func (a *API) InternalSignInMailFailed(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return aboutMail(serviceToken, callers, []string{workload.Web, workload.Admin}, func(r *http.Request, about signInMail) (bool, error) {
		if !about.Left {
			return true, a.Auth.LinkFailed(r.Context(), about.door(), about.Email)
		}
		return true, a.Auth.MailFailed(r.Context(), auth.DoorWebsite, about.Email, server.ClientIP(r.Header, r.RemoteAddr))
	})
}

type signInMail struct {
	Email   string `json:"email"`
	Console bool   `json:"console"`
	Left    bool   `json:"left"`
}

func (m signInMail) door() auth.Door {
	if m.Console {
		return auth.DoorConsole
	}
	return auth.DoorWebsite
}

func aboutMail(serviceToken string, callers *workload.Receiver, from []string, answer func(*http.Request, signInMail) (bool, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, from...)
		var about signInMail
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&about); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		yes, err := answer(r, about)
		if err == nil && !yes {
			err = auth.ErrTooManyMails
		}
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case writeTooManyMails(w, err):
		case errors.Is(err, mail.ErrNotOneAddress):
			writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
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
