//go:build integration

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// Who is no member, is one already, or is the only owner hears just that. While the database
// is away nobody hears one of the three, because nobody knows it.
func TestWorkspace_TheCodesMeanWhatTheySay(t *testing.T) {
	pool, cleanup := pgFixture(t)
	defer cleanup()
	st := store.New(pool)
	h := NewWorkspaceHandler(st)
	ctx := context.Background()
	alice, bob := seedUser(t, ctx, st, "alice@example.com"), seedUser(t, ctx, st, "bob@example.com")
	ws := &store.Workspace{OwnerUserID: alice, Name: "Lab", Plan: store.PlanFree}
	if err := st.CreateWorkspace(ctx, nil, ws); err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/v1", h.MountWorkspaceJSON)
	call := func(as uuid.UUID, method, path, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, "/v1/workspaces/"+ws.ID.String()+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(authmw.WithAuthedUser(req.Context(), as)))
		var said struct{ Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &said)
		return w.Code, said.Code
	}
	id := func(id uuid.UUID) *commonv1.UUID { return &commonv1.UUID{Value: id.String()} }
	add := func() error {
		_, err := h.AddMember(authmw.WithAuthedUser(ctx, alice), connect.NewRequest(&identityv1.AddMemberRequest{
			WorkspaceId: id(ws.ID), UserEmail: "bob@example.com", Role: identityv1.Role_ROLE_READ_ONLY}))
		return err
	}
	demote := func() error {
		_, err := h.UpdateMemberRole(authmw.WithAuthedUser(ctx, alice), connect.NewRequest(&identityv1.UpdateMemberRoleRequest{
			WorkspaceId: id(ws.ID), UserId: id(alice), Role: identityv1.Role_ROLE_ADMIN}))
		return err
	}
	leave := func() error {
		_, err := h.RemoveMember(authmw.WithAuthedUser(ctx, alice), connect.NewRequest(&identityv1.RemoveMemberRequest{
			WorkspaceId: id(ws.ID), UserId: id(alice)}))
		return err
	}
	const bobs = `{"user_email":"bob@example.com","role":"READ_ONLY"}`
	calls := []struct {
		as                 uuid.UUID
		method, path, body string
		status             int
		code               string
	}{
		{bob, http.MethodGet, "", "", 403, "permission_denied"},
		{bob, http.MethodGet, "/members", "", 403, "permission_denied"},
		{bob, http.MethodPatch, "", `{"name":"n"}`, 403, "permission_denied"},
		{bob, http.MethodDelete, "", "", 403, "permission_denied"},
		{alice, http.MethodPost, "/members", bobs, 409, "already_exists"},
		{alice, http.MethodPatch, "/members/" + alice.String(), `{"role":"ADMIN"}`, 400, "failed_precondition"},
		{alice, http.MethodDelete, "/members/" + alice.String(), "", 400, "failed_precondition"},
		{alice, http.MethodDelete, "/members/" + uuid.NewString(), "", 404, "not_found"},
	}
	outside := calls[:4] // before he is a member
	for _, c := range outside {
		if status, code := call(c.as, c.method, c.path, c.body); status != c.status || code != c.code {
			t.Errorf("%s %q: %d %q, want %d %q", c.method, c.path, status, code, c.status, c.code)
		}
	}
	for range 2 { // he may be asked again
		if status, code := call(alice, http.MethodPost, "/members", bobs); status != 201 {
			t.Fatalf("bob is asked in: %d %q", status, code)
		}
	}
	joins(t, st, bob)
	for _, c := range calls[len(outside):] {
		if status, code := call(c.as, c.method, c.path, c.body); status != c.status || code != c.code {
			t.Errorf("%s %q %s: %d %q, want %d %q", c.method, c.path, c.body, status, code, c.status, c.code)
		}
	}
	for name, c := range map[string]struct {
		do   func() error
		want connect.Code
	}{"add": {add, connect.CodeAlreadyExists}, "demote": {demote, connect.CodeFailedPrecondition}, "leave": {leave, connect.CodeFailedPrecondition}} {
		if err := c.do(); connect.CodeOf(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}

	pool.Close()
	for _, c := range calls {
		if status, code := call(c.as, c.method, c.path, c.body); status != 503 || code != "unavailable" {
			t.Errorf("away: %s %q %s: %d %q", c.method, c.path, c.body, status, code)
		}
	}
	for name, do := range map[string]func() error{"add": add, "demote": demote, "leave": leave} {
		if err := do(); connect.CodeOf(err) != connect.CodeInternal { // package fault makes the answer of it
			t.Errorf("away: %s: %v", name, err)
		}
	}
}
