package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// The team of a workspace. An owner or admin asks an address in; whoever has that mailbox signs in
// and is in the team, or, with an account already, says yes or no first. Nobody hears whether an
// address has an account, or is invited: "opens" is false in a team whose owner came by a team too, for
// every address alike, and then only people whom ioGrid has invited can sign in. gateway-bff passes
// these on for a person who is signed in:
//
//	GET    /v1/workspaces/{id}/invitations               the open ones and "opens", for owner and admins
//	POST   /v1/workspaces/{id}/invitations {"user_email":"…", "role":"ADMIN|BILLING_ONLY|READ_ONLY"} "opens" too
//	DELETE /v1/workspaces/{id}/invitations/{invitation}  takes one back
//	GET    /v1/invitations                               those to the caller
//	POST   /v1/invitations/{invitation}                  yes, I join
//	DELETE /v1/invitations/{invitation}                  no

// teamLimits keep a closed installation closed: an invitation of a colleague lets somebody sign in.
var teamLimits = store.TeamLimits{People: 20, AMonth: 10}

// mostOwned is how many workspaces one person can own. Who had more before there was a limit keeps them.
const mostOwned = 20

var (
	errAddress = errors.New("this is not one mail address")
	errRole    = errors.New("the role is ADMIN, BILLING_ONLY or READ_ONLY; there is one OWNER")
)

// givenRole is a role that somebody can be given.
func givenRole(r store.Role) (store.Role, error) {
	if r.Rank() < 0 || r == store.RoleOwner {
		return "", errRole
	}
	return r, nil
}

func (h *WorkspaceHandler) askIn(ctx context.Context, inv *store.WorkspaceInvite) error {
	address, err := auth.PlainAddress(inv.InviteeEmail)
	if err != nil {
		return errAddress
	}
	if _, err := givenRole(inv.Role); err != nil {
		return err
	}
	inv.InviteeEmail = address
	return h.Store.AskIn(ctx, inv, teamLimits)
}

// teamAnswers says for each no about a team, or about one workspace more, its codes and words.
var teamAnswers = []struct {
	err     error
	status  int
	code    string
	connect connect.Code
	words   string
}{
	{errAddress, http.StatusBadRequest, "invalid_argument", connect.CodeInvalidArgument, errAddress.Error()},
	{errRole, http.StatusBadRequest, "invalid_argument", connect.CodeInvalidArgument, errRole.Error()},
	{store.ErrNotFound, http.StatusNotFound, "not_found", connect.CodeNotFound, "not here, or not any more"},
	{store.ErrNotMember, http.StatusForbidden, "permission_denied", connect.CodePermissionDenied, "not a member of this workspace"},
	{store.ErrMayNot, http.StatusForbidden, "permission_denied", connect.CodePermissionDenied, "this needs a higher role in the workspace"},
	{store.ErrTaken, http.StatusConflict, "already_exists", connect.CodeAlreadyExists, "already a member of this workspace"},
	{store.ErrOnlyOwner, http.StatusBadRequest, "failed_precondition", connect.CodeFailedPrecondition, "a workspace always has its owner"},
	{store.ErrTeamFull, http.StatusConflict, "team_full", connect.CodeFailedPrecondition, "this team is full"},
	{store.ErrTooManyAsked, http.StatusTooManyRequests, "too_many_asked", connect.CodeResourceExhausted, "too many people were asked in within 30 days"},
	{store.ErrTooManyWorkspaces, http.StatusConflict, "too_many_workspaces", connect.CodeFailedPrecondition,
		fmt.Sprintf("one person can own %d workspaces, so you cannot make another one", mostOwned)},
}

func teamConnect(err error) error {
	for _, a := range teamAnswers {
		if errors.Is(err, a.err) {
			return connect.NewError(a.connect, errors.New(a.words))
		}
	}
	return connect.NewError(connect.CodeInternal, err)
}

func writeTeam(w http.ResponseWriter, r *http.Request, err error) {
	for _, a := range teamAnswers {
		if errors.Is(err, a.err) {
			writeError(w, a.status, a.code, a.words)
			return
		}
	}
	writeFault(w, r, err)
}

// caller names who is signed in, and the ids that the path has; or it has answered.
func caller(w http.ResponseWriter, r *http.Request, params ...string) (user uuid.UUID, ids []uuid.UUID, ok bool) {
	for _, p := range params {
		id, err := uuid.Parse(chi.URLParam(r, p))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_argument", "bad id in the path")
			return uuid.Nil, nil, false
		}
		ids = append(ids, id)
	}
	user, ok = authmw.AuthedUser(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
	}
	return user, ids, ok
}

func (h *WorkspaceHandler) jsonRemoveMember(w http.ResponseWriter, r *http.Request) {
	user, ids, ok := caller(w, r, "id", "userID")
	if !ok {
		return
	}
	if err := h.Store.TakeOut(r.Context(), ids[0], user, ids[1]); err != nil {
		writeTeam(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *WorkspaceHandler) jsonListAsked(w http.ResponseWriter, r *http.Request) {
	user, ids, ok := caller(w, r, "id")
	if !ok {
		return
	}
	asked, opens, err := h.Store.ListAsked(r.Context(), ids[0], user)
	if err != nil {
		writeTeam(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": append([]store.Asked{}, asked...), "opens": opens})
}

func (h *WorkspaceHandler) jsonTakeBack(w http.ResponseWriter, r *http.Request) {
	user, ids, ok := caller(w, r, "id", "invitation")
	if !ok {
		return
	}
	if err := h.Store.TakeBack(r.Context(), ids[0], user, ids[1]); err != nil {
		writeTeam(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *WorkspaceHandler) jsonInvitations(w http.ResponseWriter, r *http.Request) {
	user, _, ok := caller(w, r)
	if !ok {
		return
	}
	to, err := h.Store.InvitationsTo(r.Context(), user)
	if err != nil {
		writeFault(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": append([]store.Invitation{}, to...)})
}

func (h *WorkspaceHandler) jsonAnswer(yes bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ids, ok := caller(w, r, "invitation")
		if !ok {
			return
		}
		if err := h.Store.Answer(r.Context(), user, ids[0], yes); err != nil {
			writeTeam(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
