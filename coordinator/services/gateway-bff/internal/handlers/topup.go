package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// PingEvent handles POST /api/v1/webhooks/ping, the address for the messages of Ping, the
// payment service. Ping has no login here, so the path is public. billing-svc checks the
// signature on exactly these bytes, and then asks Ping itself.
func (a *API) PingEvent(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeFailure(w, r, server.BodyStatus(err), "bad_request", err)
		return
	}
	header := http.Header{}
	for _, name := range []string{"webhook-id", "webhook-timestamp", "webhook-signature"} {
		header[http.CanonicalHeaderKey(name)] = r.Header.Values(name)
	}
	a.askLedger(w, r, http.MethodPost, "/v1/credit/ping/events", header, bytes.NewReader(body))
}

// Payment handles GET /api/v1/payments/{id}?workspace_id=<id>: what became of one order, for the
// buyer whom Ping has sent back to a device where nobody is signed in. The path is public: the two
// ids stand in the address he comes back to, and nobody can guess them. billing-svc answers with
// the state and the number of tokens alone, and does not know the one id without the other.
func (a *API) Payment(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	ws, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	a.askLedger(w, r, http.MethodGet, "/v1/credit/accounts/"+ws.String()+"/topups/"+id.String(), nil, nil)
}

// Balance handles GET /api/v1/customer/billing/balance?workspace_id=<id>, for every member. To
// which wallet something was sent only an owner or admin sees.
func (a *API) Balance(w http.ResponseWriter, r *http.Request) {
	ws, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	role, ok := a.workspaceRole(w, r, ws)
	if !ok {
		return
	}
	path := "/v1/credit/accounts/" + ws.String() + "/balance"
	if mayBuy(role) {
		path += "?wallets=true"
	}
	a.askLedger(w, r, http.MethodGet, path, nil, nil)
}

// TopUps handles GET /api/v1/customer/billing/topups?workspace_id=<id>: whether tokens can be
// bought here, and what became of the last top-ups. &returned=<top-up> is the one whose buyer
// has just come back from Ping: billing-svc asks about it first, if it is one of the workspace.
// A member who may not buy sees what somebody sees whom nothing is sold. To whoever shares their
// internet the price of a month of the VPN may be 0.
func (a *API) TopUps(w http.ResponseWriter, r *http.Request) {
	ws, ok := parseUUIDParam(w, r.URL.Query().Get("workspace_id"), "workspace_id")
	if !ok {
		return
	}
	role, ok := a.workspaceRole(w, r, ws)
	if !ok {
		return
	}
	if !mayBuy(role) {
		writeJSON(w, http.StatusOK, map[string]any{"sells": false, "broken": false, "topups": []any{}})
		return
	}
	ask := url.Values{}
	if back := r.URL.Query().Get("returned"); back != "" {
		id, ok := parseUUIDParam(w, back, "returned")
		if !ok {
			return
		}
		ask.Set("returned", id.String())
	}
	buyer, _ := auth.FromContext(r.Context())
	if who := buyer.UserID().String(); a.monthForNothing(r.Context(), who) {
		ask.Set("shares", who)
	}
	path := "/v1/credit/accounts/" + ws.String() + "/topups"
	if len(ask) > 0 {
		path += "?" + ask.Encode()
	}
	a.askLedger(w, r, http.MethodGet, path, nil, nil)
}

// BuyTopUp handles POST /api/v1/customer/billing/topups {"id", "workspace_id", "units"}. The
// page makes the id, so the same press of the button is one payment however often it arrives.
func (a *API) BuyTopUp(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID          uuid.UUID `json:"id"`
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Units       int       `json:"units"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "id, workspace_id and units are needed")
		return
	}
	role, ok := a.workspaceRole(w, r, in.WorkspaceID)
	if !ok {
		return
	}
	if !mayBuy(role) {
		writeError(w, http.StatusForbidden, "owner_or_admin_only", "only an owner or admin of the workspace buys tokens")
		return
	}
	buyer, _ := auth.FromContext(r.Context())
	body, err := json.Marshal(map[string]any{
		"id": in.ID, "workspace_id": in.WorkspaceID, "units": in.Units, "by": buyer.UserID().String(),
	})
	if err != nil {
		writeFault(w, r, err)
		return
	}
	a.askLedger(w, r, http.MethodPost, "/v1/credit/topups", nil, bytes.NewReader(body))
}

// CancelTopUp handles POST /api/v1/customer/billing/topups/{id}/cancel {"workspace_id"}: the
// buyer gives up an order that nobody has paid. Whoever may buy may also give up.
func (a *API) CancelTopUp(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "workspace_id is needed")
		return
	}
	role, ok := a.workspaceRole(w, r, in.WorkspaceID)
	if !ok {
		return
	}
	if !mayBuy(role) {
		writeError(w, http.StatusForbidden, "owner_or_admin_only", "only an owner or admin of the workspace cancels an order")
		return
	}
	body, err := json.Marshal(in)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	a.askLedger(w, r, http.MethodPost, "/v1/credit/topups/"+id.String()+"/cancel", nil, bytes.NewReader(body))
}

// BuyVPNMonth handles POST /api/v1/customer/billing/vpn-months {"workspace_id", "paid", "most"}. paid is a
// fingerprint of a secret that the app has made: the same one again is the same month. The app shows the secret to
// vpn-svc, and nobody can tell from what passes here whose VPN it is (ADR 0004, section 10).
func (a *API) BuyVPNMonth(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Paid        string    `json:"paid"`
		Most        int64     `json:"most,string"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "workspace_id, paid and most are needed")
		return
	}
	role, ok := a.workspaceRole(w, r, in.WorkspaceID)
	if !ok {
		return
	}
	if !mayBuy(role) {
		writeError(w, http.StatusForbidden, "owner_or_admin_only", "only an owner or admin of the workspace pays from its balance")
		return
	}
	buyer, _ := auth.FromContext(r.Context())
	who := buyer.UserID().String()
	order := map[string]any{"workspace_id": in.WorkspaceID, "paid": in.Paid, "most": strconv.FormatInt(in.Most, 10), "by": who}
	if a.monthForNothing(r.Context(), who) {
		order["shares"] = true
	}
	body, err := json.Marshal(order)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	a.askLedger(w, r, http.MethodPost, "/v1/credit/vpn-months", nil, bytes.NewReader(body))
}

// VPNMonthPaid handles POST /api/v1/customer/billing/vpn-months/paid {"workspace_id", "paid"}: whether a month is paid
// with this fingerprint. The website makes a month longer with the first one that is not. A POST, so that no
// fingerprint stands in an address.
func (a *API) VPNMonthPaid(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Paid        string    `json:"paid"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "workspace_id and paid are needed")
		return
	}
	role, ok := a.workspaceRole(w, r, in.WorkspaceID)
	if !ok {
		return
	}
	if !mayBuy(role) {
		writeError(w, http.StatusForbidden, "owner_or_admin_only", "only an owner or admin of the workspace pays from its balance")
		return
	}
	body, err := json.Marshal(map[string]string{"paid": in.Paid})
	if err != nil {
		writeFault(w, r, err)
		return
	}
	a.askLedger(w, r, http.MethodPost, "/v1/credit/vpn-months/paid", nil, bytes.NewReader(body))
}

func mayBuy(role identityv1.Role) bool {
	return role == identityv1.Role_ROLE_OWNER || role == identityv1.Role_ROLE_ADMIN
}

// maySend is true for who may take tokens out of a workspace. What its owner has earned is in its
// balance, so an admin, who sends to a wallet of his own, may not.
func maySend(role identityv1.Role) bool {
	return role == identityv1.Role_ROLE_OWNER
}
