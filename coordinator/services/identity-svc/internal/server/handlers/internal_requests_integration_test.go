//go:build integration

package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// A request about somebody's data from its arrival to its end, over the doors that gateway-bff uses.
func TestRequests(t *testing.T) {
	e := newTeam(t)
	const token = "the-service-token"
	r := chi.NewRouter()
	api := New(nil, e.st, nil)
	api.MountRequests(r, token, nil)
	api.MountLeaving(r, token, nil)
	call := func(method, path, body string, want int, has string) string {
		t.Helper()
		said := ""
		for _, bearer := range []string{"another", token} {
			req := httptest.NewRequest(method, "/internal/v1"+path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+bearer)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if said = w.Body.String(); bearer == "another" && w.Code != 401 {
				t.Errorf("%s %s without the token: %d", method, path, w.Code)
			} else if bearer == token && (w.Code != want || !strings.Contains(said, has)) {
				t.Errorf("%s %s %s: %d %s, want %d with %s", method, path, body, w.Code, said, want, has)
			}
		}
		return said
	}
	// steps are the steps of the newest request of bob, each with who did it.
	steps := func() (state string, all []string) {
		t.Helper()
		of, err := e.st.RequestsOf(t.Context(), e.bob)
		if err != nil || len(of) == 0 {
			t.Fatalf("%v %v", of, err)
		}
		for _, s := range of[0].Steps {
			who := "-"
			if s.Who != nil {
				who, _, _ = strings.Cut(*s.Who, "@")
			}
			all = append(all, s.What+" "+who)
		}
		return of[0].State, all
	}
	stands := func(when, state string, want ...string) {
		t.Helper()
		if is, all := steps(); is != state || !slices.Equal(all, want) {
			t.Errorf("%s: %s %v, want %s %v", when, is, all, state, want)
		}
	}
	idOf := func(said string) string {
		t.Helper()
		var made struct{ ID uuid.UUID }
		if err := json.Unmarshal([]byte(said), &made); err != nil || made.ID == uuid.Nil {
			t.Fatalf("%s: %v", said, err)
		}
		return "/requests/" + made.ID.String()
	}
	ann, bob := `"by":"`+e.ann.String()+`"`, "/people/"+e.bob.String()+"/requests"
	today := time.Now().UTC().Format(time.DateOnly)
	ask := func(wants, arrived, note string) string {
		return `{"wants":"` + wants + `","arrived":"` + arrived + `","note":"` + note + `",` + ann + `}`
	}
	end := func(how, note string) string { return `{"how":"` + how + `","note":"` + note + `",` + ann + `}` }

	call("GET", "/requests", "", 200, `{"requests":[]}`)
	call("GET", bob, "", 200, `{"open":0,"requests":[]}`)
	call("POST", bob, ask("all", today, "x"), 400, "see or erase")
	call("POST", bob, `{"wants":"see","arrived":"`+today+`","note":"x"}`, 400, "see or erase")
	call("POST", bob, ask("see", "yesterday", "x"), 400, "arrived")
	call("POST", bob, ask("see", "2001-01-01", "x"), 400, "arrived")
	call("POST", bob, ask("see", time.Now().UTC().AddDate(0, 0, 3).Format(time.DateOnly), "x"), 400, "arrived")
	call("POST", bob, ask("see", today, " "), 400, "how you know")
	call("POST", bob, ask("see", today, strings.Repeat("x", 1001)), 400, "how you know")
	call("POST", "/people/"+uuid.NewString()+"/requests", ask("see", today, "x"), 404, "not_found")
	call("GET", "/people/x/requests", "", 400, "invalid_argument")
	call("GET", "/requests/"+uuid.NewString(), "", 404, "not_found")

	see := idOf(call("POST", bob, ask("see", today, "They wrote from their address."), 201, `"id"`))
	call("POST", bob, ask("see", today, "Once more."), 409, "is_open")
	call("GET", bob, "", 200, `"open":1`)
	call("GET", see, "", 200, `"mails":["bob@example.org"]`)
	stands("it has come", "open", "came ann")
	call("POST", see+"/end", end("answered", "Sent."), 409, "no_file")
	call("POST", see+"/end", end("erased", "Gone."), 400, "answered, refused or withdrawn")
	call("POST", see+"/end", end("refused", ""), 400, "how it ended")
	call("POST", see+"/file", `{}`, 400, `by`)
	call("POST", see+"/file", `{`+ann+`}`, 204, "")
	call("POST", see+"/end", end("answered", "Sent."), 204, "")
	stands("it is answered", "answered", "came ann", "file ann", "answered ann")
	call("POST", see+"/end", end("refused", "No."), 409, "has_ended")
	call("POST", see+"/file", `{`+ann+`}`, 409, "has_ended")

	erase := idOf(call("POST", bob, ask("erase", today, "They wrote from their address."), 201, `"id"`))
	leaves := "/users/" + e.bob.String() + "/leaving"
	call("POST", leaves, `{"gives_up":0,`+ann+`}`, 201, "ends_at")
	stands("the account is set to be deleted", "set", "came ann", "set ann")
	call("POST", erase+"/end", end("refused", "No."), 409, "is_set")
	call("DELETE", leaves, "", 204, "")
	stands("he keeps it", "withdrawn", "came ann", "set ann", "withdrawn -")

	// He deletes it himself on the website: that is a request as well.
	call("POST", leaves, `{"gives_up":0}`, 201, "ends_at")
	stands("he does it himself", "set", "came -", "set -")
	call("GET", "/requests", "", 200, `"state":"set"`)
	if of, err := e.st.PersonOf(t.Context(), e.bob); err != nil {
		t.Fatal(err)
	} else if body, err := json.Marshal(of); err != nil {
		t.Fatal(err)
	} else {
		call("POST", strings.TrimPrefix(kept.Path, "/internal/v1"), string(body), 200, `bob@example.org`)
	}
	e.sevenDaysLater()
	his := "/leavings/" + e.bob.String()
	call("POST", "/leavings/take", "", 200, e.bob.String())
	call("POST", his+"/begin", "", 204, "")
	stands("no way back", "erasing", "came -", "set -", "begun -")
	call("POST", his+"/erase", "", 204, "")
	call("DELETE", his, "", 204, "")
	stands("he is gone", "erased", "came -", "set -", "begun -", "erased -")
	call("GET", "/requests", "", 200, `"mail":null`)
	if n := e.count(`data_request_steps WHERE note <> ''`); n != 0 {
		t.Errorf("%d notes about a person who is erased are still there", n)
	}
}
