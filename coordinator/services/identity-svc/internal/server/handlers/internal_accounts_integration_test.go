//go:build integration

package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

func TestAccounts(t *testing.T) {
	e := newTeam(t)
	const token = "the-service-token"
	list := (&API{Store: e.st}).InternalAccounts(token, nil)
	ask := func(with, query string, want int) (got struct {
		Accounts []store.Account
		More     bool
	}) {
		t.Helper()
		r := httptest.NewRequest("GET", "/internal/v1/people/accounts"+query, nil)
		r.Header.Set("Authorization", "Bearer "+with)
		w := httptest.NewRecorder()
		list(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s, want %d", query, w.Code, w.Body, want)
		}
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	all := ask(token, "", 200)
	if all.More || len(all.Accounts) < 3 {
		t.Fatalf("everybody: %+v", all)
	}
	there := false
	for _, a := range all.Accounts {
		if a.User == e.ann {
			there = a.Mail == "ann@example.org" && len(a.Workspaces) > 0 && !a.Leaving && !a.Since.IsZero()
		}
	}
	if !there {
		t.Errorf("ann with her workspace is not in %+v", all.Accounts)
	}
	oldest := all.Accounts[len(all.Accounts)-1]
	if rest := ask(token, "?before="+url.QueryEscape(oldest.Since.Format(time.RFC3339Nano)), 200); len(rest.Accounts) != 0 {
		t.Errorf("before the first: %+v", rest)
	}
	if _, err := e.st.Leave(t.Context(), e.carol, LeavingAfter, 0); err != nil {
		t.Fatal(err)
	}
	for _, a := range ask(token, "", 200).Accounts {
		if a.Leaving != (a.User == e.carol) {
			t.Errorf("who is leaving: %+v", a)
		}
	}
	ask("another", "", 401)
	ask(token, "?before=yesterday", 400)
}
