package outside

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

var _ ledger.Outside = (*Services)(nil)

// says answers every question with one status and one body, and keeps which path was asked and
// with which token.
func says(t *testing.T, status int, body string) (address string, asked *http.Request) {
	t.Helper()
	asked = new(http.Request)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = *r
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/", asked
}

func TestTheWorkspaceOfAnOwner(t *testing.T) {
	workspace, owner := uuid.New(), uuid.New()
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   uuid.UUID
		fails  bool
	}{
		{"he has one", 200, `{"workspace_id": "` + workspace.String() + `"}`, workspace, false},
		{"he has none", 200, `{"workspace_id": null}`, uuid.Nil, false},
		{"an older version does not know the question", 404, `404 page not found`, uuid.Nil, true},
		{"an answer without the word", 200, `{}`, uuid.Nil, true},
		{"an answer that is none", 200, `<html>`, uuid.Nil, true},
		{"a workspace that is none", 200, `{"workspace_id": "x"}`, uuid.Nil, true},
		{"it is not allowed", 401, `{}`, uuid.Nil, true},
		{"it is broken", 500, `{"workspace_id": null}`, uuid.Nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			address, asked := says(t, c.status, c.body)
			got, err := New(address, "", "a-word").FirstWorkspace(context.Background(), owner)
			if got != c.want || (err != nil) != c.fails {
				t.Errorf("%s, %v; want %s, an error: %v", got, err, c.want, c.fails)
			}
			if want := "/internal/v1/users/" + owner.String() + "/workspace"; asked.URL.Path != want {
				t.Errorf("asked %s, want %s", asked.URL.Path, want)
			}
			if asked.Header.Get("Authorization") != "Bearer a-word" {
				t.Error("asked without the service token")
			}
		})
	}
}

func TestWhetherAMacEarns(t *testing.T) {
	mac := uuid.New()
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   bool
		fails  bool
	}{
		{"it does", 200, `{"trusted": false, "earns": true}`, true, false},
		{"it does not", 200, `{"trusted": false, "earns": false}`, false, false},
		{"nobody knows it", 404, `{}`, false, false},
		{"an older version says nothing about it", 200, `{"trusted": true}`, false, true},
		{"it is broken", 503, `{"earns": true}`, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			address, asked := says(t, c.status, c.body)
			got, err := New("", address, "a-word").GoodMac(context.Background(), mac)
			if got != c.want || (err != nil) != c.fails {
				t.Errorf("%v, %v; want %v, an error: %v", got, err, c.want, c.fails)
			}
			if want := "/internal/v1/providers/" + mac.String() + "/build-trust"; asked.URL.Path != want {
				t.Errorf("asked %s, want %s", asked.URL.Path, want)
			}
			if asked.Header.Get("Authorization") != "Bearer a-word" {
				t.Error("asked without the service token")
			}
		})
	}
}

func TestAServiceThatIsNotNamedIsAnError(t *testing.T) {
	nobody := New("", "", "")
	if _, err := nobody.FirstWorkspace(context.Background(), uuid.New()); err == nil {
		t.Error("no address of identity-svc is no error")
	}
	if good, err := nobody.GoodMac(context.Background(), uuid.New()); err == nil || good {
		t.Errorf("no address of providers-svc: %v, %v", good, err)
	}
}
