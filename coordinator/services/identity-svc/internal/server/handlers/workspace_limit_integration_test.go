//go:build integration

package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

const tooManyWords = "one person can own 20 workspaces, so you cannot make another one"

// The two doors at which somebody asks for a workspace.
func (e *aTeam) byConnect(who uuid.UUID) error {
	_, err := NewWorkspaceHandler(e.st).CreateWorkspace(authmw.WithAuthedUser(e.Context(), who),
		connect.NewRequest(&identityv1.CreateWorkspaceRequest{Name: "one more"}))
	return err
}

func (e *aTeam) byJSON(who uuid.UUID) (int, string) {
	r := chi.NewRouter()
	r.Route("/v1", NewWorkspaceHandler(e.st).MountWorkspaceJSON)
	req := httptest.NewRequest(http.MethodPost, "/v1/workspaces", strings.NewReader(`{"name":"one more"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req.WithContext(authmw.WithAuthedUser(req.Context(), who)))
	return w.Code, w.Body.String()
}

func (e *aTeam) owns(who uuid.UUID) int {
	e.Helper()
	return e.count(`workspaces w JOIN workspace_members m ON m.workspace_id = w.id AND m.user_id = w.owner_user_id AND m.role = 'OWNER'
		WHERE w.owner_user_id = $1 AND w.deleted_at IS NULL`, who)
}

func (e *aTeam) refusedAtBothDoors(who uuid.UUID, owns int) {
	e.Helper()
	var no *connect.Error
	if err := e.byConnect(who); !errors.As(err, &no) || no.Code() != connect.CodeFailedPrecondition || no.Message() != tooManyWords {
		e.Errorf("one more by Connect: %v", err)
	}
	if status, body := e.byJSON(who); status != http.StatusConflict || !strings.Contains(body, `"too_many_workspaces"`) || !strings.Contains(body, tooManyWords) {
		e.Errorf("one more by JSON: %d %s", status, body)
	}
	if n := e.owns(who); n != owns {
		e.Errorf("owns %d now, want %d", n, owns)
	}
}

// Bob is in the team of ann too, and that does not count.
func TestWorkspace_OnePersonOwnsTwenty(t *testing.T) {
	e := newTeam(t)
	for i := range 10 {
		if err := e.byConnect(e.bob); err != nil {
			t.Fatalf("number %d by Connect: %v", 2*i+1, err)
		}
		if status, body := e.byJSON(e.bob); status != http.StatusCreated {
			t.Fatalf("number %d by JSON: %d %s", 2*i+2, status, body)
		}
	}
	e.refusedAtBothDoors(e.bob, 20)

	var one uuid.UUID
	if err := e.pool.QueryRow(t.Context(), `SELECT id FROM workspaces WHERE owner_user_id = $1 LIMIT 1`, e.bob).Scan(&one); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SoftDeleteWorkspace(t.Context(), nil, one); err != nil {
		t.Fatal(err)
	}
	if err := e.byConnect(e.bob); err != nil {
		t.Errorf("one was deleted, so one more goes: %v", err)
	}
	e.refusedAtBothDoors(e.bob, 20)
}

func TestWorkspace_WhoHadMoreKeepsThem(t *testing.T) {
	e := newTeam(t)
	for range 24 { // and the one of the team
		e.workspace(e.ann)
	}
	e.refusedAtBothDoors(e.ann, 25)
}

func TestWorkspace_TwoAtOnceForTheLastPlace(t *testing.T) {
	e := newTeam(t)
	for i := range 10 {
		who := e.person(fmt.Sprintf("person%d", i))
		for range 19 {
			e.workspace(who)
		}
		var made, no atomic.Int32
		var both sync.WaitGroup
		now := make(chan struct{})
		for range 2 {
			both.Go(func() {
				<-now
				switch err := e.byConnect(who); {
				case err == nil:
					made.Add(1)
				case connect.CodeOf(err) == connect.CodeFailedPrecondition:
					no.Add(1)
				default:
					t.Error(err)
				}
			})
		}
		close(now)
		both.Wait()
		if n := e.owns(who); made.Load() != 1 || no.Load() != 1 || n != 20 {
			t.Errorf("%d were made and %d refused, and the person owns %d", made.Load(), no.Load(), n)
		}
	}
}

// The workspace that a sign-in gives to who is in none is not counted: a limit there would keep people out.
func TestWorkspace_TheOwnOneIsNeverRefused(t *testing.T) {
	e := newTeam(t)
	for range 20 {
		e.workspace(e.carol)
	}
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM workspace_members WHERE user_id = $1`, e.carol); err != nil {
		t.Fatal(err)
	}
	err := e.st.WithTx(t.Context(), func(tx pgx.Tx) error {
		_, err := e.st.EnsurePersonalWorkspace(t.Context(), tx, &store.User{ID: e.carol, DisplayName: "Carol"})
		return err
	})
	if err != nil || e.owns(e.carol) != 1 {
		t.Errorf("a sign-in of carol: %v, and she sees %d of her own", err, e.owns(e.carol))
	}
}

func TestWorkspace_NoneForADeletedAccount(t *testing.T) {
	e := newTeam(t)
	if _, err := e.pool.Exec(t.Context(), `UPDATE users SET deleted_at = now() WHERE id = $1`, e.carol); err != nil {
		t.Fatal(err)
	}
	if err := e.byConnect(e.carol); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("by Connect: %v", err)
	}
	if status, body := e.byJSON(e.carol); status != http.StatusNotFound || e.owns(e.carol) != 0 {
		t.Errorf("by JSON: %d %s", status, body)
	}
}
