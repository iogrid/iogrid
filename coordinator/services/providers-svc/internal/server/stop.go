package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// longestReason is one sentence or two for the owner, in characters.
const longestReason = 300

// LikeStopped is a stopped computer that a newer one of the same owner may be. The stop lies on the key, and who deletes
// all that ioGrid has on a computer comes back with another one. Only the administrators read it: two computers of one
// home have one address too, so it is a hint and stops nothing.
type LikeStopped struct {
	ProviderID  string    `json:"provider_id"`
	Name        string    `json:"name"`
	StoppedAt   time.Time `json:"stopped_at"`
	StoppedWhy  string    `json:"stopped_why"`
	SameName    bool      `json:"same_name"`
	SameAddress bool      `json:"same_address"`
}

// likeStopped finds the one that was stopped last, or nil.
func likeStopped(p store.Program, stopped []store.Program) *LikeStopped {
	var out *LikeStopped
	for _, s := range stopped {
		if !p.HeldAt.IsZero() || s.OwnerUserID != p.OwnerUserID || !p.AddedAt.After(s.HeldAt) || out != nil && !s.HeldAt.After(out.StoppedAt) {
			continue
		}
		name, address := bareName(p.Name), home(p.Address)
		sameName, sameAddress := name != "" && name == bareName(s.Name), address.IsValid() && address == home(s.Address)
		if sameName || sameAddress {
			out = &LikeStopped{ProviderID: s.ProviderID, Name: s.Name, StoppedAt: s.HeldAt, StoppedWhy: s.HeldWhy, SameName: sameName, SameAddress: sameAddress}
		}
	}
	return out
}

// numbered is what a pairing puts behind a name that its owner has already.
var numbered = regexp.MustCompile(` \(\d+\)$`)

func bareName(s string) string { return strings.ToLower(numbered.ReplaceAllString(s, "")) }

// home is the address of a home: of an IPv6 address the first half, for the rest is one computer's and changes.
func home(address string) netip.Prefix {
	a, err := netip.ParseAddr(address)
	if err != nil {
		return netip.Prefix{}
	}
	a = a.Unmap()
	p, _ := a.Prefix(min(a.BitLen(), 64))
	return p
}

// stopProvider lets a computer get nothing new, or lets it work again. gateway-bff calls it for an
// administrator:
//
//	PUT /internal/v1/providers/{id}/stop {"stopped": true, "by": "<user id>", "reason": "..."}
//	-> 200 {"stopped": true, "before": false}
//
// The owner reads the reason. What becomes of what runs there: see store.Provider.Held.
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
