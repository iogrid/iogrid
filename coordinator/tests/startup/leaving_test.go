//go:build integration

package startup

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestAnAccountIsGoneForGood goes the whole way with the real programs: a colleague comes into a
// team and is taken out again, and the owner deletes the account. Afterwards no database of any
// service has a word of them.
func TestAnAccountIsGoneForGood(t *testing.T) {
	t.Parallel()
	a := startAll(t, newWorld(t), "leaving")
	identity, bff := a.runs["identity-svc"], a.runs["gateway-bff"]
	mail := func(id string) string { return id + "@example.org" }

	// as asks gateway-bff for a person who has just signed in.
	as := func(person, method, path, body string, want int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, "http://"+bff.health+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for name, value := range map[string]string{"Authorization": "Bearer " + identity.value["IOGRID_SERVICE_TOKEN"], "Content-Type": "application/json",
			"X-Iogrid-User-Id": person, "X-Iogrid-User-Email": mail(person), "X-Iogrid-Signed-In-At": time.Now().UTC().Format(time.RFC3339)} {
			req.Header.Set(name, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		answer, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, resp.StatusCode, want, answer)
		}
		return answer
	}
	into := func(answer []byte, to any) {
		t.Helper()
		if err := json.Unmarshal(answer, to); err != nil {
			t.Fatalf("%v: %s", err, answer)
		}
	}
	key := func(person string) string {
		t.Helper()
		var made struct{ Plaintext string }
		into(as(person, "POST", "/api/v1/customer/api-keys", `{"workspace_id":"`+somebody+`","label":"mark-of-a-key"}`, 201), &made)
		return made.Plaintext
	}
	opens := func(key string) bool {
		t.Helper()
		_, answer := a.ask(t, call{service: "billing-svc", method: "POST", path: "/iogrid.billing.v1.ApiKeyService/ValidateApiKey", body: `{"apiKey":"` + key + `"}`})
		var said struct{ Valid bool }
		if err := json.NewDecoder(strings.NewReader(answer)).Decode(&said); err != nil { // the headers come after it
			t.Fatalf("%v: %s", err, answer)
		}
		return said.Valid
	}
	// traces names every table of every service in which a row has one of the words.
	databases := slices.DeleteFunc(slices.Collect(func(yield func(string) bool) {
		for name := range a.runs {
			if !yield(name) {
				return
			}
		}
	}), func(name string) bool { return a.runs[name].db == nil })
	traces := func(words ...string) (found []string) {
		t.Helper()
		for _, name := range databases {
			for _, row := range a.runs[name].query(t, `SELECT format('%I.%I', schemaname, tablename) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')`) {
				for _, word := range words {
					if n := a.runs[name].query(t, fmt.Sprintf(`SELECT count(*) FROM %s r WHERE r::text ILIKE '%%' || $1 || '%%'`, row[0]), word)[0][0].(int64); n > 0 {
						found = append(found, fmt.Sprintf("%s %s: %d rows with %s", name, row[0], n, word))
					}
				}
			}
		}
		return found
	}

	for _, id := range []string{somebody, other} {
		identity.query(t, `INSERT INTO identifiers (user_id, kind, email, verified) VALUES ($1, 'magic_link', $2, true)`, id, mail(id))
	}
	identity.query(t, `UPDATE workspaces SET name = 'mark-of-a-workspace' WHERE id = $1`, somebody)
	a.runs["providers-svc"].query(t, `UPDATE providers SET display_name = 'mark-of-a-computer' WHERE id = $1`, somebody)

	// A colleague comes in, makes a key, and is taken out: the key ends in the same call.
	team := "/api/v1/workspaces/" + somebody
	as(somebody, "POST", team+"/invitations", `{"user_email":"`+mail(other)+`","role":"ADMIN"}`, 201)
	var asked struct{ Invitations []struct{ ID string } }
	into(as(other, "GET", "/api/v1/invitations", "", 200), &asked)
	if len(asked.Invitations) != 1 {
		t.Fatalf("the colleague was asked %d times", len(asked.Invitations))
	}
	as(other, "POST", "/api/v1/invitations/"+asked.Invitations[0].ID, "", 204)
	theirs, own := key(other), key(somebody)
	if !opens(theirs) || !opens(own) {
		t.Fatal("a key opens nothing, so this proves nothing")
	}
	if answer := as(somebody, "POST", "/api/v1/me/leaving", `{"gives_up":"0"}`, 409); !strings.Contains(string(answer), "others_in_team") {
		t.Fatalf("others are in the team: %s", answer)
	}
	as(somebody, "DELETE", team+"/members/"+other, "", 204)
	if opens(theirs) || !opens(own) {
		t.Fatal("the key of the colleague ends, and only that one")
	}
	as(other, "GET", team, "", 403)

	// The owner asks, changes their mind, and asks again.
	as(somebody, "POST", "/api/v1/me/leaving", `{"gives_up":"0"}`, 201)
	as(somebody, "DELETE", "/api/v1/me/leaving", "", 204)
	as(somebody, "POST", "/api/v1/me/leaving", `{"gives_up":"0"}`, 201)
	if !opens(own) {
		t.Fatal("nothing changes for seven days")
	}
	marks := []string{mail(somebody), "mark-of-a-workspace", "mark-of-a-computer", "mark-of-a-key"}
	for _, mark := range marks {
		if len(traces(mark)) == 0 {
			t.Fatalf("%s stands nowhere, so this proves nothing", mark)
		}
	}

	// round lets the time come, and gateway-bff look: it does when it starts.
	round := func(until string) {
		t.Helper()
		bff.stop(t)
		identity.query(t, `UPDATE leavings SET ends_at = now() - interval '1 minute', next_at = now() - interval '1 minute'`)
		bff.start(t, "gateway-bff")
		bff.ready(t)
		for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			if len(identity.query(t, `SELECT 1 FROM leavings WHERE `+until)) == 0 {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("still there: %v\n%s", identity.query(t, `SELECT held, begun_at, erased_at FROM leavings`), &bff.out)
			}
		}
	}
	round("erased_at IS NULL")
	if opens(own) {
		t.Error("the key of an account that is gone")
	}
	if found := traces(marks...); len(found) > 0 {
		t.Errorf("still known:\n%s", strings.Join(found, "\n"))
	}
	if n := len(a.runs["providers-svc"].query(t, `SELECT 1 FROM providers WHERE owner_user_id = $1 AND removed_at IS NULL`, somebody)); n > 0 {
		t.Errorf("%d computers still work for them", n)
	}
	if n := len(a.runs["build-gateway"].query(t, `SELECT 1 FROM build_gateway_closed_workspaces WHERE workspace_id = $1`, somebody)); n != 1 {
		t.Error("the workspace is still open for builds and phones")
	}
	if len(traces(mail(other))) == 0 {
		t.Error("the colleague is gone too")
	}
	round("true") // the last look, and nothing is left of the wish itself
}
