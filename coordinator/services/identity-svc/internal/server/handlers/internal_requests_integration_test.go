//go:build integration

package handlers

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/mails"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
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

// What one of us sets, its owner hears of at every address that they have proven, and one of us can take it back as long
// as it has not begun. What the person sets alone only they take back.
func TestWhatOneOfUsSetsIsMailedAndCanBeTakenBack(t *testing.T) {
	e := newTeam(t)
	const token = "the-service-token"
	r := chi.NewRouter()
	api := New(nil, e.st, nil)
	api.MountRequests(r, token, nil)
	api.MountLeaving(r, token, nil)
	call := func(what, method, path, body string, want int, has string) string {
		t.Helper()
		req := httptest.NewRequest(method, "/internal/v1"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || !strings.Contains(w.Body.String(), has) {
			t.Errorf("%s: %d %s, want %d with %s", what, w.Code, w.Body, want, has)
		}
		return w.Body.String()
	}
	office := &mail.MemorySender{}
	box, err := mails.New(e.pool, office, "https://site.example", true, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	// post is what has left since it was asked last, "address: subject", in no order.
	post := func(what string, want ...string) (texts string) {
		t.Helper()
		for some := true; some; {
			if some, err = box.One(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		var got []string
		for _, m := range office.Inbox {
			got, texts = append(got, m.To+": "+m.Subject), texts+m.TextBody
		}
		office.Inbox = nil
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: the mails are %q, want %q", what, got, want)
		}
		return texts
	}
	for address, proven := range map[string]bool{"bob.second@example.org": true, "somebody@example.org": false} {
		if _, err := e.pool.Exec(t.Context(), `INSERT INTO identifiers (user_id, kind, subject, email, verified) VALUES ($1, 'magic_link', $2::text, $2::text, $3)`, e.bob, address, proven); err != nil {
			t.Fatal(err)
		}
	}
	by := `"by":"` + e.ann.String() + `"`
	leaves, asks := "/users/"+e.bob.String()+"/leaving", "/people/"+e.bob.String()+"/requests"
	const set = `{"gives_up":0,`
	last := func(what, state, step string) {
		t.Helper()
		of, err := e.st.RequestsOf(t.Context(), e.bob)
		if err != nil || len(of) == 0 {
			t.Fatalf("%s: %v %v", what, of, err)
		}
		if s := of[0].Steps[len(of[0].Steps)-1]; of[0].State != state || s.What != step {
			t.Errorf("%s: %s after %s, want %s after %s", what, of[0].State, s.What, state, step)
		}
	}

	var made struct{ ID uuid.UUID }
	if err := json.Unmarshal([]byte(call("it comes", "POST", asks, `{"wants":"erase","arrived":"`+time.Now().UTC().Format(time.DateOnly)+`","note":"A letter came.",`+by+`}`, 201, "id")), &made); err != nil {
		t.Fatal(err)
	}
	keep := "/requests/" + made.ID.String() + "/keep"
	call("nothing is set", "POST", keep, `{`+by+`}`, 409, "not_set")
	call("a place without mails", "POST", leaves, set+by+`}`, 201, `"mailed":false`)
	post("a place without mails")
	call("nobody does it", "POST", keep, `{}`, 400, "by")
	call("no such request", "POST", "/requests/"+uuid.NewString()+"/keep", `{`+by+`}`, 404, "not_found")
	call("it is taken back", "POST", keep, `{`+by+`}`, 204, "")
	last("it is taken back", "open", "kept")
	if n := e.count(`leavings WHERE user_id = $1`, e.bob); n != 0 {
		t.Error("the account is still set to be deleted")
	}

	api.Mails = box
	const subject = ": Your account will be deleted"
	both := []string{"bob.second@example.org" + subject, "bob@example.org" + subject}
	var ends struct {
		At time.Time `json:"ends_at"`
	}
	if err := json.Unmarshal([]byte(call("it is set", "POST", leaves, set+by+`}`, 201, `"mailed":true`)), &ends); err != nil {
		t.Fatal(err)
	}
	call("it is set again", "POST", leaves, set+by+`}`, 201, `"mailed":false`)
	if text := post("both of his addresses, once", both...); !strings.Contains(text, ends.At.UTC().Format("2 January 2006 at 15:04")+" UTC") || !strings.Contains(text, "https://site.example/you/leave") {
		t.Errorf("the mail does not say when, or where he can keep it: %s", text)
	}

	call("it is taken back", "POST", keep, `{`+by+`}`, 204, "")
	call("it is set once more", "POST", leaves, set+by+`}`, 201, `"mailed":true`)
	call("and taken back before the mails are out", "POST", keep, `{`+by+`}`, 204, "")
	post("it was taken back before the mails were out")
	call("it is set", "POST", leaves, set+by+`}`, 201, `"mailed":true`)
	call("he keeps it himself, before the mails are out", "DELETE", leaves, "", 204, "")
	last("he keeps it himself", "withdrawn", "withdrawn")
	post("he has kept it before the mails were out")
	call("that request is over", "POST", keep, `{`+by+`}`, 409, "not_set")

	call("he does it himself", "POST", leaves, `{"gives_up":0}`, 201, `"mailed":false`)
	post("he does it himself")
	of, err := e.st.RequestsOf(t.Context(), e.bob)
	if err != nil {
		t.Fatal(err)
	}
	his := "/requests/" + of[0].ID.String() + "/keep"
	call("the request from before", "POST", keep, `{`+by+`}`, 409, "has_ended")
	call("it is his own", "POST", his, `{`+by+`}`, 409, "their_own")
	last("it is his own", "set", "set")
	call("he keeps it", "DELETE", leaves, "", 204, "")

	call("it is set for good", "POST", leaves, set+by+`}`, 201, `"mailed":true`)
	if of, err = e.st.RequestsOf(t.Context(), e.bob); err != nil {
		t.Fatal(err)
	}
	e.sevenDaysLater()
	call("it begins", "POST", "/leavings/"+e.bob.String()+"/begin", "", 204, "")
	call("too late", "POST", "/requests/"+of[0].ID.String()+"/keep", `{`+by+`}`, 409, "has_begun")
}
