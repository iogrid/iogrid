package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// mostModels is far above what a computer can say: the list of models is in iogridd.
const mostModels = 40

// aVersion of iogridd, like 0.1.10 or 0.1.10-trial.2.
var aVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,39}$`)

// aModel is a name as our lists of models have them.
var aModel = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

// Listeners reads a list of models that write speech down: names with commas between.
func Listeners(list string) ([]string, error) {
	names := strings.Split(list, ",")
	for i, name := range names {
		if !aModel.MatchString(name) || slices.Contains(names[:i], name) || i >= mostModels {
			return nil, fmt.Errorf("%q is no list of models: names with commas between, each once", list)
		}
	}
	return names, nil
}

// askListeners tells a computer which models that write speech down it shall have, the first one first:
//
//	GET /api/v1/providers/{id}/ai -> {"listeners": ["cohere-transcribe-2.0"]}
//
// Without a list it decides itself. An operator sets it with "providers-svc ai listen".
func askListeners(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		models, err := st.AIListeners(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			answerOwner(w, r, err)
			return
		}
		answerJSON(w, map[string][]string{"listeners": append([]string{}, models...)})
	}
}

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
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil || !aVersion.MatchString(in.Version) ||
			len(in.Models) > mostModels || len(in.Missing) > mostModels || len(in.Measured) > mostModels {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `a "version" is needed, and at most 40 models`)
			return
		}
		// PostgreSQL has no place for a zero byte.
		clean := func(s string, most int) string { return short(strings.ReplaceAll(s, "\x00", ""), most) }
		in.Chip, in.MacOS = clean(in.Chip, 100), clean(in.MacOS, 40)
		for _, words := range [][]string{in.Models, in.Missing} {
			for i, s := range words {
				words[i] = clean(s, 300)
			}
		}
		for i := range in.Measured {
			m := &in.Measured[i]
			m.Model, m.Why = clean(m.Model, 100), clean(m.Why, 300)
		}
		if err := st.AISays(r.Context(), chi.URLParam(r, "id"), in); err != nil {
			answerOwner(w, r, err)
			return
		}
		answerJSON(w, map[string]string{"status": "ok"})
	}
}
