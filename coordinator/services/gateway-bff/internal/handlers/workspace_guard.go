package handlers

import (
	"net/http"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
)

// requireWorkspaceAccess closes the IDOR shape #688 tracks: the BFF
// historically verified only that the caller was AUTHENTICATED, then
// forwarded the client-supplied workspace_id downstream — any signed-in
// user who obtained another workspace's UUID could act on it.
//
// Enforcement is delegated to identity-svc: WorkspaceService.GetWorkspace
// runs requireMembership (CodePermissionDenied for non-members), and the
// #321 claims-propagation interceptor forwards the caller's identity on
// every outbound RPC, so a single GetWorkspace round-trip IS the
// membership check. Costs one extra in-cluster hop per request — fine
// for Phase 0; add a short TTL cache here if it ever shows in traces.
//
// Returns true when the caller may act on the workspace; otherwise the
// HTTP error has already been written:
//
//	403 workspace_forbidden — authenticated but not a member
//	404 workspace_not_found — workspace does not exist
//	503, 500 — identity-svc did not answer, or could not tell (fail
//	    CLOSED: an authz check that can't run must deny)
func (a *API) requireWorkspaceAccess(w http.ResponseWriter, r *http.Request, wsID uuid.UUID) bool {
	_, ok := a.workspaceRole(w, r, wsID)
	return ok
}

// workspaceRole is requireWorkspaceAccess for a call that not every member may make: it also
// returns the role of the caller.
func (a *API) workspaceRole(w http.ResponseWriter, r *http.Request, wsID uuid.UUID) (identityv1.Role, bool) {
	if a.Workspaces == nil {
		writeError(w, http.StatusServiceUnavailable, "workspace_guard_unavailable", "workspace membership check unavailable")
		return 0, false
	}
	resp, err := a.Workspaces.GetWorkspace(r.Context(), &identityv1.GetWorkspaceRequest{
		Id: &commonv1.UUID{Value: wsID.String()},
	})
	if err == nil {
		return resp.GetCallerRole(), true
	}
	switch connect.CodeOf(err) {
	case connect.CodePermissionDenied:
		writeError(w, http.StatusForbidden, "workspace_forbidden", "you are not a member of this workspace")
	case connect.CodeNotFound:
		writeError(w, http.StatusNotFound, "workspace_not_found", "workspace not found")
	default:
		// Includes Unavailable/timeouts: fail closed — an authz check
		// that can't run must deny, not wave through.
		writeFault(w, r, err)
	}
	return 0, false
}
