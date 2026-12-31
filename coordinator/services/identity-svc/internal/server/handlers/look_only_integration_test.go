//go:build integration

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// everything is each row that says who is in which team, who was asked in, and what a workspace is.
func (e *aTeam) everything() string {
	e.Helper()
	rows, err := e.pool.Query(e.Context(), `SELECT x FROM (
		SELECT 'workspace ' || w::text FROM workspaces w UNION ALL SELECT 'member ' || m::text FROM workspace_members m
		UNION ALL SELECT 'asked ' || i::text FROM workspace_invites i UNION ALL SELECT 'invited ' || a::text FROM invited_addresses a) all_of(x) ORDER BY 1`)
	if err != nil {
		e.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		e.Fatal(err)
	}
	return strings.Join(all, "\n")
}

// A member who only looks, or only sees the bills, changes nothing of the team and of the workspace, on
// neither of the two ways that gateway-bff takes. A route or a method that comes later fails here until
// somebody has written down what it does.
func TestWhoOnlyLooksChangesNoTeam(t *testing.T) {
	e := newTeam(t)
	asked, err := e.ask(e.ws, e.ann, "eve", store.RoleReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	h := NewWorkspaceHandler(e.st)
	r := chi.NewRouter()
	r.Route("/v1", h.MountWorkspaceJSON)
	team, dave := "/v1/workspaces/"+e.ws.String(), e.person("dave")
	e.join(e.ws, e.ann, dave, "dave", store.RoleReadOnly)

	const free = "" // it is about whoever asks, and no team
	routes := map[string][2]string{
		"POST /v1/workspaces/":                                {free},
		"POST /v1/invitations/{invitation}":                   {free},
		"DELETE /v1/invitations/{invitation}":                 {free},
		"PATCH /v1/workspaces/{id}":                           {team, `{"name":"hers"}`},
		"DELETE /v1/workspaces/{id}":                          {team},
		"POST /v1/workspaces/{id}/members":                    {team + "/members", `{"user_email":"gina@example.org","role":"READ_ONLY"}`},
		"PATCH /v1/workspaces/{id}/members/{userID}":          {team + "/members/" + dave.String(), `{"role":"READ_ONLY"}`},
		"DELETE /v1/workspaces/{id}/members/{userID}":         {team + "/members/" + dave.String()},
		"POST /v1/workspaces/{id}/invitations":                {team + "/invitations", `{"user_email":"gina@example.org","role":"READ_ONLY"}`},
		"DELETE /v1/workspaces/{id}/invitations/{invitation}": {team + "/invitations/" + asked.String()},
	}
	id := func(u uuid.UUID) *commonv1.UUID { return &commonv1.UUID{Value: u.String()} }
	methods := map[string]func(ctx context.Context) error{
		"CreateWorkspace": nil, "GetWorkspace": nil, "ListWorkspaces": nil, "ListMembers": nil, // about who asks, or they only read
		"UpdateWorkspace": func(ctx context.Context) error {
			_, err := h.UpdateWorkspace(ctx, connect.NewRequest(&identityv1.UpdateWorkspaceRequest{Id: id(e.ws), Name: "hers"}))
			return err
		},
		"DeleteWorkspace": func(ctx context.Context) error {
			_, err := h.DeleteWorkspace(ctx, connect.NewRequest(&identityv1.DeleteWorkspaceRequest{Id: id(e.ws)}))
			return err
		},
		"AddMember": func(ctx context.Context) error {
			_, err := h.AddMember(ctx, connect.NewRequest(&identityv1.AddMemberRequest{WorkspaceId: id(e.ws), UserEmail: "gina@example.org", Role: identityv1.Role_ROLE_READ_ONLY}))
			return err
		},
		"RemoveMember": func(ctx context.Context) error {
			_, err := h.RemoveMember(ctx, connect.NewRequest(&identityv1.RemoveMemberRequest{WorkspaceId: id(e.ws), UserId: id(dave)}))
			return err
		},
		"UpdateMemberRole": func(ctx context.Context) error {
			_, err := h.UpdateMemberRole(ctx, connect.NewRequest(&identityv1.UpdateMemberRoleRequest{WorkspaceId: id(e.ws), UserId: id(dave), Role: identityv1.Role_ROLE_READ_ONLY}))
			return err
		},
	}
	for _, role := range []store.Role{store.RoleReadOnly, store.RoleBillingOnly} {
		if _, err := e.st.SetRole(t.Context(), e.ws, e.ann, e.carol, role); err != nil {
			t.Fatal(err)
		}
		before := e.everything()
		if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if method == http.MethodGet {
				return nil
			}
			c, ok := routes[method+" "+route]
			if !ok {
				t.Errorf("%s %s is new: write down here how somebody calls it", method, route)
			}
			if c[0] == free {
				return nil
			}
			req := httptest.NewRequest(method, c[0], strings.NewReader(c[1]))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req.WithContext(authmw.WithAuthedUser(req.Context(), e.carol)))
			if w.Code != http.StatusForbidden {
				t.Errorf("%s: %s %s: %d %s", role, method, route, w.Code, w.Body)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		all := identityv1.File_iogrid_identity_v1_workspace_proto.Services().ByName("WorkspaceService").Methods()
		for i := range all.Len() {
			name := string(all.Get(i).Name())
			call, ok := methods[name]
			switch {
			case !ok:
				t.Errorf("%s is new: write down here how somebody calls it", name)
			case call != nil:
				if err := call(authmw.WithAuthedUser(t.Context(), e.carol)); connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Errorf("%s: %s: %v", role, name, err)
				}
			}
		}
		if after := e.everything(); after != before {
			t.Errorf("%s has changed something:\n%s\nbefore:\n%s", role, after, before)
		}
	}
}
