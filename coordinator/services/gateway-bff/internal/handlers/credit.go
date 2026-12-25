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
)

// ledgerCall is all that an operator may send to the ledger. billing-svc refuses
// what does not belong to the route.
type ledgerCall struct {
	ID          string `json:"id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Amount      string `json:"amount,omitempty"`
	Frozen      *bool  `json:"frozen,omitempty"`
	Stopped     *bool  `json:"stopped,omitempty"`
	Reason      string `json:"reason,omitempty"`
	By          string `json:"by,omitempty"`
}

// The id of a build, a workspace, an alarm or an owner.
var ledgerID = regexp.MustCompile(`^[0-9a-f-]{1,36}$`)

// Ledger passes a call of an operator on to a path of billing-svc and its answer
// back. Who he is comes from his login; a caller who says it himself is refused.
//
//	GET  /api/v1/admin/credit                       balances and open holds
//	POST /api/v1/admin/credit/grants                {"id", "workspace_id", "amount", "reason"}
//	POST /api/v1/admin/credit/holds/{id}/refund     {"reason"}
//	POST /api/v1/admin/credit/accounts/{id}/freeze  {"frozen", "reason"}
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

// toLedger sends a call to a path of billing-svc and its answer back.
func (a *API) toLedger(w http.ResponseWriter, r *http.Request, path string, body io.Reader) {
	if a.Clients == nil || a.Clients.BillingRaw.BaseURL == "" || a.Clients.BillingRaw.ServiceToken == "" || a.Clients.BillingRaw.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "billing_unavailable", "billing-svc is not configured")
		return
	}
	fwd := a.Clients.BillingRaw
	if q := r.URL.Query().Encode(); q != "" {
		path += "?" + q
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, strings.TrimRight(fwd.BaseURL, "/")+path, body)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+fwd.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := fwd.HTTPClient.Do(req)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
