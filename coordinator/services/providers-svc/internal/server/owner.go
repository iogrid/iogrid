package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// What an owner does with one of his machines. gateway-bff calls these for the person who is
// signed in, and names him in "by". The store holds that against the owner of the machine, and a
// machine of somebody else is one that does not exist.

// termsVersion is the date of a text for owners.
var termsVersion = regexp.MustCompile(`^20\d\d-[01]\d-[0-3]\d$`)

// askForCheck stores that an owner asks ioGrid to check his Mac, and which text he accepts:
//
//	{"by": "<user id>", "terms_version": "2026-12-26"}
func askForCheck(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By           string `json:"by"`
			TermsVersion string `json:"terms_version"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		by, idErr := uuid.Parse(in.By)
		if err != nil || idErr != nil || !termsVersion.MatchString(in.TermsVersion) {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"by" and the date of the terms in "terms_version" are needed`)
			return
		}
		_, err = st.AskForCheck(r.Context(), chi.URLParam(r, "id"), by.String(), in.TermsVersion)
		answerOwner(w, r, err)
	}
}

// getTerms tells what a person has answered to the terms for owners, as store.OwnerTerms.
func getTerms(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		terms, err := st.OwnerTerms(r.Context(), chi.URLParam(r, "user"))
		if err != nil {
			answerOwner(w, r, err)
			return
		}
		answerJSON(w, terms)
	}
}

// answerTerms keeps the yes or the no of a person to one version of them, for all machines of this person:
//
//	{"version": "2026-12-28", "yes": true}
func answerTerms(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Version string `json:"version"`
			Yes     *bool  `json:"yes"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		user, idErr := uuid.Parse(chi.URLParam(r, "user"))
		if err != nil || idErr != nil || !termsVersion.MatchString(in.Version) || in.Yes == nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `the date of the terms in "version" and "yes" (true or false) are needed`)
			return
		}
		answerOwner(w, r, st.AnswerTerms(r.Context(), user.String(), in.Version, *in.Yes))
	}
}

// removeProvider takes a machine out of its owner's account: {"by": "<user id>"}
//
// {"by": "<user id>", "same_as": "<id of a machine>"} is his yes to the question of MachineProgram.SameAs: that one is
// this machine, set up again. It gets the name.
func removeProvider(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By     string `json:"by"`
			SameAs string `json:"same_as"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		by, idErr := uuid.Parse(in.By)
		if err != nil || idErr != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"by" is needed`)
			return
		}
		if in.SameAs != "" {
			answerOwner(w, r, st.SameComputer(r.Context(), by.String(), in.SameAs, chi.URLParam(r, "id")))
			return
		}
		answerOwner(w, r, st.RemoveProvider(r.Context(), by.String(), chi.URLParam(r, "id")))
	}
}

// otherComputer is the no to that question: {"by": "<user id>"}
func otherComputer(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By string `json:"by"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		by, idErr := uuid.Parse(in.By)
		if err != nil || idErr != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"by" is needed`)
			return
		}
		answerOwner(w, r, st.OtherComputer(r.Context(), by.String(), chi.URLParam(r, "id")))
	}
}

// pauseProvider lets a machine take nothing new, or takes that back:
//
//	{"by": "<user id>", "on": true}
//
// A build there goes to its end, and an open phone closes. {"on": false} ends only what {"on": true} has begun: a pause that
// somebody has made at the machine itself goes on until he ends it there.
func pauseProvider(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By string `json:"by"`
			On *bool  `json:"on"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		by, idErr := uuid.Parse(in.By)
		if err != nil || idErr != nil || in.On == nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"by" and "on" (true or false) are needed`)
			return
		}
		answerOwner(w, r, st.SetPaused(r.Context(), chi.URLParam(r, "id"), by.String(), *in.On))
	}
}

func answerOwner(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		svcauth.Error(w, http.StatusNotFound, "not_found", "you have no such machine")
	case errors.Is(err, store.ErrAnotherComputer):
		svcauth.Error(w, http.StatusConflict, "still_at_work", "the machine from before has been heard since, so these are two")
	case errors.Is(err, store.ErrNoBuilds):
		svcauth.Error(w, http.StatusConflict, "no_builds", "this machine takes no builds, so there is nothing to check; switch them on first")
	case errors.Is(err, store.ErrPairedAway):
		svcauth.Error(w, http.StatusConflict, "paired_elsewhere", "this machine was added to another account since; add it to yours again with a new command, then ask")
	case errors.Is(err, store.ErrNotTrustable):
		svcauth.Error(w, http.StatusConflict, "stopped", "ioGrid has stopped this machine")
	case err != nil:
		a := fault.New(r, err, fault.TryAgain)
		svcauth.Error(w, a.Status, a.Code, a.Message)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
