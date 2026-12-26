package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// ledgerCall is all that an operator may send to the ledger. billing-svc refuses
// what does not belong to the route.
type ledgerCall struct {
	ID          string `json:"id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Amount      string `json:"amount,omitempty"`
	Frozen      *bool  `json:"frozen,omitempty"`
	Transaction string `json:"transaction,omitempty"`
	Sender      string `json:"sender,omitempty"`
	Looked      bool   `json:"looked,omitempty"`
	SentBack    *bool  `json:"sent_back,omitempty"`
	Transfers   int64  `json:"transfers,omitempty"`
	Stopped     *bool  `json:"stopped,omitempty"`
	Reason      string `json:"reason,omitempty"`
	By          string `json:"by,omitempty"`
}

// The id of a build, a workspace, an alarm or an owner, or the number of a receipt or of an entry of money.
var ledgerID = regexp.MustCompile(`^[0-9a-f-]{1,36}$`)

// Ledger passes a call of an operator on to a path of billing-svc and its answer
// back. Who he is comes from his login; a caller who says it himself is refused.
//
//	GET  /api/v1/admin/credit                       balances and open holds
//	POST /api/v1/admin/credit/grants                {"id", "workspace_id", "amount", "reason"}
//	POST /api/v1/admin/credit/holds/{id}/refund     {"reason"}
//	POST /api/v1/admin/credit/accounts/{id}/freeze  {"frozen", "reason"}
//	GET  /api/v1/admin/credit/money                 money from our wallet that waits for a person
//	POST /api/v1/admin/credit/money                 {"transaction", "sender", "amount", "looked", "reason"}
//	POST /api/v1/admin/credit/money/{id}/book       {"workspace_id", "reason"}
//	POST /api/v1/admin/credit/money/{id}/close      {"sent_back", "reason"}
//	POST /api/v1/admin/credit/takebacks             {"id", "workspace_id", "amount", "reason"}
//	GET  /api/v1/admin/credit/receipts[?after=]     what came through Ping and is no credit, page by page
//	POST /api/v1/admin/credit/receipts/{id}/book    {"workspace_id", "reason"}
//	POST /api/v1/admin/credit/receipts/{id}/close   {"sent_back", "transfers", "reason"}
//	GET  /api/v1/admin/alarms
//	POST /api/v1/admin/alarms/{id}/close            {}
//	GET  /api/v1/admin/earnings/{id}                what the owner of a Mac earned
//	GET  /api/v1/admin/earnings/{id}/builds
//	POST /api/v1/admin/earnings/{id}/stop           {"stopped", "reason"}: his payouts
func (a *API) Ledger(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mustAdmin(w, r) {
			return
		}
		to := path
		if strings.Contains(path, "{id}") {
			id := chi.URLParam(r, "id")
			if !ledgerID.MatchString(id) {
				writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
				return
			}
			to = strings.Replace(path, "{id}", id, 1)
		}
		var body io.Reader
		if r.Method != http.MethodGet {
			var in ledgerCall
			if err := decodeJSON(r, &in); err != nil {
				writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
				return
			}
			if in.By != "" {
				writeError(w, http.StatusBadRequest, "bad_request", `"by" comes from the login`)
				return
			}
			admin, _ := auth.FromContext(r.Context())
			in.By = admin.UserID().String()
			raw, err := json.Marshal(in)
			if err != nil {
				writeFault(w, r, err)
				return
			}
			body = bytes.NewReader(raw)
		}
		a.toLedger(w, r, to, body)
	}
}

// toLedger sends a call with its query to a path of billing-svc and passes its answer back.
func (a *API) toLedger(w http.ResponseWriter, r *http.Request, path string, body io.Reader) {
	if q := r.URL.Query().Encode(); q != "" {
		path += "?" + q
	}
	a.askLedger(w, r, r.Method, path, nil, body)
}

// askLedger asks billing-svc something of its own and passes the answer back.
func (a *API) askLedger(w http.ResponseWriter, r *http.Request, method, path string, header http.Header, body io.Reader) {
	if a.Clients == nil || a.Clients.BillingRaw.BaseURL == "" || a.Clients.BillingRaw.ServiceToken == "" || a.Clients.BillingRaw.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "billing_unavailable", "billing-svc is not configured")
		return
	}
	passOn(w, r, a.Clients.BillingRaw, "billing-svc", method, path, header, body)
}

// passOn asks a service of ours something, with the service token, and passes its answer back.
func passOn(w http.ResponseWriter, r *http.Request, to clients.IdentityRawForwarder, name, method, path string, header http.Header, body io.Reader) {
	req, err := http.NewRequestWithContext(r.Context(), method, strings.TrimRight(to.BaseURL, "/")+path, body)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	for name, values := range header {
		req.Header[name] = values
	}
	req.Header.Set("Authorization", "Bearer "+to.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := to.HTTPClient.Do(req)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 3 { // whoever asks us hears our answer, and is sent nowhere else
		writeError(w, http.StatusBadGateway, "unavailable", name+" gave no answer")
		return
	}
	if resp.StatusCode != http.StatusNoContent {
		w.Header().Set("Content-Type", "application/json")
	}
	if after := resp.Header.Get("Retry-After"); after != "" {
		w.Header().Set("Retry-After", after)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
