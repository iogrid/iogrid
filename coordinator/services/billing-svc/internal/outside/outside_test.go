package outside

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

func TestTheMailboxOfAPerson(t *testing.T) {
	person := uuid.New()
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   string
		fails  bool
	}{
		{"there is one", 200, `{"mailbox": "ab12"}`, "ab12", false},
		{"there is none", 200, `{"mailbox": ""}`, "", false},
		{"an older version does not know the question", 404, `404 page not found`, "", true},
		{"an answer without the word", 200, `{}`, "", true},
		{"it is broken", 500, `{"mailbox": "ab12"}`, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			address, asked := says(t, c.status, c.body)
			got, err := New(address, "", "a-word").Mailbox(context.Background(), person)
			if got != c.want || (err != nil) != c.fails {
				t.Errorf("%q, %v; want %q, an error: %v", got, err, c.want, c.fails)
			}
			if want := "/internal/v1/users/" + person.String() + "/mailbox"; asked.URL.Path != want {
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
		until  time.Time
		fails  bool
	}{
		{"it does", 200, `{"trusted": false, "earns": true}`, true, time.Time{}, false},
		{"it does not", 200, `{"trusted": false, "earns": false}`, false, time.Time{}, false},
		{"it did until it was set up again", 200, `{"earns": false, "earned_until": "2026-12-30T08:00:00.123456Z"}`, false, time.Date(2026, 12, 30, 8, 0, 0, 123456000, time.UTC), false},
		{"nobody knows it", 404, `{}`, false, time.Time{}, false},
		{"an older version says nothing about it", 200, `{"trusted": true}`, false, time.Time{}, true},
		{"it says only until when", 200, `{"earned_until": "2026-12-30T08:00:00Z"}`, false, time.Time{}, true},
		{"it is broken", 503, `{"earns": true}`, false, time.Time{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			address, asked := says(t, c.status, c.body)
			got, until, err := New("", address, "a-word").GoodMac(context.Background(), mac)
			if got != c.want || !until.Equal(c.until) || (err != nil) != c.fails {
				t.Errorf("%v, %v, %v; want %v, %v, an error: %v", got, until, err, c.want, c.until, c.fails)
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
	if _, err := nobody.Mailbox(context.Background(), uuid.New()); err == nil {
		t.Error("no address of identity-svc is no error")
	}
	if good, until, err := nobody.GoodMac(context.Background(), uuid.New()); err == nil || good || !until.IsZero() {
		t.Errorf("no address of providers-svc: %v, %v, %v", good, until, err)
	}
}
