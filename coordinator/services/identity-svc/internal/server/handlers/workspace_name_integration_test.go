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

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
)

// A name that does not fit is a no with its reason at each door, and not a fault of ours. The limit
// is in characters, as in the column.
func TestWorkspace_ANameThatDoesNotFit(t *testing.T) {
	e := newTeam(t)
	h := NewWorkspaceHandler(e.st)
	r := chi.NewRouter()
	r.Route("/v1", h.MountWorkspaceJSON)
	ctx := authmw.WithAuthedUser(t.Context(), e.ann)
	id := &commonv1.UUID{Value: e.ws.String()}
	byJSON := func(method, path string) func(context.Context, string) (bool, string) {
		return func(ctx context.Context, name string) (bool, string) {
			body, err := json.Marshal(map[string]string{"name": name})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(body))).WithContext(ctx))
			if w.Code >= 300 && w.Code != http.StatusBadRequest {
				t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
			}
			return w.Code < 300, w.Body.String()
		}
	}
	byConnect := func(err error) (bool, string) {
		if err != nil && connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("by Connect: %v", err)
		}
		if err != nil {
			return false, err.Error()
		}
		return true, ""
	}
	for door, name := range map[string]func(context.Context, string) (bool, string){
		"made by JSON":    byJSON(http.MethodPost, "/v1/workspaces"),
		"changed by JSON": byJSON(http.MethodPatch, "/v1/workspaces/"+e.ws.String()),
		"made by Connect": func(ctx context.Context, name string) (bool, string) {
			_, err := h.CreateWorkspace(ctx, connect.NewRequest(&identityv1.CreateWorkspaceRequest{Name: name}))
			return byConnect(err)
		},
		"changed by Connect": func(ctx context.Context, name string) (bool, string) {
			_, err := h.UpdateWorkspace(ctx, connect.NewRequest(&identityv1.UpdateWorkspaceRequest{Id: id, Name: name}))
			return byConnect(err)
		},
	} {
		if taken, says := name(ctx, strings.Repeat("ü", 100)); !taken {
			t.Errorf("%s: 100 characters are refused: %s", door, says)
		}
		if taken, says := name(ctx, strings.Repeat("a", 101)); taken || !strings.Contains(says, "at most 100 characters") {
			t.Errorf("%s: 101 characters: taken %t, %s", door, taken, says)
		}
		if taken, says := name(ctx, "a\x00b"); taken || !strings.Contains(says, "cannot be stored") {
			t.Errorf("%s: a character that is none: taken %t, %s", door, taken, says)
		}
	}
}
