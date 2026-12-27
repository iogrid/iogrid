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

func (c *closing) EndPerson(_ context.Context, person string) error {
	c.asked = append(c.asked, person)
	return c.err
}

func TestAWorkspaceIsClosedAndAPersonEnds(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	for _, door := range []string{"workspaces", "people"} {
		st := &closing{}
		r := chi.NewRouter()
		r.Delete("/internal/v1/workspaces/{workspace}", CloseWorkspace(st))
		r.Delete("/internal/v1/people/{person}", EndPerson(st))
		call := func(id string) int {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("DELETE", "/internal/v1/"+door+"/"+id, nil))
			return w.Code
		}
		if got := call(id); got != 204 || len(st.asked) != 1 || st.asked[0] != id {
			t.Errorf("%s: %d, asked %q", door, got, st.asked)
		}
		for _, none := range []string{"mine", "00000000-0000-0000-0000-000000000000"} {
			if got := call(none); got != 400 || len(st.asked) != 1 {
				t.Errorf("%s, no id: %d, asked %q", door, got, st.asked)
			}
		}
		st.err = errors.New("the database is away")
		if got := call(id); got < 500 {
			t.Errorf("%s, a database that is away: %d", door, got)
		}
	}
}
