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
	Reason      string `json:"reason,omitempty"`
	By          string `json:"by,omitempty"`
}

// The id of a build, a workspace or an alarm.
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
				writeError(w, http.StatusBadRequest, "bad_request", err.Error())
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
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			body = bytes.NewReader(raw)
		}

		fwd := a.Clients.BillingRaw
		if fwd.BaseURL == "" || fwd.ServiceToken == "" || fwd.HTTPClient == nil {
			writeError(w, http.StatusServiceUnavailable, "billing_unavailable", "billing-svc is not configured")
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, strings.TrimRight(fwd.BaseURL, "/")+to, body)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		req.Header.Set("Authorization", "Bearer "+fwd.ServiceToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := fwd.HTTPClient.Do(req)
		if err != nil {
			writeError(w, http.StatusBadGateway, "billing_unavailable", "billing-svc did not answer")
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}
}
