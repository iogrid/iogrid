package handlers

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// FindPerson tells an operator who is behind an address, exactly this one. It stands in the body,
// and in no path and no log.
//
//	POST /api/v1/admin/people/find {"mail":"…"}
//	200 {"user":"…", "workspace":"…", "invited":true, "since":"…"}, each only where it is so, {} for
//	an address that is not known here; 400 this is not one address
func (a *API) FindPerson(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	var in struct {
		Mail string `json:"mail"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	admin, _ := auth.FromContext(r.Context())
	a.toIdentity(w, r, http.MethodPost, "/internal/v1/people/find", &wish{Mail: in.Mail, By: admin.UserID().String()})
}

// History shows an operator the balance of a workspace with its lines, as its members read them:
// without the wallets, which are one person's own. It is the history of somebody else, so who has
// opened it, whose and when stands in the log, and nothing of what he has read.
//
//	GET /api/v1/admin/credit/accounts/{id}/balance
func (a *API) History(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	workspace, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	admin, _ := auth.FromContext(r.Context())
	a.Logger.InfoContext(r.Context(), "an operator opens the history of a balance",
		slog.String("by", admin.UserID().String()), slog.String("workspace_id", workspace.String()))
	a.askLedger(w, r, http.MethodGet, "/v1/credit/accounts/"+workspace.String()+"/balance", nil, nil)
}
