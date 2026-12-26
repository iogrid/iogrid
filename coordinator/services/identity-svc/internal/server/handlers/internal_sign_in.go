package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// InternalSignIn finds or creates the user of a person whom the website has
// signed in, and answers with the one id that every service knows them by.
//
//	POST /internal/v1/users/sign-in
//	{"kind":"magic_link"|"google"|"apple", "email":"…", "email_verified":true,
//	 "subject":"…", "name":"…", "picture":"…", "web_id":"<uuid>"}
//	200 {"id":"<uuid>", "created":false}
//	400 when the body names no person, 403 when the address is not proven or, while
//	the installation is closed, not invited, 409 when it belongs to another account
//	of the same provider, or when the person has removed this one
//
// The caller decides who somebody is, so it needs the service token, and the
// path must never be public (scripts/check-public-routes.py). callers counts who it is.
func (a *API) InternalSignIn(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.Web)
		var in struct {
			Kind          store.IdentifierKind `json:"kind"`
			Email         string               `json:"email"`
			EmailVerified bool                 `json:"email_verified"`
			Subject       string               `json:"subject"`
			Name          string               `json:"name"`
			Picture       string               `json:"picture"`
			WebID         uuid.UUID            `json:"web_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		if !in.EmailVerified {
			writeError(w, http.StatusForbidden, "permission_denied", "the e-mail address is not verified")
			return
		}
		user, created, err := a.Auth.SignInUser(r.Context(), auth.SignIn{
			Kind: in.Kind, Email: in.Email, Subject: in.Subject, Name: in.Name, Picture: in.Picture, WebID: in.WebID,
		})
		switch {
		case errors.Is(err, auth.ErrInvalidSignIn):
			writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
		case errors.Is(err, auth.ErrNotInvited):
			writeFailure(w, r, http.StatusForbidden, "permission_denied", err)
		case errors.Is(err, auth.ErrAddressTaken), errors.Is(err, auth.ErrRemoved):
			writeFailure(w, r, http.StatusConflict, "already_exists", err)
		case err != nil:
			writeFault(w, r, err)
		default:
			writeJSON(w, http.StatusOK, map[string]any{"id": user.ID, "created": created})
		}
	}
}
