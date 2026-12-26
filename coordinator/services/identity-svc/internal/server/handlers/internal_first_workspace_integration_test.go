//go:build integration

package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// Where the earnings of a person go: into the oldest workspace that is his own.
func TestFirstWorkspace(t *testing.T) {
	const token = "the-service-token"
	svc, _, _ := newCallers(t)
	st, ctx := svc.Store, t.Context()
	r := chi.NewRouter()
	r.Get("/internal/v1/users/{id}/workspace", New(svc, st, nil).InternalFirstWorkspace(token, nil))
	ask := func(user, token string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/internal/v1/users/"+user+"/workspace", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	person := func(email string) uuid.UUID {
		u := &store.User{PrimaryEmail: email}
		if err := st.CreateUser(ctx, nil, u); err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	workspace := func(owner uuid.UUID, name string) uuid.UUID {
		w := &store.Workspace{OwnerUserID: owner, Name: name}
		if err := st.CreateWorkspace(ctx, nil, w); err != nil {
			t.Fatal(err)
		}
		return w.ID
	}
	is := func(when string, user, want uuid.UUID) {
		t.Helper()
		answer := `{"workspace_id":"` + want.String() + `"}`
		if want == uuid.Nil {
			answer = `{"workspace_id":null}`
		}
		if code, body := ask(user.String(), token); code != 200 || body != answer {
			t.Errorf("%s: %d %s, want %s", when, code, body, answer)
		}
	}

	ann, bob := person("ann@example.org"), person("bob@example.org")
	theirs := workspace(bob, "older than all of hers")
	if err := st.AddMember(ctx, nil, &store.WorkspaceMember{WorkspaceID: theirs, UserID: ann, Role: store.RoleAdmin}); err != nil {
		t.Fatal(err)
	}
	is("she works in one of another person", ann, uuid.Nil)
	is("nobody knows this person", uuid.New(), uuid.Nil)
	first, second := workspace(ann, "first"), workspace(ann, "second")
	is("she owns two", ann, first)
	is("another person", bob, theirs)
	if err := st.SoftDeleteWorkspace(ctx, nil, first); err != nil {
		t.Fatal(err)
	}
	is("the first one is deleted", ann, second)

	if code, body := ask("ann", token); code != 400 {
		t.Errorf("no user id: %d %s", code, body)
	}
	if code, body := ask(ann.String(), "another"); code != 401 || strings.Contains(body, second.String()) {
		t.Errorf("without the token of the services: %d %s", code, body)
	}
}
