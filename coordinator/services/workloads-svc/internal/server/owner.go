package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// What the owner of a machine reads about it, and what happens when he removes it.

// lastAnswer is what a Mac gets that its owner has removed. Its program ends a virtual machine
// when an answer does not name it any more, and after a refusal it leaves all of them running.
func lastAnswer(deps Deps, w http.ResponseWriter, r *http.Request, id string) {
	if err := deps.Dispatcher.Release(r.Context(), id); err != nil {
		// The answer is the same: what is left here ends with the next poll, or without one.
		deps.logger().Warn("machine not released", slog.String("provider_id", id), slog.String("error", err.Error()))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"provider_id": id, "count": 0, "assignments": []any{}, "active": []string{}})
}

// releaseHandler is for gateway-bff, right after an owner has removed a machine.
func releaseHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(chi.URLParam(r, "providerID"))
		if err != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "no provider id")
			return
		}
		switch err := deps.Dispatcher.Release(r.Context(), id.String()); {
		case errors.Is(err, dispatcher.ErrNotRemoved):
			svcauth.Error(w, http.StatusConflict, "failed_precondition", "its owner has not removed this machine")
		case err != nil:
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// switchOffHandler is for gateway-bff: an owner switches off, on whatever device he sits, what his
// Mac does for others.
//
//	POST /internal/v1/providers/{id}/switch-off {"by": "<user id>", "platforms": ["ios"]}
//	-> 204
//
// The Mac hears it with its next poll and does it by itself (ADR 0011). There is no such order to
// switch something on: only the Mac can.
func switchOffHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By        string   `json:"by"`
			Platforms []string `json:"platforms"`
		}
		id, idErr := uuid.Parse(chi.URLParam(r, "providerID"))
		err := json.NewDecoder(r.Body).Decode(&in)
		by, byErr := uuid.Parse(in.By)
		known := func(p string) bool { return slices.Contains(store.Platforms, p) }
		if err := errors.Join(idErr, err, byErr); err != nil || len(in.Platforms) == 0 || !every(in.Platforms, known) {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `a provider id, "by" and "platforms" are needed: `+strings.Join(store.Platforms, ", "))
			return
		}
		switch err := deps.Store.SwitchOff(r.Context(), id.String(), by.String(), in.Platforms); {
		case errors.Is(err, store.ErrNotFound):
			svcauth.Error(w, http.StatusNotFound, "not_found", "you have no such Mac that takes orders")
		case errors.Is(err, store.ErrInvalidState):
			svcauth.Error(w, http.StatusConflict, "only_there", "this Mac is changed only at the Mac itself: its program is older, or you have set it up by hand")
		case err != nil:
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func every(list []string, ok func(string) bool) bool {
	return !slices.ContainsFunc(list, func(s string) bool { return !ok(s) })
}

// heardWithin is how long what a Mac has said in its poll is news. It polls every 10 seconds.
const heardWithin = 5 * time.Minute

// macsHandler tells gateway-bff what the Macs of an owner say about themselves:
//
//	GET /internal/v1/macs?owner=<user id>
//	-> {"macs": [{"provider_id", "cannot_build": "preparing: ...", "cannot_fetch": "...", "renews": true, "hears": true}]}
//
// An empty cannot_build: it can take a build or a phone now, and orders for it do come. cannot_fetch: why it cannot get
// another image than it has, so perhaps none for the iPhone. renews: its owner has changed
// something, and it does that when nothing runs there any more. hears: switch-off works for it.
// One that is not there has not asked for any in the last minutes.
func macsHandler(deps Deps) http.HandlerFunc {
	type mac struct {
		ProviderID  string `json:"provider_id"`
		CannotBuild string `json:"cannot_build"`
		CannotFetch string `json:"cannot_fetch,omitempty"`
		Renews      bool   `json:"renews,omitempty"`
		Hears       bool   `json:"hears,omitempty"`
	}
	return func(w http.ResponseWriter, r *http.Request) {
		owner, err := uuid.Parse(r.URL.Query().Get("owner"))
		if err != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"owner" is needed, a user id`)
			return
		}
		macs, err := deps.Store.Macs(r.Context(), time.Now().Add(-heardWithin))
		if err != nil {
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
			return
		}
		out := []mac{}
		for _, m := range macs {
			if m.OwnerUserID != owner.String() {
				continue
			}
			why, err := deps.Dispatcher.NoOrderFor(r.Context(), m)
			if err != nil {
				a := fault.New(r, err, fault.TryAgain)
				svcauth.Error(w, a.Status, a.Code, a.Message)
				return
			}
			order, _ := m.Off()
			out = append(out, mac{m.ProviderID, cmp.Or(m.CannotBuild, why), m.CannotFetch, m.Renews || order > 0, m.Hears()})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"macs": out})
	}
}
