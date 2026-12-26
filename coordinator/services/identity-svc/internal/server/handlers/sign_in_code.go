package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalSignInCodes says whether somebody can sign in with a code here.
//
//	GET /internal/v1/sign-in-codes
//	204 yes, 404 no
func (a *API) InternalSignInCodes(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.aboutCodes(serviceToken, callers, http.StatusNoContent, func(*http.Request) error { return nil })
}

// InternalAskForCode has a code mailed to somebody who wants to sign in. The answer
// comes before it is decided whether one leaves, and says nothing about that.
//
//	POST /internal/v1/sign-in-codes, with the X-Forwarded-For of the person's request
//	{"email":"…", "browser":"the secret in the cookie of this browser"}
//	202 for whomever; 400 this is not one address, 404 no codes here,
//	429 too many were asked for, 503 no mail can leave now
func (a *API) InternalAskForCode(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.aboutCodes(serviceToken, callers, http.StatusAccepted, func(r *http.Request) error {
		q, err := readCodeQuestion(r)
		if err != nil {
			return err
		}
		return a.Auth.AskForCode(r.Context(), q.Email, q.Browser, server.ClientIP(r.Header, r.RemoteAddr))
	})
}

// InternalUseCode uses up a code. After a 204 the address is proven, and the website
// signs the person in as after a link (InternalSignIn), which asks who may come in.
//
//	POST /internal/v1/sign-in-codes/use
//	{"email":"…", "browser":"…", "code":"six digits"}
//	204 it is the code; 403 it is not, 410 there is none that is still good,
//	429 it had too many wrong tries, 400 and 404 as above
func (a *API) InternalUseCode(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.aboutCodes(serviceToken, callers, http.StatusNoContent, func(r *http.Request) error {
		q, err := readCodeQuestion(r)
		if err != nil {
			return err
		}
		return a.Auth.UseCode(r.Context(), q.Email, q.Browser, q.Code)
	})
}

type codeQuestion struct {
	Email   string `json:"email"`
	Browser string `json:"browser"`
	Code    string `json:"code"`
}

var errNoQuestion = errors.New("invalid JSON body")

func readCodeQuestion(r *http.Request) (q codeQuestion, err error) {
	if json.NewDecoder(r.Body).Decode(&q) != nil {
		return q, errNoQuestion
	}
	return q, nil
}

func (a *API) aboutCodes(serviceToken string, callers *workload.Receiver, status int, ask func(*http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.Web)
		if !a.Auth.SendsCodes() {
			writeError(w, http.StatusNotFound, "not_found", "nobody signs in with a code here")
			return
		}
		err := ask(r)
		switch {
		case err == nil:
			w.WriteHeader(status)
		case errors.Is(err, errNoQuestion), errors.Is(err, mail.ErrNotOneAddress), errors.Is(err, auth.ErrNoBrowser):
			writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
		case errors.Is(err, store.ErrTooManyCodes), errors.Is(err, store.ErrCodeTries):
			writeFailure(w, r, http.StatusTooManyRequests, "rate_limited", err)
		case errors.Is(err, store.ErrCodeWrong):
			writeFailure(w, r, http.StatusForbidden, "permission_denied", err)
		case errors.Is(err, store.ErrCodeOld):
			writeFailure(w, r, http.StatusGone, "not_found", err)
		default:
			writeFault(w, r, err)
		}
	}
}
