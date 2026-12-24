package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

var buildID = regexp.MustCompile(`^[0-9a-f-]{1,36}$`)

// CreateInstallLink makes a link that installs the app of a build on an iPhone (ADR 0005):
//
//	POST /api/v1/customer/builds/{id}/install-links {"workspace_id": "...", "file": "<a result, if there are several>"}
//	-> the answer of build-gateway: 201 with the link, or 202 while the file is being made
//
// The link stands in the body of the answer only, and whoever has it can install the app. So
// it goes into no log here and into no cache.
func (a *API) CreateInstallLink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := chi.URLParam(r, "id")
	if !buildID.MatchString(id) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	var in struct {
		WorkspaceID string `json:"workspace_id"`
		File        string `json:"file"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", `the body must be {"workspace_id": "...", "file": "..."}; "file" may be left out`)
		return
	}
	workspace, ok := parseUUIDParam(w, in.WorkspaceID, "workspace_id")
	if !ok || !a.requireWorkspaceAccess(r.Context(), w, workspace) {
		return
	}
	fwd := a.Clients.BuildsRaw
	if fwd.BaseURL == "" || fwd.ServiceToken == "" || fwd.HTTPClient == nil {
		writeError(w, http.StatusServiceUnavailable, "build_gateway_unavailable", "build-gateway is not configured")
		return
	}
	body, _ := json.Marshal(map[string]string{"file": in.File})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		strings.TrimRight(fwd.BaseURL, "/")+"/internal/v1/workspaces/"+workspace.String()+"/builds/"+id+"/install-links", bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	req.Header.Set("Authorization", "Bearer "+fwd.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := fwd.HTTPClient.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "build_gateway_unreachable", "build-gateway did not answer")
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	if again := resp.Header.Get("Retry-After"); again != "" {
		w.Header().Set("Retry-After", again)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
