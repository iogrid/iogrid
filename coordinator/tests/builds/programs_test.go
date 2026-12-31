//go:build integration

package builds

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Two copies of a customer's own program (docs/adr/0014) from the order to both balances, with the real services.
// The computers are played by the test: they ask and report as docs/contracts/programs-v1.md says. So each of them
// can have an address of its own. walk_test.go goes the whole way with the real iogridd.

// someImage is small, for every processor, and in a registry that everybody can read. The order asks there.
const someImage = "registry.k8s.io/pause:3.10"

// programMinute is what one copy of the smallest program that stays costs.
const programMinute = grid / 500

// computer is one that gives work to programs. home is the address that its requests come from.
type computer struct {
	*mac
	home string
}

// ask sends what a computer sends, from its home.
func (c *computer) ask(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, c.w.workloads.url()+"/v1/providers/"+c.id+"/assigned-workloads"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.cred)
	req.Header.Set("X-Forwarded-For", c.home)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

type runOnComputer struct {
	AttemptID string `json:"attempt_id"`
	RunID     string `json:"run_id"`
	ProgramID string `json:"program_id"`
	Copy      int
	Image     string
	Processor string
	Arguments []string
	Settings  map[string]string
}

// polls asks for work once. Without any the answer takes a while.
func (c *computer) polls(t *testing.T, query string) []runOnComputer {
	t.Helper()
	code, body := c.ask(t, "GET", "?"+query, "")
	var got struct{ Assignments []runOnComputer }
	if err := json.Unmarshal([]byte(body), &got); code != 200 || err != nil {
		t.Fatalf("poll: %d %s", code, body)
	}
	return got.Assignments
}

const takesPrograms = "protocol=2&platforms=program&processor=amd64&program_guard=1&program_cpus=4&program_memory_mib=8192&program_disk_mib=40000"

// stays lets the computer go on asking, as a real one does all the time, until the test ends.
func (c *computer) stays(t *testing.T) {
	ctx := t.Context()
	go func() {
		for ctx.Err() == nil {
			req, err := http.NewRequestWithContext(ctx, "GET", c.w.workloads.url()+"/v1/providers/"+c.id+"/assigned-workloads?"+takesPrograms, nil)
			if err != nil {
				return
			}
			req.Header.Set("Authorization", "Bearer "+c.cred)
			req.Header.Set("X-Forwarded-For", c.home)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			time.Sleep(time.Second)
		}
	}()
}

// gets polls until there is a run for it.
func (c *computer) gets(t *testing.T) runOnComputer {
	t.Helper()
	return c.getsWith(t, takesPrograms)
}

func (c *computer) getsWith(t *testing.T, query string) (r runOnComputer) {
	t.Helper()
	eventually(t, "a run for the computer", func() bool {
		got := c.polls(t, query)
		if len(got) == 1 {
			r = got[0]
		}
		return len(got) == 1
	})
	return r
}

func (c *computer) reports(t *testing.T, r runOnComputer, body string) {
	t.Helper()
	if code, answer := c.ask(t, "POST", "/"+r.AttemptID+"/status", body); code/100 != 2 {
		t.Fatalf("report %s: %d %s", body, code, answer)
	}
}

func (c *computer) isReady(t *testing.T, r runOnComputer) {
	t.Helper()
	for _, stage := range []string{"fetching", "starting", "ready"} {
		c.reports(t, r, `{"status":"running","stage":"`+stage+`"}`)
	}
}

type programView struct {
	ID, State, Reason string
	Charged           string `json:"grid_charged"`
	Copies            []struct {
		State  string
		Reason string
		Runs   int
	}
}

func (w *world) programs(t *testing.T, method, path, body string, want int) programView {
	t.Helper()
	return w.programsBy(t, w.apiKey, method, path, body, want)
}

func (w *world) programsBy(t *testing.T, key, method, path, body string, want int) (p programView) {
	t.Helper()
	code, answer := call(t, w.client, method, w.front.build+"/v1/programs"+path, key, body)
	for end := time.Now().Add(time.Minute); strings.Contains(answer, "registry_unavailable") && time.Now().Before(end); {
		time.Sleep(5 * time.Second)
		code, answer = call(t, w.client, method, w.front.build+"/v1/programs"+path, key, body)
	}
	if err := json.Unmarshal([]byte(answer), &p); code != want || err != nil {
		t.Fatalf("%s /v1/programs%s: %d %s", method, path, code, answer)
	}
	return p
}

// readySince says that a run was ready so long ago, and has answered since then if it has a port. The first hold of one
// that stays comes soon after its first answer, and only then it can be long ago.
func (w *world) readySince(t *testing.T, run string, ago time.Duration) {
	t.Helper()
	if _, err := w.workloads.db.Exec(t.Context(), `UPDATE workloads SET started_at = now() - $2::interval WHERE labels->>'build_id' = $1`, run, ago); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a moment in which nobody looks at the run", func() bool {
		tag, err := w.gateway.db.Exec(context.Background(), `UPDATE program_runs r SET ready_at = now() - $2::interval, poked = true,
			       answers_from = CASE WHEN p.port > 0 THEN now() - $2::interval END
			  FROM programs p WHERE r.id = $1 AND p.id = r.program_id AND r.ready_at IS NOT NULL AND r.busy_until IS NULL AND r.hold <> ''
			   AND (p.port = 0 OR r.answers_from IS NOT NULL)`, run, ago)
		if err != nil {
			t.Fatal(err)
		}
		return tag.RowsAffected() == 1
	})
}

// programs: two copies go to two homes of different owners, one home goes away and the copy comes again
// elsewhere. Every minute is paid once, 85 % of it to the owner of the computer that ran it. A computer whose
// ioGrid is of before this never hears of it.
func programs(t *testing.T, w *world) {
	// The present iogridd, which knows builds alone. It is marked as checked and asks all the time.
	old := w.mac(t, 2)
	old.trust(t)
	old.start(t)

	at := func(home string) *computer {
		c := &computer{w.mac(t, 1), home}
		c.trust(t) // because the program has settings
		c.agrees(t)
		return c
	}
	first, second, third := at("192.0.2.1"), at("192.0.2.2"), at("192.0.2.3")
	neighbour := at("192.0.2.2") // behind the same address as the second
	earned := map[*computer]int64{}
	for _, c := range []*computer{first, second, third} {
		earned[c] = w.earned(t, c.owner)
	}
	before := w.balance(t, w.apiKey)

	p := w.programs(t, "POST", "", `{"image":"`+someImage+`","stays":true,"copies":2,"arguments":["--fast"],"settings":{"WORD":"a secret"}}`, 201)
	if p.State != "waiting" || len(p.Copies) != 2 {
		t.Fatalf("ordered: %+v", p)
	}
	if got := (&computer{old, "192.0.2.9"}).polls(t, "protocol=2&platforms=ios,android&max_builds=2&memory_mib=65536"); len(got) != 0 {
		t.Fatalf("a computer that takes builds alone got %+v", got)
	}
	notAsked := &computer{w.mac(t, 1), "192.0.2.4"}
	notAsked.trust(t)
	if got := notAsked.polls(t, takesPrograms); len(got) != 0 {
		t.Fatalf("a computer whose owner has not agreed to it got %+v", got)
	}
	forBuilds := at("192.0.2.5")
	forBuilds.onlyBuilds(t)
	if got := forBuilds.polls(t, takesPrograms); len(got) != 0 {
		t.Fatalf("a computer that was paired for builds alone got %+v", got)
	}

	one, two := first.gets(t), second.gets(t)
	if one.Copy == two.Copy || one.ProgramID != p.ID || !strings.HasPrefix(one.Image, "registry.k8s.io/pause@sha256:") || one.Image != two.Image ||
		fmt.Sprint(one.Arguments, one.Settings) != "[--fast] map[WORD:a secret]" {
		t.Fatalf("the computers got %+v and %+v", one, two)
	}
	first.isReady(t, one)
	second.isReady(t, two)
	eventually(t, "both copies", func() bool {
		p = w.programs(t, "GET", "/"+p.ID, "", 200)
		return p.State == "ready" && p.Copies[0].State == "ready" && p.Copies[1].State == "ready"
	})
	second.stays(t)
	if code, body := second.ask(t, "POST", "/"+two.AttemptID+"/logs", `{"stream":"stdout","text":"hello from home\n","from":0}`); code/100 != 2 {
		t.Fatalf("log: %d %s", code, body)
	}
	eventually(t, "the log", func() bool {
		code, body := call(t, w.client, "GET", fmt.Sprintf("%s/v1/programs/%s/logs?copy=%d&from=0", w.front.build, p.ID, two.Copy), w.apiKey, "")
		return code == 200 && body == "hello from home\n"
	})

	// The first computer has run it for 3 minutes and 10 seconds, and nobody has heard of it for the last two.
	w.readySince(t, one.RunID, 3*time.Minute+10*time.Second)
	first.silent(t)
	// A queue that has just begun waits until it has watched for these two minutes itself.
	within(t, 3*time.Minute, "the copy to look for another computer", func() bool {
		p = w.programs(t, "GET", "/"+p.ID, "", 200)
		return p.State == "ready" && p.Copies[one.Copy-1].State == "waiting"
	})
	if got := neighbour.polls(t, takesPrograms); len(got) != 0 {
		t.Fatalf("both copies in one home: %+v", got)
	}
	again := third.gets(t)
	if again.Copy != one.Copy || again.RunID == one.RunID || again.Image != one.Image {
		t.Fatalf("the third computer got %+v after %+v", again, one)
	}
	third.isReady(t, again)
	w.costs(t, one.RunID, first, 2) // 69 seconds

	// The second one is in its twelfth minute: eleven full ones are paid with the next slice, while it runs.
	w.readySince(t, two.RunID, 11*time.Minute+10*time.Second)
	eventually(t, "the money of the second owner", func() bool { return w.earned(t, second.owner)-earned[second] == 11*programMinute*85/100 })
	if now := w.balance(t, w.apiKey); before.Balance-now.Balance != (2+11)*programMinute {
		t.Errorf("the customer has paid %d, want 13 minutes", before.Balance-now.Balance)
	}

	w.programs(t, "DELETE", "/"+p.ID, "", 202)
	eventually(t, "the end", func() bool {
		p = w.programs(t, "GET", "/"+p.ID, "", 200)
		return p.State == "stopped"
	})
	w.costs(t, two.RunID, second, 12)
	w.costs(t, again.RunID, third, 1)
	for c, minutes := range map[*computer]int64{first: 2, second: 12, third: 1} {
		if got := w.earned(t, c.owner) - earned[c]; got != minutes*programMinute*85/100 {
			t.Errorf("%s has earned %d, want %d minutes", c.home, got, minutes)
		}
	}
	eventually(t, "the rest of the credit", func() bool { return w.balance(t, w.apiKey).Available == before.Available-15*programMinute })
	if p = w.programs(t, "GET", "/"+p.ID, "", 200); p.Charged != "0.03" || p.Copies[one.Copy-1].Runs != 2 || p.Copies[two.Copy-1].Runs != 1 {
		t.Errorf("at the end the customer reads %+v", p)
	}
	if got := second.polls(t, takesPrograms+"&renews=true"); len(got) != 0 {
		t.Errorf("after the end the second computer got %+v", got)
	}

	var had int
	if err := w.workloads.db.QueryRow(t.Context(), `SELECT count(*) FROM workload_assignments WHERE provider_id = $1`, old.id).Scan(&had); err != nil || had != 0 {
		t.Errorf("the computer that takes builds alone had %d runs, %v", had, err)
	}
}

// programNobodyCanRun: each computer hands it back in the words of the ioGrid program. After three of them it is
// over, and has cost nothing. The order names no processor and its image is for both kinds, so both get it.
func programNobodyCanRun(t *testing.T, w *world) {
	before := w.balance(t, w.apiKey)
	p := w.programs(t, "POST", "", `{"image":"`+someImage+`","stays":true}`, 201)
	for i := range 3 {
		c := &computer{w.mac(t, 1), fmt.Sprintf("192.0.2.%d", 11+i)}
		c.agrees(t)
		chip := []string{"amd64", "arm64", "amd64"}[i]
		asks := strings.Replace(takesPrograms, "processor=amd64", "processor="+chip, 1)
		run := c.getsWith(t, asks)
		if run.ProgramID != p.ID || run.Processor != chip {
			t.Fatalf("computer %d got %+v", i, run)
		}
		c.reports(t, run, `{"status":"running","stage":"fetching"}`)
		c.reports(t, run, `{"status":"failed","exit_code":-1,"failure":"owner","retry":true}`)
		if got := c.polls(t, asks); len(got) != 0 {
			t.Fatalf("the computer that has handed it back got %+v", got)
		}
	}
	eventually(t, "the end", func() bool {
		p = w.programs(t, "GET", "/"+p.ID, "", 200)
		return p.State == "failed"
	})
	if p.Reason != "3 computers have tried it. Its computer gave it back." || p.Charged != "0" || p.Copies[0].Runs != 3 {
		t.Errorf("the customer reads %+v", p)
	}
	if now := w.balance(t, w.apiKey); now != before {
		t.Errorf("the balance was %+v and is %+v", before, now)
	}
}

// costs waits for the charge of a run, and compares it with what it has to be. A run that stays asks for its hold
// when it has answered. One that is stopped at that moment gets it at its end.
func (w *world) costs(t *testing.T, run string, by *computer, minutes int) {
	t.Helper()
	w.costsOf(t, w.customer, run, by, minutes)
}

func (w *world) costsOf(t *testing.T, orderer user, run string, by *computer, minutes int) {
	t.Helper()
	eventually(t, "the hold of a run", func() (held bool) {
		if err := w.billing.db.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM credit_hold WHERE build_id = $1)`, run).Scan(&held); err != nil {
			t.Fatal(err)
		}
		return held
	})
	var c charge
	eventually(t, "the charge of a run", func() bool { c = w.charge(t, run); return c.closed })
	amount := int64(minutes) * programMinute
	if want := (charge{closed: true, minutes: minutes, closes: 1, amount: amount, earned: amount * 85 / 100, mac: by.id, owner: by.owner.id, orderer: orderer.id}); c != want {
		t.Errorf("charge of %s = %+v, want %+v", run, c, want)
	}
}

// programsOfAnAccountThatGoes: somebody has a program in a workspace of their own and one in the team of the
// customer, and deletes the account. Both computers are paid, the keys of the closed workspace open nothing,
// and of what was ordered there nothing is left. The team reads why its program has ended. One with a port that has
// never answered goes as well, and has cost nothing.
func programsOfAnAccountThatGoes(t *testing.T, w *world) {
	w.grant(t, foreignWorkspace, 10*grid)
	begins := func(key, name, port, home string) (string, runOnComputer, *computer) {
		p := w.programsBy(t, key, "POST", "", `{"image":"`+someImage+`","stays":true,"name":"`+name+`"`+port+`}`, 201)
		c := &computer{w.mac(t, 1), home}
		c.agrees(t)
		run := c.gets(t)
		if run.ProgramID != p.ID {
			t.Fatalf("the computer got %+v", run)
		}
		c.isReady(t, run)
		return p.ID, run, c
	}
	runs := func(key, name, home string) (string, runOnComputer, *computer) {
		id, run, c := begins(key, name, "", home)
		w.readySince(t, run.RunID, 3*time.Minute+10*time.Second)
		return id, run, c
	}
	mine, first, one := runs(w.foreignKey, "a-name-of-mine", "192.0.2.21")
	team, second, two := runs(w.guestKey, "a-name-of-the-team", "192.0.2.22")
	_, unheard, three := begins(w.foreignKey, "a-name-of-mine-too", `,"port":8080`, "192.0.2.23")
	if code, _, refused := w.door(t, w.foreignKey, "GET", "/v1/programs/"+mine+"/http/", "", ""); refused == "invalid_api_key" {
		t.Fatalf("the key of an open workspace: %d %s", code, refused)
	}

	forget := func(service *service, what string) {
		t.Helper()
		if code, body := call(t, http.DefaultClient, "DELETE", service.url()+"/internal/v1/"+what, w.serviceToken, ""); code != http.StatusNoContent {
			t.Fatalf("%s: %s: %d %s", service.name, what, code, body)
		}
	}
	for range 2 { // gateway-bff does all of it once more after ten minutes
		forget(w.gateway, "workspaces/"+foreignWorkspace)
		forget(w.workloads, "workspaces/"+foreignWorkspace)
		forget(w.gateway, "people/"+w.foreigner.id)
		forget(w.workloads, "people/"+w.foreigner.id)
	}

	w.costsOf(t, w.foreigner, first.RunID, one, 4)
	w.costsOf(t, w.foreigner, second.RunID, two, 4)
	var cost, open int64
	if err := w.billing.db.QueryRow(t.Context(), `SELECT coalesce(sum(price * charged_minutes), 0)::bigint, count(*) FILTER (WHERE closed_at IS NULL) FROM credit_hold WHERE build_id = $1`, unheard.RunID).
		Scan(&cost, &open); err != nil || cost != 0 || open != 0 {
		t.Errorf("what never answered has cost %d, %d holds are open, %v", cost, open, err)
	}
	var left int64
	if err := w.billing.db.QueryRow(t.Context(), `SELECT available FROM credit_account WHERE workspace_id = $1 AND reserved = 0`, foreignWorkspace).Scan(&left); err != nil ||
		left != 10*grid-4*programMinute {
		t.Errorf("%d are left, %v", left, err)
	}
	if code, body := call(t, w.client, "GET", w.front.build+"/v1/programs", w.foreignKey, ""); code != http.StatusUnauthorized {
		t.Errorf("the key still reads: %d %s", code, body)
	}
	if code, _, refused := w.door(t, w.foreignKey, "GET", "/v1/programs/"+mine+"/http/", "", ""); code != http.StatusUnauthorized || refused != "invalid_api_key" {
		t.Errorf("the key at the door: %d %s", code, refused)
	}
	for what, q := range map[string]string{
		"build-gateway": `SELECT count(*) FROM programs p FULL JOIN program_runs r ON r.program_id = p.id WHERE p.workspace_id = $1 OR r.id = $2`,
		"workloads-svc": `SELECT count(*) FROM workloads WHERE (workspace_id = $1 OR labels->>'build_id' = $2) AND (program_spec->>'Image' <> '' OR program_spec::text LIKE '%a-name-of-mine%')`,
	} {
		db := map[string]*service{"build-gateway": w.gateway, "workloads-svc": w.workloads}[what].db
		var n int
		if err := db.QueryRow(t.Context(), q, foreignWorkspace, first.RunID).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s still has %d of it, %v", what, n, err)
		}
	}
	if p := w.programs(t, "GET", "/"+team, "", 200); p.State != "stopped" || p.Reason != "Whoever ordered it has deleted the account." || p.Copies[0].Runs != 1 {
		t.Errorf("the team reads %+v", p)
	}
	for _, c := range []*computer{one, two, three} {
		if got := c.polls(t, takesPrograms+"&renews=true"); len(got) != 0 {
			t.Errorf("the computer still has %+v", got)
		}
	}
}
