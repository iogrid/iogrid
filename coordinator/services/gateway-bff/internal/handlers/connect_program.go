package handlers

import (
	"net/http"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// A program on somebody's own computer asks for a key of a workspace, and the person answers on our page
// (ADR 0023). build-gateway has the questions and hands out the key, to the program and never to this service.
//
//	POST /api/v1/customer/connect/look  {"code": "WDJB-MJHT"}
//	  -> {"name": "...", "scope": "programs", "code": "WDJB-MJHT", "until": "...", "grid_a_day": "500"}
//	POST /api/v1/customer/connect       {"code": "WDJB-MJHT", "yes": true, "workspace_id": "..."}
//	  -> 204
//
// 404 code_unknown: nobody waits with this code, or somebody has answered. 409 programs_off: no programs are taken from
// this workspace. The code stands in the body: an address is written down in more places.

// LookAtProgram shows what a program wants. Everybody who is signed in may see it who has its code.
func (a *API) LookAtProgram(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	var ask struct {
		Name  string    `json:"name"`
		Scope string    `json:"scope"`
		Code  string    `json:"code"`
		Until time.Time `json:"until"`
		// What the programs of a workspace may cost in a day. Only with the scope programs.
		GridADay string `json:"grid_a_day,omitempty"`
	}
	if err := tell(r.Context(), "build-gateway", a.Clients.BuildsRaw, http.MethodPost, "/internal/v1/device/look", in, &ask); err != nil {
		writeTold(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ask)
}

// AnswerProgram says yes or no. With a yes the workspace pays for what the program does, so only an owner or admin
// of it says that.
func (a *API) AnswerProgram(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	var in struct {
		Code        string `json:"code"`
		Yes         *bool  `json:"yes"`
		WorkspaceID string `json:"workspace_id"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if in.Yes == nil {
		writeError(w, http.StatusBadRequest, "bad_request", `"yes" must be true or false`)
		return
	}
	said := map[string]any{"code": in.Code, "yes": *in.Yes}
	if *in.Yes {
		workspace, ok := parseUUIDParam(w, in.WorkspaceID, "workspace_id")
		if !ok || !a.mayChange(w, r, workspace) {
			return
		}
		said["workspace_id"], said["user_id"] = workspace.String(), claims.UserID().String()
	}
	if err := tell(r.Context(), "build-gateway", a.Clients.BuildsRaw, http.MethodPost, "/internal/v1/device/answer", said, nil); err != nil {
		writeTold(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
