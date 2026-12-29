package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type ending struct {
	asked []string
	err   error
}

func (e *ending) EndOwner(_ context.Context, owner string) ([]string, error) {
	e.asked = append(e.asked, owner)
	return []string{"a-computer"}, e.err
}

func TestAnOwnerEnds(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	st := &ending{}
	r := chi.NewRouter()
	r.Delete("/internal/v1/owners/{owner}", EndOwner(st))
	call := func(id string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("DELETE", "/internal/v1/owners/"+id, nil))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	if got, body := call(id); got != 200 || body != `{"machines":["a-computer"]}` || len(st.asked) != 1 || st.asked[0] != id {
		t.Errorf("%d %s, asked %q", got, body, st.asked)
	}
	if got, _ := call("me"); got != 400 || len(st.asked) != 1 {
		t.Errorf("no id: %d, asked %q", got, st.asked)
	}
	st.err = errors.New("the database is away")
	if got, _ := call(id); got < 500 {
		t.Errorf("a database that is away: %d", got)
	}
}
