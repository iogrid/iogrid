package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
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
//	{"email":"…", "browser":"the secret in the cookie of this browser", "known":true}
//	known: this address has signed in there before
//	202 for whomever; 400 this is not one address, 404 no codes here,
//	429 too many were asked for, 503 no mail can leave now
func (a *API) InternalAskForCode(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.aboutCodes(serviceToken, callers, http.StatusAccepted, func(r *http.Request) error {
		q, err := readCodeQuestion(r)
		if err != nil {
			return err
		}
		return a.Auth.AskForCode(r.Context(), q.Email, q.Browser, server.ClientIP(r.Header, r.RemoteAddr), q.Known)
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

// askForCode and signInWithCode are the same for a program of ours that keeps its own session, as
// the app on an iPhone does. "browser" is a secret that this copy of it has made up. What limits
// the website limits them too: so many mails for an address and for a caller, so many wrong tries.
//
//	POST /v1/auth/code {"email":"…", "browser":"…"}: the answers of InternalAskForCode
//	POST /v1/auth/code/use {"email":"…", "browser":"…", "code":"six digits"}
//	200 with the session, as after a link; the refusals of InternalUseCode; 401 who may not come in
func (a *API) askForCode(w http.ResponseWriter, r *http.Request) {
	a.answerCode(w, r, fault.TryAgain, func(q codeQuestion) error {
		// Everybody reaches this one, so its word that a browser is known counts nothing.
		if err := a.Auth.AskForCode(r.Context(), q.Email, q.Browser, server.ClientIP(r.Header, r.RemoteAddr), false); err != nil {
			return err
		}
		w.WriteHeader(http.StatusAccepted)
		return nil
	})
}

func (a *API) signInWithCode(w http.ResponseWriter, r *http.Request) {
	// The code may be used up when the session cannot be made.
	a.answerCode(w, r, fault.StartAgain, func(q codeQuestion) error {
		bundle, err := a.Auth.SignInWithCode(r.Context(), q.Email, q.Browser, q.Code, r)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, bundleToJSON(bundle))
		return nil
	})
}

func (a *API) answerCode(w http.ResponseWriter, r *http.Request, advice string, answer func(codeQuestion) error) {
	if !a.Auth.SendsCodes() {
		writeNoCodes(w)
		return
	}
	q, err := readCodeQuestion(r)
	if err == nil {
		err = answer(q)
	}
	if err != nil {
		writeCodeError(w, r, err, advice)
	}
}

type codeQuestion struct {
	Email   string `json:"email"`
	Browser string `json:"browser"`
	Code    string `json:"code"`
	Known   bool   `json:"known"`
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
		callers.Count(r, workload.Web, workload.Admin)
		if !a.Auth.SendsCodes() {
			writeNoCodes(w)
			return
		}
		if err := ask(r); err != nil {
			writeCodeError(w, r, err, fault.TryAgain)
			return
		}
		w.WriteHeader(status)
	}
}

func writeNoCodes(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "nobody signs in with a code here")
}

func writeCodeError(w http.ResponseWriter, r *http.Request, err error, advice string) {
	switch {
	case errors.Is(err, errNoQuestion), errors.Is(err, mail.ErrNotOneAddress), errors.Is(err, auth.ErrNoBrowser):
		writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
	case errors.Is(err, store.ErrTooManyCodes), errors.Is(err, store.ErrCodeTries):
		writeFailure(w, r, http.StatusTooManyRequests, "rate_limited", err)
	case errors.Is(err, store.ErrCodeWrong):
		writeFailure(w, r, http.StatusForbidden, "permission_denied", err)
	case errors.Is(err, store.ErrCodeOld):
		writeFailure(w, r, http.StatusGone, "not_found", err)
	default:
		// Who may not come in, and what is no fault of theirs.
		writeAuthErrorAdvice(w, r, err, http.StatusUnauthorized, "unauthenticated", advice)
	}
}
