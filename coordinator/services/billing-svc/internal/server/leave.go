package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// MountLeaving attaches what gateway-bff asks when somebody deletes the account:
//
//	POST /v1/accounts/open  {"user_id", "workspace_ids"}  200 what stands in the way, and what would be lost
//	POST /v1/accounts/close {"user_id", "workspace_ids"}  204 no key, no payout, no name of theirs is left
//
// and when somebody asks what we keep about them: package kept.
//
// Whether the person asked for it, gateway-bff and identity-svc have checked. What was paid and
// earned stays, with ids.
func MountLeaving(r chi.Router, s *store.Store, d *CreditDeps, callers *workload.Receiver) {
	if d == nil {
		return
	}
	door := func(do func(w http.ResponseWriter, r *http.Request, user uuid.UUID, workspaces []uuid.UUID) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				UserID       uuid.UUID   `json:"user_id"`
				WorkspaceIDs []uuid.UUID `json:"workspace_ids"`
			}
			if !read(w, r, &in) {
				return
			}
			if in.UserID == uuid.Nil {
				badRequest(w, "user_id is needed")
				return
			}
			if err := do(w, r, in.UserID, append([]uuid.UUID{}, in.WorkspaceIDs...)); err != nil {
				a := fault.New(r, err, fault.TryAgain)
				svcauth.Error(w, a.Status, a.Code, a.Message)
			}
		}
	}
	bff := r.With(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !svcauth.Allowed(r, d.ServiceToken) {
				svcauth.Refuse(w, d.ServiceToken)
				return
			}
			next.ServeHTTP(w, r)
		})
	}, callers.From(workload.GatewayBFF))
	bff.Post(kept.Path, s.Kept())
	bff.Post("/v1/accounts/open", door(func(w http.ResponseWriter, r *http.Request, user uuid.UUID, workspaces []uuid.UUID) error {
		o, err := d.Ledger.OpenOf(r.Context(), user, workspaces)
		if err != nil {
			return err
		}
		runs, err := s.SubscriptionRuns(r.Context(), workspaces)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, struct {
			Orders       int   `json:"orders"`
			TopUps       int   `json:"topups"`
			Payouts      int   `json:"payouts"`
			Calls        int   `json:"calls"`
			Subscription bool  `json:"subscription"`
			Balance      int64 `json:"balance,string"`
			Earned       int64 `json:"earned,string"`
		}{o.Orders, o.TopUps, o.Payouts, o.Calls, runs, o.Balance, o.Earned})
		return nil
	}))
	bff.Post("/v1/accounts/close", door(func(w http.ResponseWriter, r *http.Request, user uuid.UUID, workspaces []uuid.UUID) error {
		if err := s.CloseAccount(r.Context(), user, workspaces); err != nil {
			return err
		}
		if err := d.Ledger.CloseOwner(r.Context(), user); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
}
