package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

type closing struct {
	asked []string
	err   error
}

func (c *closing) CloseWorkspace(_ context.Context, workspace string) error {
	c.asked = append(c.asked, workspace)
	return c.err
}

func TestAWorkspaceIsClosed(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	st := &closing{}
	r := chi.NewRouter()
	r.Delete("/internal/v1/workspaces/{workspace}", CloseWorkspace(st))
	call := func(id string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("DELETE", "/internal/v1/workspaces/"+id, nil))
		return w.Code
	}
	if got := call(id); got != 204 || len(st.asked) != 1 || st.asked[0] != id {
		t.Errorf("%d, asked %q", got, st.asked)
	}
	if got := call("mine"); got != 400 || len(st.asked) != 1 {
		t.Errorf("no id: %d, asked %q", got, st.asked)
	}
	st.err = errors.New("the database is away")
	if got := call(id); got < 500 {
		t.Errorf("a database that is away: %d", got)
	}
}
