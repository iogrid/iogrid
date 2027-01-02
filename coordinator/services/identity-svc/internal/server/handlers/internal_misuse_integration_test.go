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

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// A report of misuse from the day on which somebody told us to the decision, over the doors that gateway-bff uses, and
// what is left of it later.
func TestMisuse(t *testing.T) {
	e := newTeam(t)
	const token = "the-service-token"
	r := chi.NewRouter()
	New(nil, e.st, nil).MountMisuse(r, token, nil)
	call := func(method, path, body string, want int, has string) string {
		t.Helper()
		said := ""
		for _, bearer := range []string{"another", token} {
			req := httptest.NewRequest(method, "/internal/v1/misuse"+path, strings.NewReader(body))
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
	read := func(path string) (one store.Misuse) {
		t.Helper()
		if err := json.Unmarshal([]byte(call("GET", path, "", 200, "")), &one); err != nil {
			t.Fatal(err)
		}
		return one
	}
	list := func(query string) (ids []string, all []store.Misuse) {
		t.Helper()
		var got struct{ Reports []store.Misuse }
		if err := json.Unmarshal([]byte(call("GET", query, "", 200, `"reports":[`)), &got); err != nil {
			t.Fatal(err)
		}
		for _, one := range got.Reports {
			ids = append(ids, "/"+one.ID.String())
		}
		return ids, got.Reports
	}
	today, night := time.Now().UTC().Format(time.DateOnly), time.Now().UTC().Add(-26*time.Hour).Truncate(time.Minute)
	by := `"by":"` + e.ann.String() + `"`
	good := map[string]string{"arrived": `"` + today + `"`, "happened": `"` + night.Format(time.RFC3339) + `"`, "address": `"203.0.113.9"`,
		"port": "443", "mail": `"Dana@Example.com"`, "says": `"I got 300 mails from there."`}
	// note writes one down that differs from the good one, "" takes a field out.
	note := func(want int, has string, other ...string) string {
		t.Helper()
		fields := []string{by}
		for name, value := range good {
			if i := slices.Index(other, name); i >= 0 {
				value = other[i+1]
			}
			if value != "" {
				fields = append(fields, `"`+name+`":`+value)
			}
		}
		if i := slices.Index(other, "order"); i >= 0 {
			fields = append(fields, `"order":`+other[i+1])
		}
		said := call("POST", "", "{"+strings.Join(fields, ",")+"}", want, has)
		var made struct{ ID uuid.UUID }
		if want == 201 && json.Unmarshal([]byte(said), &made) != nil {
			t.Fatal(said)
		}
		return "/" + made.ID.String()
	}

	call("GET", "?open=yes", "", 200, `{"reports":[]}`)
	call("GET", "", "", 200, `{"more":false,"reports":[]}`)
	call("GET", "?before=yesterday", "", 400, "before is a time")
	call("POST", "", `{}`, 400, "by")
	note(400, "arrived", "arrived", `"2001-01-01"`)
	note(400, "about when", "happened", `"2001-01-01T00:00:00Z"`)
	note(400, "about when", "happened", `"`+time.Now().Add(time.Hour).Format(time.RFC3339)+`"`)
	note(400, "one IP address", "address", `"203.0.113.0/24"`)
	note(400, "one IP address", "address", `"192.168.1.4"`)
	note(400, "which exit it was", "address", "", "port", "")
	note(400, "a port", "port", "70000")
	note(400, "a port", "address", "", "order", `"`+uuid.NewString()+`"`)
	note(400, "one e-mail address", "mail", `"Dana, by phone"`)
	note(400, "what they say", "says", `" "`)
	note(400, "what they say", "says", `"`+strings.Repeat("x", 4001)+`"`)
	call("GET", "/"+uuid.NewString(), "", 404, "not_found")
	call("GET", "/x", "", 400, "invalid id")

	first := note(201, "id")
	order := uuid.New()
	second := note(201, "id", "address", "", "port", "", "mail", "", "order", `"`+order.String()+`"`)
	if ids, _ := list("?open=yes"); !slices.Equal(ids, []string{first, second}) {
		t.Errorf("the open ones, the oldest on top: %v", ids)
	}
	ids, all := list("")
	if !slices.Equal(ids, []string{second, first}) || all[0].Order == nil || *all[0].Order != order {
		t.Errorf("all, the newest on top: %+v", all)
	}
	if all[1].Says != "" || all[1].Mail != "dana@example.com" {
		t.Errorf("a list has the words of somebody, or not who told us: %+v", all[1])
	}
	if ids, _ := list("?before=" + all[0].NotedAt.UTC().Format(time.RFC3339Nano)); !slices.Equal(ids, []string{first}) {
		t.Errorf("before the second one: %v", ids)
	}
	if one := read(first); one.Address != "203.0.113.9" || *one.Port != 443 || !one.HappenedAt.Equal(night) || one.Says != "I got 300 mails from there." || one.EndedAt != nil {
		t.Errorf("the first one: %+v", one)
	}

	machine := uuid.New()
	why := func(what string) string { return `{` + what + `"note":"It sent spam.",` + by + `}` }
	call("POST", first+"/steps", why(""), 400, "who was stopped")
	call("POST", first+"/steps", why(`"machine":"`+machine.String()+`","customer":"`+e.ws.String()+`",`), 400, "who was stopped")
	call("POST", first+"/steps", `{"machine":"`+machine.String()+`",`+by+`}`, 400, "a few words why")
	call("POST", first+"/steps", why(`"machine":"`+machine.String()+`",`), 204, "")
	call("POST", first+"/steps", why(`"customer":"`+e.ws.String()+`",`), 204, "")
	call("POST", first+"/steps", why(`"customer":"`+e.ws.String()+`","vpn":"`+e.ws.String()+`",`), 400, "who was stopped")
	call("POST", first+"/steps", why(`"vpn":"`+machine.String()+`",`), 204, "")
	call("POST", first+"/end", why(`"how":"refused",`), 400, "answered or nothing")
	call("POST", first+"/end", `{"how":"answered",`+by+`}`, 400, "a few words why")
	call("POST", first+"/end", why(`"how":"answered",`), 204, "")
	call("POST", first+"/end", why(`"how":"nothing",`), 409, "has_ended")
	call("POST", first+"/steps", why(`"machine":"`+machine.String()+`",`), 409, "has_ended")
	call("POST", "/"+uuid.NewString()+"/end", why(`"how":"nothing",`), 404, "not_found")
	one := read(first)
	if !slices.Equal(one.Did, []string{"computer", "customer", "vpn", "answered"}) || one.EndedHow != "answered" || len(one.Steps) != 5 {
		t.Fatalf("after the end: %+v", one)
	}
	if s := one.Steps[1]; *s.Who != "ann@example.org" || *s.Machine != machine || s.Note != "It sent spam." || s.Customer != nil {
		t.Errorf("the computer: %+v", s)
	}
	if s := one.Steps[2]; s.Customer == nil || *s.Customer != e.ws || s.Machine != nil {
		t.Errorf("the customer: %+v", s)
	}
	// Whoever uses the VPN app without an account is known by the number of the phone only.
	if s := one.Steps[3]; s.Customer == nil || *s.Customer != machine || s.Machine != nil {
		t.Errorf("the VPN of a customer: %+v", s)
	}
	if ids, _ := list("?open=yes"); !slices.Equal(ids, []string{second}) {
		t.Errorf("open after the end of the first: %v", ids)
	}

	// Steps are only added to.
	for _, sql := range []string{`UPDATE misuse_steps SET note = 'other'`, `UPDATE misuse_steps SET note = '', by = gen_random_uuid()`,
		`UPDATE misuse_steps SET at = now()`, `DELETE FROM misuse_steps`, `TRUNCATE misuse_steps`} {
		if _, err := e.pool.Exec(t.Context(), sql); err == nil || !strings.Contains(err.Error(), "only added to") {
			t.Errorf("%s: %v", sql, err)
		}
	}

	// Ninety days after the end nobody can be found in it any more. An open one keeps everything.
	later := func(ago string) store.Misuse {
		t.Helper()
		if _, err := e.pool.Exec(t.Context(), `UPDATE misuse_reports SET ended_at = now() - $1::interval WHERE ended_at IS NOT NULL`, ago); err != nil {
			t.Fatal(err)
		}
		if err := e.st.PurgeMisuse(t.Context()); err != nil {
			t.Fatal(err)
		}
		return read(first)
	}
	if one := later("89 days"); one.Mail == "" || one.Says == "" || one.Address == "" || one.Steps[1].Note == "" {
		t.Errorf("too early: %+v", one)
	}
	if one := later("91 days"); one.Mail != "" || one.Says != "" || one.Address != "" || one.Port != nil || one.Steps[1].Note != "" || one.Steps[3].Note != "" ||
		*one.Steps[1].Machine != machine || one.EndedHow != "answered" {
		t.Errorf("after 91 days: %+v", one)
	}
	if one := read(second); one.Says == "" {
		t.Error("the words of an open report are gone")
	}

	// After a year nothing says any more who was stopped, and before it nobody can take that out.
	stopped := func() (n int) {
		t.Helper()
		if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM misuse_steps WHERE workspace_id IS NOT NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	young := stopped()
	if _, err := e.pool.Exec(t.Context(), `UPDATE misuse_steps SET workspace_id = NULL WHERE workspace_id IS NOT NULL`); err == nil || young == 0 {
		t.Errorf("who was stopped could be taken out: %v, of %d", err, young)
	}
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO misuse_steps (report_id, at, by, what, note, workspace_id) VALUES ($1, now() - interval '366 days', $2, 'vpn', 'open for long', $2)`, second[1:], e.ann); err != nil {
		t.Fatal(err)
	}
	if err := e.st.PurgeMisuse(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := stopped(); n != young {
		t.Errorf("%d steps say who was stopped, want the %d of this year", n, young)
	}
	if one := read(second); !slices.ContainsFunc(one.Steps, func(s store.MisuseStep) bool { return s.Note == "open for long" && s.Customer == nil }) {
		t.Errorf("more is gone than who it was: %+v", one.Steps)
	}

	// Whoever told us and has no account can be forgotten at once, also after the end.
	third := note(201, "id")
	call("POST", third+"/end", why(`"how":"nothing",`), 204, "")
	call("POST", third+"/forget", `{}`, 400, "by")
	call("POST", third+"/forget", `{`+by+`}`, 204, "")
	if one := read(third); one.Mail != "" || one.Says != "" || one.Address == "" || one.Steps[1].Note != "" || !slices.Equal(one.Did, []string{"nothing", "forgotten"}) {
		t.Errorf("forgotten: %+v", one)
	}
}
