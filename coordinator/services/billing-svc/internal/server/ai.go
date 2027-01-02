package server

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// mountAI attaches what the door for AI asks: before a call, whether there is credit for the most that it
// can cost, and after it, to charge what it has used. The id of a call has the form of that of a build.
func (d *CreditDeps) mountAI(r chi.Router) {
	r.Post("/v1/credit/ai/{buildID}", d.beginAI)
	r.Post("/v1/credit/ai/{buildID}/end", d.endAI)
}

// beginAI holds the units: 200, also when it is repeated. "free" says that nothing was held and nothing is
// to be ended, because it is the caller's own computer. Beside them leave_units have to be free, which are not held. A
// call that nobody ends is given up after hold_minutes, for nothing.
func (d *CreditDeps) beginAI(w http.ResponseWriter, r *http.Request) {
	id, ok := buildID(w, r)
	var in struct {
		WorkspaceID uuid.UUID  `json:"workspace_id"`
		APIKey      string     `json:"api_key"`
		RunID       string     `json:"run_id"`
		ProviderID  uuid.UUID  `json:"provider_id"`
		OwnerID     uuid.UUID  `json:"owner_user_id"`
		OrderedBy   *uuid.UUID `json:"ordered_by"` // left out when nobody knows whose key it is
		Units       int        `json:"units"`
		LeaveUnits  int        `json:"leave_units"`  // left out: none
		HoldMinutes int        `json:"hold_minutes"` // left out: 30
	}
	if !ok || !read(w, r, &in) {
		return
	}
	if in.WorkspaceID == uuid.Nil || in.ProviderID == uuid.Nil || in.OwnerID == uuid.Nil || in.OrderedBy != nil && *in.OrderedBy == uuid.Nil ||
		!plain(longestName, in.APIKey) || !buildIDForm.MatchString(in.RunID) || in.Units < 1 || in.Units > ledger.MaxAIUnits {
		badRequest(w, "workspace_id, api_key, run_id, provider_id, owner_user_id and units (1 to 32767) are needed"+plainly)
		return
	}
	after := time.Duration(in.HoldMinutes) * time.Minute
	if in.LeaveUnits < 0 || in.LeaveUnits > ledger.MaxAIUnits || in.HoldMinutes != 0 && (after < ledger.LeastAILost || after > ledger.MostAILost) {
		badRequest(w, "leave_units are 0 to 32767, and hold_minutes 30 to 360")
		return
	}
	free, err := d.Ledger.BeginAI(r.Context(), ledger.AICall{
		ID: id, Workspace: in.WorkspaceID, APIKey: in.APIKey, Run: in.RunID, Provider: in.ProviderID, Owner: in.OwnerID,
		OrderedBy: in.OrderedBy, Units: in.Units, Leave: in.LeaveUnits, LostAfter: after,
	})
	d.answer(w, r, map[string]bool{"free": free}, err)
}

// endAI charges what the call has used, 0 when it brought nothing: 200, also when it is repeated.
func (d *CreditDeps) endAI(w http.ResponseWriter, r *http.Request) {
	id, ok := buildID(w, r)
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Units       *int      `json:"units"`
	}
	if !ok || !read(w, r, &in) {
		return
	}
	if in.WorkspaceID == uuid.Nil || in.Units == nil || *in.Units < 0 {
		badRequest(w, "workspace_id and units (from 0) are needed")
		return
	}
	charged, err := d.Ledger.EndAI(r.Context(), id, in.WorkspaceID, *in.Units)
	d.answer(w, r, struct {
		Charged int64 `json:"charged,string"`
	}{charged}, err)
}
