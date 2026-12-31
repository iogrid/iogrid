package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// BuildTrust reads (GET) or changes (PUT) whether a Mac is trusted, which means that
// it may get iOS builds with private code or secrets:
//
//	GET /api/v1/admin/providers/{id}/build-trust
//	PUT /api/v1/admin/providers/{id}/build-trust {"trusted": true, "reason": "...", "looked_at": "..."}
//	-> 200 {"trusted", "owner_user_id", "trusted_at", "trusted_by"}
//
// looked_at is the time of the owner's question, or the set_up_at of the answer to GET. A yes for a machine that was
// set up again needs it (409 "set_up_again"), so that it never falls on a program that nobody has looked at.
//
// providers-svc writes the change with its reason and the administrator to the
// provider's audit log, which the owner of the Mac can read.
func (a *API) BuildTrust(w http.ResponseWriter, r *http.Request) {
	if !mustAdmin(w, r) {
		return
	}
	id, ok := parseUUIDParam(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	var body io.Reader
	if r.Method == http.MethodPut {
		var in struct {
			Trusted  *bool  `json:"trusted"`
			Reason   string `json:"reason"`
			LookedAt string `json:"looked_at"`
		}
		if err := decodeJSON(r, &in); err != nil {
			writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
			return
		}
		if in.Trusted == nil || strings.TrimSpace(in.Reason) == "" {
			writeError(w, http.StatusBadRequest, "bad_request", `"trusted" (true or false) and "reason" are needed`)
			return
		}
		admin, _ := auth.FromContext(r.Context())
		out := map[string]any{"trusted": *in.Trusted, "reason": in.Reason, "by": admin.UserID().String()}
		if in.LookedAt != "" {
			out["looked_at"] = in.LookedAt
		}
		raw, _ := json.Marshal(out)
		body = bytes.NewReader(raw)
	}

	fwd := a.Clients.ProvidersRaw
	if fwd.BaseURL == "" || fwd.ServiceToken == "" || fwd.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "providers_svc_unavailable", "providers-svc is not configured")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method,
		strings.TrimRight(fwd.BaseURL, "/")+"/internal/v1/providers/"+id.String()+"/build-trust", body)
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
