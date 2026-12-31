package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// longestReason is one sentence or two for the owner, in characters.
const longestReason = 300

// stopProvider lets a computer get nothing new, or lets it work again. gateway-bff calls it for an
// administrator:
//
//	PUT /internal/v1/providers/{id}/stop {"stopped": true, "by": "<user id>", "reason": "..."}
//	-> 200 {"stopped": true, "before": false}
//
// The owner reads the reason. What runs there goes to its end; see store.Provider.Held.
func stopProvider(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Stopped *bool  `json:"stopped"`
			By      string `json:"by"`
			Reason  string `json:"reason"`
		}
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in)
		by, idErr := uuid.Parse(in.By)
		in.Reason = strings.Join(strings.Fields(in.Reason), " ")
		if err != nil || idErr != nil || in.Stopped == nil || in.Reason == "" || utf8.RuneCountInString(in.Reason) > longestReason {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"stopped" (true or false), "by" and a "reason" of up to 300 characters are needed`)
			return
		}
		was, err := st.Hold(r.Context(), chi.URLParam(r, "id"), *in.Stopped, by.String(), in.Reason)
		switch {
		case errors.Is(err, store.ErrNotFound):
			svcauth.Error(w, http.StatusNotFound, "not_found", "no such computer")
		case errors.Is(err, store.ErrNotTrustable):
			svcauth.Error(w, http.StatusConflict, "failed_precondition", "this computer was never connected, so there is nothing to stop")
		case err != nil:
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
		default:
			answerJSON(w, map[string]bool{"stopped": *in.Stopped, "before": was})
		}
	}
}
