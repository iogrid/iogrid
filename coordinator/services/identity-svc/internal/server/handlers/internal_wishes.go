package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// wishesShown is how many the operators get at once.
const wishesShown = 500

// aboutWishes are the calls that gateway-bff passes on: the first for anybody, two for whoever is signed
// in with the address, and the others for an operator, whom it has checked.
type aboutWishes struct {
	Mail  string `json:"mail"`
	What  string `json:"what"`
	Wants string `json:"wants"`
	By    string `json:"by"` // the user id of the operator
}

// InternalWish writes down that somebody asks for an invitation, or wants to hear when something
// opens. Nothing is mailed, and the answer is the same for every address.
//
//	POST /internal/v1/wishes, with the X-Forwarded-For of the person's request
//	{"mail":"…", "what":"invitation", "wants":"phone"|"mac"|"both"|"vpn" or nothing}
//	{"mail":"…", "what":"vpn"|"small"|"box"|"gpu"|"home"}
//	202 for whomever; 400 this is not one address, or no such wish; 429 too many were left
func (a *API) InternalWish(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.wishes(serviceToken, callers, func(w http.ResponseWriter, r *http.Request, in aboutWishes) error {
		if err := a.Auth.Wish(r.Context(), in.Mail, in.What, in.Wants, server.ClientIP(r.Header, r.RemoteAddr)); err != nil {
			return err
		}
		w.WriteHeader(http.StatusAccepted)
		return nil
	})
}

// InternalWaitsFor names what somebody is told of on the day it opens. The address is the one of a login,
// and stands in the body, so that no log has it.
//
//	POST /internal/v1/wishes/mine {"mail":"…"}
//	200 {"wishes":["box"]}; 400 this is not one address
func (a *API) InternalWaitsFor(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.wishes(serviceToken, callers, func(w http.ResponseWriter, r *http.Request, in aboutWishes) error {
		things, err := a.Auth.WaitsFor(r.Context(), in.Mail)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"wishes": things})
		return nil
	})
}

// InternalTakeWishBack: this address does not want to hear of that thing any more.
//
//	POST /internal/v1/wishes/take-back {"mail":"…", "what":"vpn"|"small"|"box"|"gpu"|"home"}
//	204, also when there was nothing; 400 this is not one address, or no such wish
func (a *API) InternalTakeWishBack(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.wishes(serviceToken, callers, func(w http.ResponseWriter, r *http.Request, in aboutWishes) error {
		if err := a.Auth.TakeWishBack(r.Context(), in.Mail, in.What); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// InternalWishes lists them for the operators, first who waits for an invitation, the newest on top.
//
//	GET /internal/v1/wishes
//	200 {"wishes":[{"mail", "what", "wants", "asked_at", "invited", "account"}], "all":12}
func (a *API) InternalWishes(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.wishes(serviceToken, callers, func(w http.ResponseWriter, r *http.Request, _ aboutWishes) error {
		wishes, all, err := a.Store.Wishes(r.Context(), wishesShown)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"wishes": wishes, "all": all})
		return nil
	})
}

// InternalInvite puts an address on the list of the invited, as `identity-svc invited add` does. Where
// the installation writes mails (package mails), whoever is new on it gets one. Elsewhere the operator
// writes to the person.
//
//	POST /internal/v1/wishes/invite {"mail":"…", "by":"<user id>"}
//	200 {"mailed":true} when a mail says it to the person, 204 when none does, also when it was on
//	the list; 400 this is not one address
func (a *API) InternalInvite(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.wishes(serviceToken, callers, func(w http.ResponseWriter, r *http.Request, in aboutWishes) error {
		isNew, err := a.Auth.InviteAndWrite(r.Context(), in.Mail)
		if err != nil {
			return err
		}
		a.Auth.Logger.Info("an operator has invited an address", slog.String("by", in.By), slog.Bool("new", isNew))
		if isNew && a.Mails.CanLeave() {
			writeJSON(w, http.StatusOK, map[string]bool{"mailed": true})
			return nil
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// InternalForgetWishes deletes all that was left with an address. An invitation stays.
//
//	POST /internal/v1/wishes/forget {"mail":"…", "by":"<user id>"}
//	204, also when there was nothing; 400 this is not one address
func (a *API) InternalForgetWishes(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return a.wishes(serviceToken, callers, func(w http.ResponseWriter, r *http.Request, in aboutWishes) error {
		if err := a.Auth.ForgetWishes(r.Context(), in.Mail); err != nil {
			return err
		}
		a.Auth.Logger.Info("an operator has deleted the wishes of an address", slog.String("by", in.By))
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// wishes is the door of these routes, and of the one that finds a person (internal_people.go). None
// may be public: they say who has asked and who has an account.
func (a *API) wishes(serviceToken string, callers *workload.Receiver, do func(http.ResponseWriter, *http.Request, aboutWishes) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.GatewayBFF)
		var in aboutWishes
		if r.Method != http.MethodGet && json.NewDecoder(r.Body).Decode(&in) != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON body")
			return
		}
		switch err := do(w, r, in); {
		case err == nil:
		case errors.Is(err, mail.ErrNotOneAddress), errors.Is(err, auth.ErrNoWish):
			writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
		case errors.Is(err, store.ErrTooManyWishes):
			writeFailure(w, r, http.StatusTooManyRequests, "rate_limited", err)
		default:
			writeFault(w, r, err)
		}
	}
}
