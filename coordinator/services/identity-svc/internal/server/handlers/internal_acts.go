package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const (
	actsShown = 100
	// longestAct is what one act may say about itself.
	longestAct = 4 << 10
)

// MountActs adds the log of what the people who look after ioGrid do. gateway-bff writes it, for every act and before it.
//
//	POST /internal/v1/acts {"by":"<user id>", "act":"POST /credit/grants", "said":{…}, "before":{…}}    201 {"id":7}
//	POST /internal/v1/acts/{id}/end {"status":200, "after":{…}}                                         204
//	GET  /internal/v1/acts?before=<id>                                                                  200 {"acts":[…], "more":true}
//
// "before" and "after" are how the thing stood that the act changes. They are left out where nothing changes.
func (a *API) MountActs(r chi.Router, serviceToken string, callers *workload.Receiver) {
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
		r.Post("/internal/v1/acts", a.beginAct)
		r.Post("/internal/v1/acts/{id}/end", a.endAct)
		r.Get("/internal/v1/acts", a.acts)
	})
}

func (a *API) beginAct(w http.ResponseWriter, r *http.Request) {
	var in struct {
		By     uuid.UUID       `json:"by"`
		Act    string          `json:"act"`
		Said   json.RawMessage `json:"said"`
		Before json.RawMessage `json:"before"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, longestAct)).Decode(&in) != nil || in.By == uuid.Nil || in.Act == "" || len(in.Act) > 300 {
		writeError(w, http.StatusBadRequest, "invalid_argument", "by and act are needed")
		return
	}
	if len(in.Said) == 0 {
		in.Said = json.RawMessage("{}")
	}
	id, err := a.Store.BeginAct(r.Context(), in.By, in.Act, in.Said, in.Before)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (a *API) endAct(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var in struct {
		Status int             `json:"status"`
		After  json.RawMessage `json:"after"`
	}
	if err != nil || json.NewDecoder(http.MaxBytesReader(w, r.Body, longestAct)).Decode(&in) != nil || in.Status < 100 || in.Status > 599 {
		writeError(w, http.StatusBadRequest, "invalid_argument", "id and status are needed")
		return
	}
	if err := a.Store.EndAct(r.Context(), id, in.Status, in.After); err != nil {
		writeFault(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) acts(w http.ResponseWriter, r *http.Request) {
	before := int64(0)
	if s := r.URL.Query().Get("before"); s != "" {
		var err error
		if before, err = strconv.ParseInt(s, 10, 64); err != nil || before < 1 {
			writeError(w, http.StatusBadRequest, "invalid_argument", "before is the number of an act")
			return
		}
	}
	acts, err := a.Store.Acts(r.Context(), before, actsShown+1)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	more := len(acts) > actsShown
	if more {
		acts = acts[:actsShown]
	}
	if acts == nil {
		acts = []store.Act{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"acts": acts, "more": more})
}
