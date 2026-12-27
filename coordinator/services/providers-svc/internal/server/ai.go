package server

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// mostModels is far above what a computer can say: the list of models is in iogridd.
const mostModels = 40

// tellAI keeps what a computer says about its graphics chip and about our own programs for AI on it
// (docs/adr/0019):
//
//	POST /api/v1/providers/{id}/ai with a store.AIReport -> {"status": "ok"}
//
// Operators read it with "providers-svc ai".
//
// It is for us, and no order hangs on it: which models a computer takes stands in its polls. A field that this
// version does not know is left out.
func tellAI(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in store.AIReport
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil || in.Version == "" || len(in.Version) > 40 ||
			len(in.Models) > mostModels || len(in.Missing) > mostModels || len(in.Measured) > mostModels {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `a "version" is needed, and at most 40 models`)
			return
		}
		in.Chip, in.MacOS = short(in.Chip, 100), short(in.MacOS, 40)
		for _, words := range [][]string{in.Models, in.Missing} {
			for i, s := range words {
				words[i] = short(s, 300)
			}
		}
		for i := range in.Measured {
			m := &in.Measured[i]
			m.Model, m.Why = short(m.Model, 100), short(m.Why, 300)
		}
		if err := st.AISays(r.Context(), chi.URLParam(r, "id"), in); err != nil {
			answerOwner(w, r, err)
			return
		}
		answerJSON(w, map[string]string{"status": "ok"})
	}
}
