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

// people are somebody, who owns a workspace of the world, and other, who comes into its team, with
// the real programs around them.
type people struct {
	*all
	identity, bff *run
	databases     []string
}

func mailOf(person string) string { return person + "@example.org" }

func startPeople(t *testing.T, name string, before ...func(*all)) people {
	a := startAll(t, newWorld(t), name, before...)
	p := people{all: a, identity: a.runs["identity-svc"], bff: a.runs["gateway-bff"]}
	for name := range a.runs {
		if a.runs[name].db != nil {
			p.databases = append(p.databases, name)
		}
	}
	for _, id := range []string{somebody, other} {
		p.identity.query(t, `INSERT INTO identifiers (user_id, kind, email, verified) VALUES ($1, 'magic_link', $2, true)`, id, mailOf(id))
	}
	p.identity.query(t, `UPDATE workspaces SET name = 'mark-of-a-workspace' WHERE id = $1`, somebody)
	a.runs["providers-svc"].query(t, `UPDATE providers SET display_name = 'mark-of-a-computer' WHERE id = $1`, somebody)
	return p
}

// as asks gateway-bff for a person who has just signed in, and the administrator view for one of us.
func (p people) as(t *testing.T, person, method, path, body string, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+p.bff.health+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"Authorization": "Bearer " + p.identity.value["IOGRID_SERVICE_TOKEN"], "Content-Type": "application/json",
		"X-Iogrid-User-Id": person, "X-Iogrid-User-Email": mailOf(person), "X-Iogrid-Signed-In-At": time.Now().UTC().Format(time.RFC3339)} {
		req.Header.Set(name, value)
	}
	if strings.HasPrefix(path, "/api/v1/admin/") {
		req.Header.Set("X-Iogrid-User-Roles", "admin")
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

func into(t *testing.T, answer []byte, to any) {
	t.Helper()
	if err := json.Unmarshal(answer, to); err != nil {
		t.Fatalf("%v: %s", err, answer)
	}
}

// joins brings other into the team of somebody.
func (p people) joins(t *testing.T) {
	t.Helper()
	p.as(t, somebody, "POST", "/api/v1/workspaces/"+somebody+"/invitations", `{"user_email":"`+mailOf(other)+`","role":"ADMIN"}`, 201)
	var asked struct{ Invitations []struct{ ID string } }
	into(t, p.as(t, other, "GET", "/api/v1/invitations", "", 200), &asked)
	if len(asked.Invitations) != 1 {
		t.Fatalf("the colleague was asked %d times", len(asked.Invitations))
	}
	p.as(t, other, "POST", "/api/v1/invitations/"+asked.Invitations[0].ID, "", 204)
}

// key makes one for the workspace of somebody.
func (p people) key(t *testing.T, person string) string {
	t.Helper()
	var made struct{ Plaintext string }
	into(t, p.as(t, person, "POST", "/api/v1/customer/api-keys", `{"workspace_id":"`+somebody+`","label":"mark-of-a-key"}`, 201), &made)
	return made.Plaintext
}

func (p people) opens(t *testing.T, key string) bool {
	t.Helper()
	_, answer := p.ask(t, call{service: "billing-svc", method: "POST", path: "/iogrid.billing.v1.ApiKeyService/ValidateApiKey", body: `{"apiKey":"` + key + `"}`})
	var said struct{ Valid bool }
	if err := json.NewDecoder(strings.NewReader(answer)).Decode(&said); err != nil { // the headers come after it
		t.Fatalf("%v: %s", err, answer)
	}
	return said.Valid
}

// theyAsk is a request about the data of somebody that came by mail: other writes it down and does what it asks for.
func (p people) theyAsk(t *testing.T, kind, what, body string, want int) []byte {
	t.Helper()
	of := "/api/v1/admin/people/" + somebody + "/requests"
	var made struct{ ID string }
	into(t, p.as(t, other, "POST", of, `{"kind":"`+kind+`","arrived":"`+time.Now().UTC().Format(time.DateOnly)+`","reason":"It came from `+mailOf(somebody)+`"}`, 201), &made)
	return p.as(t, other, "POST", of+"/"+made.ID+"/"+what, body, want)
}

// traces names every table of every service in which a row has one of the words.
func (p people) traces(t *testing.T, words ...string) (found []string) {
	t.Helper()
	for _, name := range p.databases {
		for _, row := range p.runs[name].query(t, `SELECT format('%I.%I', schemaname, tablename) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')`) {
			for _, word := range words {
				if n := p.runs[name].query(t, fmt.Sprintf(`SELECT count(*) FROM %s r WHERE r::text ILIKE '%%' || $1 || '%%'`, row[0]), word)[0][0].(int64); n > 0 {
					found = append(found, fmt.Sprintf("%s %s: %d rows with %s", name, row[0], n, word))
				}
			}
		}
	}
	slices.Sort(found)
	return found
}

// round lets the time come, and gateway-bff look: it does when it starts.
func (p people) round(t *testing.T, until string) {
	t.Helper()
	p.bff.stop(t)
	p.identity.query(t, `UPDATE leavings SET ends_at = now() - interval '1 minute', next_at = now() - interval '1 minute'`)
	p.bff.start(t, "gateway-bff")
	p.bff.ready(t)
	for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if len(p.identity.query(t, `SELECT 1 FROM leavings WHERE `+until)) == 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("still there: %v\n%s", p.identity.query(t, `SELECT held, begun_at, erased_at FROM leavings`), &p.bff.out)
		}
	}
}

// TestAnAccountIsGoneForGood goes the whole way with the real programs: a colleague comes into a
// team and is taken out again, and the owner deletes the account. Afterwards no database of any
// service has a word of them.
func TestAnAccountIsGoneForGood(t *testing.T) {
	t.Parallel()
	p := startPeople(t, "leaving")
	team := "/api/v1/workspaces/" + somebody

	// A colleague comes in, makes a key, and is taken out: the key ends in the same call.
	p.joins(t)
	theirs, own := p.key(t, other), p.key(t, somebody)
	if !p.opens(t, theirs) || !p.opens(t, own) {
		t.Fatal("a key opens nothing, so this proves nothing")
	}
	if answer := p.as(t, somebody, "POST", "/api/v1/me/leaving", `{"gives_up":"0"}`, 409); !strings.Contains(string(answer), "others_in_team") {
		t.Fatalf("others are in the team: %s", answer)
	}
	p.as(t, somebody, "DELETE", team+"/members/"+other, "", 204)
	if p.opens(t, theirs) || !p.opens(t, own) {
		t.Fatal("the key of the colleague ends, and only that one")
	}
	p.as(t, other, "GET", team, "", 403)

	// The old call deletes nothing and names the new one.
	if answer := p.as(t, somebody, "DELETE", "/api/v1/me", "", 410); !strings.Contains(string(answer), "/api/v1/me/leaving") {
		t.Fatalf("the old call: %s", answer)
	}
	// They want to hear when something does not work.
	if status, answer := p.ask(t, call{service: "telemetry-svc", method: "POST", path: "/status/subscribe", body: `{"email":"` + mailOf(somebody) + `","services_filter":["web"]}`}); status != 202 {
		t.Fatalf("the status page: %d %s", status, answer)
	}

	// A program of theirs that is over. Here programs are switched off, as after a way back, and it goes all the same.
	p.runs["build-gateway"].query(t, `INSERT INTO programs (id, workspace_id, user_id, key_name, spec, port, state, ended_at)
		VALUES ('mark-of-a-program', $1, $1, 'k', '{}', 0, 'stopped', now())`, somebody)
	p.runs["build-gateway"].query(t, `INSERT INTO program_runs (id, program_id, copy, state, settled, ended_at) VALUES ('mark-of-a-program run', 'mark-of-a-program', 1, 'stopped', true, now())`)
	p.runs["build-gateway"].query(t, `INSERT INTO program_logs (run_id, begins, text) VALUES ('mark-of-a-program run', 0, 'it says')`)
	// What their computer has said about itself, and where it was.
	p.runs["providers-svc"].query(t, `INSERT INTO ai_computers (provider_id, version, said_at, report) VALUES ($1, '1', now(), '{"missing": ["mark-of-a-computer"]}')`, somebody)
	p.runs["workloads-svc"].query(t, `INSERT INTO build_macs (provider_id, owner_user_id, last_poll_at, address) VALUES ($1, $1, now(), 'mark-of-a-home')
		ON CONFLICT (provider_id) DO UPDATE SET owner_user_id = EXCLUDED.owner_user_id, address = EXCLUDED.address`, somebody)

	// They told us of a misuse once.
	p.as(t, other, "POST", "/api/v1/admin/misuse", `{"arrived":"`+time.Now().UTC().Format(time.DateOnly)+`","happened":"`+time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)+
		`","address":"203.0.113.9","mail":"`+mailOf(somebody)+`","says":"mark-of-a-report"}`, 201)

	// They write to us that they want to see what we have. The file has what each service keeps.
	marks := []string{mailOf(somebody), "mark-of-a-workspace", "mark-of-a-computer", "mark-of-a-key", "mark-of-a-program", "mark-of-a-home", "mark-of-a-report"}
	file := string(p.theyAsk(t, "see", "file", "{}", 200))
	for _, want := range append([]string{`"from":"telemetry-svc"`}, marks...) {
		if !strings.Contains(file, want) {
			t.Errorf("%s is not in the file:\n%s", want, file)
		}
	}

	// The owner deletes the account, changes their mind, and then writes to us that we do it.
	p.as(t, somebody, "POST", "/api/v1/me/leaving", `{"gives_up":"0"}`, 201)
	p.as(t, somebody, "DELETE", "/api/v1/me/leaving", "", 204)
	p.theyAsk(t, "erase", "erase", `{"gives_up":"0"}`, 201)
	if !p.opens(t, own) {
		t.Fatal("nothing changes for seven days")
	}
	for _, mark := range marks {
		if len(p.traces(t, mark)) == 0 {
			t.Fatalf("%s stands nowhere, so this proves nothing", mark)
		}
	}
	if found := strings.Join(p.traces(t, mailOf(somebody)), "\n"); !strings.Contains(found, "telemetry-svc ") {
		t.Fatalf("the status page does not know them, so this proves nothing:\n%s", found)
	}

	p.round(t, "erased_at IS NULL")
	if p.opens(t, own) {
		t.Error("the key of an account that is gone")
	}
	if found := p.traces(t, marks...); len(found) > 0 {
		t.Errorf("still known:\n%s", strings.Join(found, "\n"))
	}
	if n := len(p.runs["providers-svc"].query(t, `SELECT 1 FROM providers WHERE owner_user_id = $1 AND removed_at IS NULL`, somebody)); n > 0 {
		t.Errorf("%d computers still work for them", n)
	}
	if n := len(p.runs["build-gateway"].query(t, `SELECT 1 FROM build_gateway_closed_workspaces WHERE workspace_id = $1`, somebody)); n != 1 {
		t.Error("the workspace is still open for builds and phones")
	}
	if len(p.traces(t, mailOf(other))) == 0 {
		t.Error("the colleague is gone too")
	}
	p.round(t, "true") // the last look, and nothing is left of the wish itself
	asked := p.identity.query(t, `SELECT string_agg(wants || ' ' || ended_how, ', ' ORDER BY noted_at) FROM data_requests WHERE user_id = $1`, somebody)
	if want := "see erased, erase withdrawn, erase erased"; asked[0][0] != want {
		t.Errorf("what they asked is written down as %v, want %s", asked[0][0], want)
	}
}

// TestAColleagueIsGoneForGood deletes the account of somebody who works in the team of another: more
// keys than a list has, and a session that is still open afterwards. Nothing opens any more, and
// nothing is written for that number again.
func TestAColleagueIsGoneForGood(t *testing.T) {
	t.Parallel()
	p := startPeople(t, "colleague")
	p.joins(t)
	own := p.key(t, somebody)
	const many = 520 // the list of the keys of a workspace has 200, and one of all of them had 500
	for range many {
		p.key(t, other)
	}
	first := p.runs["billing-svc"]
	alive := func() int64 {
		return first.query(t, `SELECT count(*) FROM api_key WHERE workspace_id = $1 AND revoked_at IS NULL AND label = 'mark-of-a-key'`, somebody)[0][0].(int64)
	}
	if n := alive(); n != many+1 {
		t.Fatalf("%d keys, so this proves nothing", n)
	}

	// A program of theirs waits in the team, and programs are switched off, as after a way back. The deletion waits.
	programs := p.runs["build-gateway"]
	ends := func(want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "DELETE", "http://"+programs.health+"/internal/v1/people/"+other, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+p.identity.value["IOGRID_SERVICE_TOKEN"])
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil || resp.StatusCode != want {
			t.Errorf("what they had in the team ends: %d, want %d: %v", resp.StatusCode, want, err)
		}
	}
	programs.query(t, `INSERT INTO programs (id, workspace_id, user_id, key_name, spec, port, state)
		VALUES ('of the team', $1, $2, 'k', '{}', 0, 'waiting')`, somebody, other)
	programs.query(t, `INSERT INTO program_runs (id, program_id, copy, state) VALUES ('of the team run', 'of the team', 1, 'waiting')`)
	ends(503)
	programs.query(t, `UPDATE program_runs SET state = 'stopped', settled = true, ended_at = now() WHERE program_id = 'of the team'`)
	programs.query(t, `UPDATE programs SET state = 'stopped', ended_at = now() WHERE id = 'of the team'`)
	ends(204)

	p.as(t, other, "POST", "/api/v1/me/leaving", `{"gives_up":"900000000000000"}`, 201)
	p.round(t, "erased_at IS NULL")
	if n := alive(); n != 1 || !p.opens(t, own) {
		t.Errorf("%d keys are left, want the one of the owner alone", n)
	}
	if n := p.identity.query(t, `SELECT count(*) FROM key_makers WHERE user_id = $1`, other)[0][0].(int64); n != 0 {
		t.Errorf("%d keys are still written down for them", n)
	}

	// The session at the website, and one that was opened with the API, end with the account.
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/me", ""},
		{"POST", "/api/v1/provide/pairing-tokens", `{}`},
		{"PUT", "/api/v1/provide/payout-method", `{"kind":"FREE_VPN","destination_address":"` + mailOf(other) + `"}`},
		{"POST", "/api/v1/customer/api-keys", `{"workspace_id":"` + somebody + `","label":"mark-of-a-key"}`},
	} {
		if answer := p.as(t, other, c.method, c.path, c.body, 401); !strings.Contains(string(answer), "account_deleted") {
			t.Errorf("%s %s: %s", c.method, c.path, answer)
		}
	}
	p.round(t, "true")
	if found := p.traces(t, mailOf(other)); len(found) > 0 {
		t.Errorf("still known:\n%s", strings.Join(found, "\n"))
	}
	for name, sql := range map[string]string{"providers-svc": `SELECT count(*) FROM pairing_tokens WHERE owner_user_id = $1`, "billing-svc": `SELECT count(*) FROM payout_methods WHERE user_id = $1`} {
		if n := p.runs[name].query(t, sql, other)[0][0].(int64); n > 0 {
			t.Errorf("%s has %d new rows of an account that is gone for good", name, n)
		}
	}
}
