package handlers

import (
	"encoding/json"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
)

// The links with which a workspace shows an app to others (ADR 0006), for a person who is signed in. Every answer is that of
// build-gateway. The one to POST has the secret of the link, once; it goes into no log here, and no path or query has it.
//
//	GET    /api/v1/customer/links?workspace_id=...
//	POST   /api/v1/customer/links {"workspace_id": "...", "build_id": "...", "artifact": "...", "size": "normal", "max_minutes": 0, "starts": 0, "expires_at": null}
//	DELETE /api/v1/customer/links/{id}?workspace_id=...
//	DELETE /api/v1/customer/links/{id}/visits/{visit}?workspace_id=...

// Links lists them, with what their visitors have cost.
func (a *API) Links(w http.ResponseWriter, r *http.Request) {
	a.ofMembers(w, r, r.URL.Query().Get("workspace_id"), "/links", nil)
}

// Builds handles GET /api/v1/customer/builds?workspace_id=...: what was ordered lately, what became of it and what is still here.
func (a *API) Builds(w http.ResponseWriter, r *http.Request) {
	a.ofMembers(w, r, r.URL.Query().Get("workspace_id"), "/builds", nil)
}

// MakeLink makes one. Who is signed in is its maker, whatever the body says.
func (a *API) MakeLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID string     `json:"workspace_id"`
		BuildID     string     `json:"build_id"`
		Artifact    string     `json:"artifact"`
		Size        string     `json:"size"`
		MaxMinutes  int        `json:"max_minutes"`
		Starts      int        `json:"starts"`
		ExpiresAt   *time.Time `json:"expires_at"`
	}
	if !phoneBody(w, r, &in) {
		return
	}
	about := map[string]any{"build_id": in.BuildID, "artifact": in.Artifact,
		"max_minutes": in.MaxMinutes, "starts": in.Starts, "expires_at": in.ExpiresAt, "user": signedIn(r)}
	if in.Size != "" { // as MakePhone
		about["size"] = in.Size
	}
	body, _ := json.Marshal(about)
	a.ofMembers(w, r, in.WorkspaceID, "/links", body)
}

// EndLink ends a link and the phone that runs on it, or with a visit only that phone.
func (a *API) EndLink(w http.ResponseWriter, r *http.Request) {
	id, visit := chi.URLParam(r, "id"), chi.URLParam(r, "visit")
	if !buildID.MatchString(id) || visit != "" && !buildID.MatchString(visit) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return
	}
	path := "/links/" + id
	if visit != "" {
		path += "/visits/" + visit
	}
	a.ofMembers(w, r, r.URL.Query().Get("workspace_id"), path, nil)
}

// ofMembers passes a call on. Only an owner or admin makes and ends a link, because its visitors spend the tokens of the workspace.
func (a *API) ofMembers(w http.ResponseWriter, r *http.Request, workspaceID, path string, body []byte) {
	a.inWorkspace(w, r, workspaceID, path, body, "only an owner or admin of the workspace shows its apps to others")
}

// inWorkspace passes a call on to build-gateway, for whoever may make it.
func (a *API) inWorkspace(w http.ResponseWriter, r *http.Request, workspaceID, path string, body []byte, notForAll string) {
	if a.memberMay(w, r, workspaceID, notForAll) {
		a.toBuilds(w, r, workspaceID, path, body)
	}
}

// memberMay says whether the call may go on, and else answers it. Every member may look. Only an owner or admin changes
// something: another member reads notForAll. For everybody else the workspace is not there.
func (a *API) memberMay(w http.ResponseWriter, r *http.Request, workspaceID, notForAll string) bool {
	workspace, ok := parseUUIDParam(w, workspaceID, "workspace_id")
	if !ok {
		return false
	}
	role, err := a.roleIn(r, workspace)
	switch {
	case err != nil && connect.CodeOf(err) == connect.CodePermissionDenied:
		writeError(w, http.StatusNotFound, "workspace_not_found", "workspace not found")
	case err != nil:
		refuseWorkspace(w, r, err)
	case r.Method != http.MethodGet && !mayBuy(role):
		writeError(w, http.StatusForbidden, "owner_or_admin_only", notForAll)
	default:
		return true
	}
	return false
}
