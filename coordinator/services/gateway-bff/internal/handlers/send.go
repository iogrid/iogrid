package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// Sends handles GET /api/v1/customer/billing/sends?workspace_id=<id>: what whoever asks can send
// from the balance to his own wallet, and what became of the last one. Only the owner sends: an
// admin is told so, any other member sees what somebody sees where nothing can be sent.
func (a *API) Sends(w http.ResponseWriter, r *http.Request) {
	ws, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	role, ok := a.workspaceRole(w, r, ws)
	if !ok {
		return
	}
	if !maySend(role) {
		no := map[string]any{"offered": false}
		if mayBuy(role) {
			no["owner_only"] = true
		}
		writeJSON(w, http.StatusOK, no)
		return
	}
	who, _ := auth.FromContext(r.Context())
	a.askLedger(w, r, http.MethodGet, "/v1/credit/accounts/"+ws.String()+"/sends?by="+who.UserID().String(), nil, nil)
}

// SendToWallet handles POST /api/v1/customer/billing/sends {"id", "workspace_id", "amount",
// "wallet"}. The page makes the id, so the same press of the button is one transfer however often
// it arrives. wallet is the number of the wallet that the page has shown. Where it goes nobody
// can say in the call: it is the wallet of the login that asks.
func (a *API) SendToWallet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID          uuid.UUID `json:"id"`
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Amount      int64     `json:"amount,string"`
		Wallet      int64     `json:"wallet"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "id, workspace_id, amount and wallet are needed")
		return
	}
	role, ok := a.workspaceRole(w, r, in.WorkspaceID)
	if !ok {
		return
	}
	if !maySend(role) {
		writeError(w, http.StatusForbidden, "owner_only", "only the owner of the workspace sends its tokens to a wallet")
		return
	}
	who, _ := auth.FromContext(r.Context())
	body, err := json.Marshal(map[string]any{
		"id": in.ID, "workspace_id": in.WorkspaceID, "by": who.UserID().String(), "wallet": in.Wallet,
		"amount": strconv.FormatInt(in.Amount, 10),
	})
	if err != nil {
		writeFault(w, r, err)
		return
	}
	a.askLedger(w, r, http.MethodPost, "/v1/credit/sends", nil, bytes.NewReader(body))
}
