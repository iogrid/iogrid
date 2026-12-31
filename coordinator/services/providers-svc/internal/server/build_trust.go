package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// buildTrust is the answer of both calls. billing-svc reads Earns and EarnedUntil, build-gateway TrustedAt and
// TrustedBefore, and workloads-svc the fields before Earns.
type buildTrust struct {
	Trusted     bool   `json:"trusted"`
	OwnerUserID string `json:"owner_user_id"`
	Removed     bool   `json:"removed,omitempty"` // by its owner
	// MustHave is a version that the machine needs before it gets orders, and Cut: it also loses
	// those that it has (docs/adr/0012).
	MustHave string `json:"must_have,omitempty"`
	Cut      bool   `json:"cut,omitempty"`
	Paused   bool   `json:"paused,omitempty"` // by its owner on the website
	Held     bool   `json:"held,omitempty"`   // by an administrator, store.Provider.Held
	// SetUpAt: since then another program is there than before. What the one before had to do, nobody does.
	SetUpAt *time.Time `json:"set_up_at,omitempty"`
	Country string     `json:"country,omitempty"` // of its address, two capital letters
	Earns   bool       `json:"earns"`             // store.Store.Earns
	// EarnedUntil is there when Earns is false and yet all that was earned until then is good to be paid: the program
	// that earned it was in order when it ended.
	EarnedUntil *time.Time `json:"earned_until,omitempty"`
	// Programs: its owner has said yes to the terms that name programs and AI. Without it none goes there.
	Programs  bool       `json:"programs"`
	TrustedAt *time.Time `json:"trusted_at,omitempty"`
	TrustedBy string     `json:"trusted_by,omitempty"`
	// TrustedBefore are the times in which it was trusted before it was set up again. A build that was begun and
	// finished in one of them stays one of a trusted Mac. It says nothing about what the machine may get now.
	TrustedBefore []store.Period `json:"trusted_before,omitempty"`
}

// getBuildTrust tells whether a Mac may get builds with private code or secrets.
func getBuildTrust(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := st.GetProvider(r.Context(), chi.URLParam(r, "id"))
		var must string
		var cut bool
		if err == nil {
			must, cut, err = mustHave(r.Context(), st, p.ID)
		}
		answerBuildTrust(w, r, st, p, must, cut, err)
	}
}

// putBuildTrust changes that. gateway-bff calls it for an administrator:
//
//	{"trusted": true, "by": "<user id>", "reason": "...", "looked_at": "<set_up_at, or the time of the question>"}
//
// looked_at says which program somebody has looked at. A yes for a machine that was set up again needs it.
func putBuildTrust(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Trusted  *bool     `json:"trusted"`
			By       string    `json:"by"`
			Reason   string    `json:"reason"`
			LookedAt time.Time `json:"looked_at"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		in.Reason = strings.TrimSpace(in.Reason)
		if _, idErr := uuid.Parse(in.By); err != nil || idErr != nil || in.Trusted == nil || in.Reason == "" || len(in.Reason) > 1000 {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"trusted" (true or false), "by" and a "reason" of up to 1000 bytes are needed, and "looked_at" is a time`)
			return
		}
		p, err := st.SetBuildTrust(r.Context(), chi.URLParam(r, "id"), *in.Trusted, in.By, in.Reason, in.LookedAt)
		answerBuildTrust(w, r, st, p, "", false, err)
	}
}

func answerBuildTrust(w http.ResponseWriter, r *http.Request, st store.Store, p *store.Provider, must string, cut bool, err error) {
	var earns bool
	var terms store.OwnerTerms
	if err == nil {
		earns, err = st.Earns(r.Context(), p)
	}
	if err == nil {
		terms, err = st.OwnerTerms(r.Context(), p.OwnerUserID)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		svcauth.Error(w, http.StatusNotFound, "not_found", "no such provider")
	case errors.Is(err, store.ErrNotTrustable):
		svcauth.Error(w, http.StatusConflict, "failed_precondition", "the provider is suspended, deactivated, removed by its owner or not paired")
	case errors.Is(err, store.ErrLookAgain):
		svcauth.Error(w, http.StatusConflict, "set_up_again", "the machine was set up again since somebody looked at it, and another program is there now: look at it once more")
	case errors.Is(err, store.ErrPairedAway):
		svcauth.Error(w, http.StatusConflict, "failed_precondition", "the machine was added to another account since; the mark belongs to its entry there")
	case err != nil:
		a := fault.New(r, err, fault.TryAgain)
		svcauth.Error(w, a.Status, a.Code, a.Message)
	default:
		out := buildTrust{Trusted: p.Trusted(), OwnerUserID: p.OwnerUserID, Removed: p.Removed(), MustHave: must, Cut: cut, Paused: p.Paused(), Held: p.Held(), Country: p.NetworkInfo.CountryCode, Earns: earns, Programs: terms.ForPrograms()}
		if !p.SetUpAt.IsZero() {
			out.SetUpAt = &p.SetUpAt
		}
		if until := p.EarnedUntil(); !earns && !until.IsZero() {
			out.EarnedUntil = &until
		}
		out.TrustedBefore = p.TrustedBefore()
		if out.Trusted {
			out.TrustedAt, out.TrustedBy = &p.BuildTrust.At, p.BuildTrust.By
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}
