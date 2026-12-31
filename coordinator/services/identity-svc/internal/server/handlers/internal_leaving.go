package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Somebody deletes the account. This service keeps the wish and does the last step; gateway-bff,
// which knows all services, does what lies between (its leaving.go):
//
//	GET    /internal/v1/users/{id}/leaving               {"leaving": null | {…}, "workspaces": [{"id","name","others","closed"}]}
//	POST   /internal/v1/users/{id}/leaving {"gives_up":0} 201 {"asked_at","ends_at",…}; 409 others_in_team
//	       with "by" somebody who looks after ioGrid does it, for a person who has asked (internal_requests.go). The person
//	       gets a mail then, and "mailed" says whether one leaves
//	DELETE /internal/v1/users/{id}/leaving               204 the account is kept; 409 has_begun
//	GET    /internal/v1/users/{id}/gone                  200 {"gone": true} the account is deleted, or is being deleted
//	POST   /internal/v1/leavings/take                    200 {"user_id","mails",…} whose time has come, for ten minutes; 204 nobody
//	POST   /internal/v1/leavings/{id}/hold {"why":"…"}   204 it is looked at again in six hours
//	POST   /internal/v1/leavings/{id}/begin              204 from here on it cannot be taken back; 409 others_in_team
//	POST   /internal/v1/leavings/{id}/erase              204 nothing here names the person; 409 keys_left
//	DELETE /internal/v1/leavings/{id}                    204 all is done
//
// and the website asks which of the addresses in its own tables it can forget, because somebody has given
// them up here:
//
//	POST   /internal/v1/people/unknown {"mails":["…"]}   200 {"unknown":["…"]}

const (
	// LeavingAfter is how long somebody can change their mind.
	LeavingAfter = 7 * 24 * time.Hour
	leavingLease = 10 * time.Minute
	leavingHeld  = 6 * time.Hour
	mostUnknown  = 500
)

// heldBy is a word, not a sentence: the page has the sentences.
var heldBy = regexp.MustCompile(`^[a-z_]{1,40}$`)

var leavingAnswers = []struct {
	err         error
	status      int
	code, words string
}{
	{store.ErrNotFound, http.StatusNotFound, "not_found", "there is no such account, or nobody has asked"},
	{store.ErrOthersInTeam, http.StatusConflict, "others_in_team", "other people are in a workspace of this account"},
	{store.ErrBegun, http.StatusConflict, "has_begun", "the account is being deleted, it cannot be kept any more"},
	{store.ErrKeysLeft, http.StatusConflict, "keys_left", "a key that this person has made still works"},
}

// MountLeaving attaches them, outside of the bearer tokens of people.
func (a *API) MountLeaving(r chi.Router, serviceToken string, callers *workload.Receiver) {
	from := func(service string, do func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !svcauth.Allowed(r, serviceToken) {
				svcauth.Refuse(w, serviceToken)
				return
			}
			callers.Count(r, service)
			id, err := uuid.Parse(chi.URLParam(r, "id"))
			if err != nil && chi.URLParam(r, "id") != "" {
				writeError(w, http.StatusBadRequest, "invalid_argument", "invalid user id")
				return
			}
			err = do(w, r, id)
			for _, known := range leavingAnswers {
				if errors.Is(err, known.err) {
					writeError(w, known.status, known.code, known.words)
					return
				}
			}
			if err != nil {
				writeFault(w, r, err)
			}
		}
	}
	bff := func(do func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error) http.HandlerFunc {
		return from(workload.GatewayBFF, do)
	}
	done := func(do func(r *http.Request, id uuid.UUID) error) http.HandlerFunc {
		return bff(func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
			err := do(r, id)
			if err == nil {
				w.WriteHeader(http.StatusNoContent)
			}
			return err
		})
	}

	r.Get("/internal/v1/users/{id}/leaving", bff(func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
		l, own, err := a.Store.LeavingOf(r.Context(), id)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"leaving": l, "workspaces": append([]store.OwnWorkspace{}, own...)})
		}
		return err
	}))
	r.Post("/internal/v1/users/{id}/leaving", bff(func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
		var in struct {
			GivesUp int64      `json:"gives_up"`
			By      *uuid.UUID `json:"by"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.GivesUp < 0 {
			writeError(w, http.StatusBadRequest, "invalid_argument", `the body is {"gives_up": 0}`)
			return nil
		}
		mailed := false
		l, err := a.Store.LeaveFor(r.Context(), id, in.By, LeavingAfter, in.GivesUp, func(ctx context.Context, tx pgx.Tx, user uuid.UUID, addresses []string, at time.Time) (err error) {
			mailed, err = a.Mails.Leaves(ctx, tx, user, addresses, at)
			return err
		})
		if err == nil {
			writeJSON(w, http.StatusCreated, struct {
				*store.Leaving
				Mailed bool `json:"mailed"`
			}{l, mailed})
		}
		return err
	}))
	r.Delete("/internal/v1/users/{id}/leaving", done(func(r *http.Request, id uuid.UUID) error {
		return a.Store.Keep(r.Context(), id)
	}))
	r.Get("/internal/v1/users/{id}/gone", bff(func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
		gone, err := a.Store.Deleted(r.Context(), id)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]bool{"gone": gone})
		}
		return err
	}))
	r.Post("/internal/v1/leavings/take", bff(func(w http.ResponseWriter, r *http.Request, _ uuid.UUID) error {
		due, err := a.Store.TakeDue(r.Context(), leavingLease)
		switch {
		case err != nil:
			return err
		case due == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			writeJSON(w, http.StatusOK, due)
		}
		return nil
	}))
	r.Post("/internal/v1/leavings/{id}/hold", bff(func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
		var in struct {
			Why string `json:"why"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !heldBy.MatchString(in.Why) {
			writeError(w, http.StatusBadRequest, "invalid_argument", `the body is {"why": "one_word"}`)
			return nil
		}
		err := a.Store.Hold(r.Context(), id, in.Why, leavingHeld)
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	}))
	r.Post("/internal/v1/leavings/{id}/begin", done(func(r *http.Request, id uuid.UUID) error { return a.Store.Begin(r.Context(), id) }))
	r.Post("/internal/v1/leavings/{id}/erase", done(func(r *http.Request, id uuid.UUID) error { return a.Store.Erase(r.Context(), id) }))
	r.Delete("/internal/v1/leavings/{id}", done(func(r *http.Request, id uuid.UUID) error { return a.Store.Gone(r.Context(), id) }))
	r.Post("/internal/v1/people/unknown", from(workload.Web, func(w http.ResponseWriter, r *http.Request, _ uuid.UUID) error {
		var in struct {
			Mails []string `json:"mails"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Mails) > mostUnknown {
			writeError(w, http.StatusBadRequest, "invalid_argument", `the body is {"mails": ["…"]}, with at most 500`)
			return nil
		}
		unknown, err := a.Store.Unknown(r.Context(), in.Mails)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"unknown": append([]string{}, unknown...)})
		}
		return err
	}))
}
