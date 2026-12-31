package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const (
	requestsShown = 200
	// noteMost is how long a note of a request can be, in bytes.
	noteMost = 1000
	// arrivedMost is how long ago a request can have come that somebody writes down today.
	arrivedMost = 366 * 24 * time.Hour
)

var requestAnswers = []struct {
	err         error
	status      int
	code, words string
}{
	{store.ErrNotFound, http.StatusNotFound, "not_found", "there is no such account or request"},
	{store.ErrRequestOpen, http.StatusConflict, "is_open", "the same request of this person is open already"},
	{store.ErrRequestEnded, http.StatusConflict, "has_ended", "this request has ended"},
	{store.ErrRequestRuns, http.StatusConflict, "is_set", "the account is set to be deleted, and that ends this request. Take that back first, or its owner does it by signing in"},
	{store.ErrNotSet, http.StatusConflict, "not_set", "the account is not set to be deleted"},
	{store.ErrBegun, http.StatusConflict, "has_begun", "the account is being deleted, it cannot be kept any more"},
	{store.ErrTheirOwn, http.StatusConflict, "their_own", "this person has set it on the website, and only they can take it back, by signing in"},
	{store.ErrNoFile, http.StatusConflict, "no_file", "make the file first: it is the answer"},
}

// MountRequests adds the register of those who want to see or to erase what we keep about them, and what this service
// keeps itself. gateway-bff has checked who asks and has written it down (MountActs). How an account is deleted stands
// in internal_leaving.go: that is the only way, also for a request that came by letter.
//
//	GET  /internal/v1/requests                         200 {"requests":[…]} the open ones first
//	GET  /internal/v1/people/{id}/requests             200 {"open":1, "requests":[…, with "steps"]}
//	POST /internal/v1/people/{id}/requests             201 {"id"}; 409 is_open
//	     {"wants":"see|erase", "arrived":"2026-12-31", "note":"…", "by":"<user id>"}
//	GET  /internal/v1/requests/{id}                    200 the request, and in "person" what the services know them by
//	POST /internal/v1/requests/{id}/file {"by"}        204 the file was made; 409 has_ended
//	POST /internal/v1/requests/{id}/keep {"by"}        204 the account is not deleted after all, and the request is open
//	                                                   again; 409 not_set, has_begun, their_own, has_ended
//	POST /internal/v1/requests/{id}/end                204; 409 has_ended, is_set, no_file
//	     {"how":"answered|refused|withdrawn", "note":"…", "by":"<user id>"}
//	POST /internal/v1/people/kept                      see package kept
func (a *API) MountRequests(r chi.Router, serviceToken string, callers *workload.Receiver) {
	r.Group(func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !svcauth.Allowed(r, serviceToken) {
					svcauth.Refuse(w, serviceToken)
					return
				}
				callers.Count(r, workload.GatewayBFF)
				next.ServeHTTP(w, r)
			})
		})
		of := func(do func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				id, err := uuid.Parse(chi.URLParam(r, "id"))
				if err != nil {
					writeError(w, http.StatusBadRequest, "invalid_argument", "invalid id")
					return
				}
				err = do(w, r, id)
				for _, known := range requestAnswers {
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
		r.Get("/internal/v1/requests", a.requests)
		r.Get("/internal/v1/people/{id}/requests", of(a.requestsOf))
		r.Post("/internal/v1/people/{id}/requests", of(a.askAboutData))
		r.Get("/internal/v1/requests/{id}", of(a.request))
		r.Post("/internal/v1/requests/{id}/file", of(doneBy(a.Store.FileMade)))
		r.Post("/internal/v1/requests/{id}/keep", of(doneBy(a.Store.KeepFor)))
		r.Post("/internal/v1/requests/{id}/end", of(a.endRequest))
		r.Post(kept.Path, func(w http.ResponseWriter, r *http.Request) {
			kept.Handler(a.Store.Pool, store.Kept, store.NotShown...)(w, r)
		})
	})
}

func (a *API) requests(w http.ResponseWriter, r *http.Request) {
	all, err := a.Store.Requests(r.Context(), requestsShown)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": append([]store.Request{}, all...)})
}

func (a *API) requestsOf(w http.ResponseWriter, r *http.Request, user uuid.UUID) error {
	all, err := a.Store.RequestsOf(r.Context(), user)
	if err != nil {
		return err
	}
	open := 0
	for _, one := range all {
		if one.EndedAt == nil {
			open++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"open": open, "requests": append([]store.Request{}, all...)})
	return nil
}

func (a *API) askAboutData(w http.ResponseWriter, r *http.Request, user uuid.UUID) error {
	var in struct {
		Wants   string    `json:"wants"`
		Arrived string    `json:"arrived"`
		Note    string    `json:"note"`
		By      uuid.UUID `json:"by"`
	}
	err := json.NewDecoder(r.Body).Decode(&in)
	in.Note = strings.TrimSpace(in.Note)
	arrived, noDay := time.Parse(time.DateOnly, in.Arrived)
	if err != nil || in.By == uuid.Nil || in.Wants != store.WantsSee && in.Wants != store.WantsErase {
		writeError(w, http.StatusBadRequest, "invalid_argument", `"wants" is see or erase, and "by" says who writes it down`)
		return nil
	}
	// Somewhere it is tomorrow already.
	if noDay != nil || time.Until(arrived) > 14*time.Hour || time.Since(arrived) > arrivedMost {
		writeError(w, http.StatusBadRequest, "invalid_argument", `"arrived" is the day on which it came, like 2026-12-31, and not more than a year ago`)
		return nil
	}
	if in.Note == "" || len(in.Note) > noteMost {
		writeError(w, http.StatusBadRequest, "invalid_argument", "say in a few words how you know that it is this person")
		return nil
	}
	id, err := a.Store.Ask(r.Context(), user, in.Wants, arrived, in.By, in.Note)
	if err == nil {
		writeJSON(w, http.StatusCreated, map[string]uuid.UUID{"id": id})
	}
	return err
}

func (a *API) request(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
	one, err := a.Store.RequestOf(r.Context(), id)
	if err != nil {
		return err
	}
	of, err := a.Store.PersonOf(r.Context(), one.UserID)
	if err == nil {
		writeJSON(w, http.StatusOK, struct {
			*store.Request
			Person kept.Person `json:"person"`
		}{one, of})
	}
	return err
}

// doneBy is a step of which there is nothing to say but who does it.
func doneBy(do func(ctx context.Context, request, by uuid.UUID) error) func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
	return func(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
		var in struct {
			By uuid.UUID `json:"by"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.By == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", `"by" says who does it`)
			return nil
		}
		err := do(r.Context(), id, in.By)
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	}
}

func (a *API) endRequest(w http.ResponseWriter, r *http.Request, id uuid.UUID) error {
	var in struct {
		How  string    `json:"how"`
		Note string    `json:"note"`
		By   uuid.UUID `json:"by"`
	}
	err := json.NewDecoder(r.Body).Decode(&in)
	in.Note = strings.TrimSpace(in.Note)
	if err != nil || in.By == uuid.Nil || in.How != store.Answered && in.How != store.Refused && in.How != store.Withdrawn {
		writeError(w, http.StatusBadRequest, "invalid_argument", `"how" is answered, refused or withdrawn, and "by" says who ends it`)
		return nil
	}
	if in.Note == "" || len(in.Note) > noteMost {
		writeError(w, http.StatusBadRequest, "invalid_argument", "say in a few words how it ended: the person may ask")
		return nil
	}
	err = a.Store.EndRequest(r.Context(), id, in.By, in.How, in.Note)
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}
