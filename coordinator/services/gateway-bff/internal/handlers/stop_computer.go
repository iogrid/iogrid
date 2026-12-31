package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// StopComputer lets a computer get nothing new for an administrator, or lets it work again. What runs there goes to
// its end, and its owner reads the reason:
//
//	PUT /api/v1/admin/providers/{id}/stop {"stopped": true, "reason": "..."}
//	-> 200 {"stopped": true, "before": false}
func (a *API) StopComputer(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	var in struct {
		Stopped *bool  `json:"stopped"`
		Reason  string `json:"reason"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if in.Stopped == nil || strings.TrimSpace(in.Reason) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", `"stopped" (true or false) and "reason" are needed`)
		return
	}
	if a.Clients == nil || !ready(a.Clients.ProvidersRaw) {
		writeError(w, http.StatusServiceUnavailable, "providers_svc_unavailable", "providers-svc is not configured")
		return
	}
	who, _ := auth.FromContext(r.Context())
	raw, _ := json.Marshal(map[string]any{"stopped": *in.Stopped, "reason": in.Reason, "by": who.UserID().String()})
	passOn(w, r, a.Clients.ProvidersRaw, "providers-svc", http.MethodPut, "/internal/v1/providers/"+id.String()+"/stop", nil, bytes.NewReader(raw))
}
