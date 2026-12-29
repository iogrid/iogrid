//go:build integration

package builds

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The whole way of a customer's program (docs/adr/0014) with the real programs at both ends: the tool orders it,
// a real iogridd takes it and opens its line, the pages and the door reach it, and its computer vanishes. Only the
// place on the computer is made up (daemon/crates/workload-program/src/made_up.rs): the real one needs root, and
// daemon/crates/workload-program/tests/real-linux.sh proves it.

// aiUnit is the least that a call for AI costs.
const aiUnit = grid / 1000

// pc is the computer of somebody who has said yes to programs, and to nothing else.
func (w *world) pc(t *testing.T) *mac {
	t.Helper()
	m := &mac{w: w, dir: t.TempDir(), owner: w.user(t)}
	if err := os.Mkdir(filepath.Join(m.dir, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.pair(t)
	m.run(t, "configure", "--programs", "true")
	m.settle(t)
	m.agrees(t)
	return m
}

// agrees: its owner says yes on the website to the terms that name programs of others and AI.
func (m *mac) agrees(t *testing.T) {
	t.Helper()
	const version = "2026-12-28"
	if code, body := m.w.website(t, m.owner, "POST", "/provide/terms", `{"version":"`+version+`","yes":true}`); code != 204 {
		t.Fatalf("yes to the terms: %d %s", code, body)
	}
	var mine struct {
		Terms struct{ Accepted, Answered string }
	}
	m.w.page(t, m.owner, "GET", "/provide/dashboard", 200, &mine)
	if mine.Terms.Accepted != version || mine.Terms.Answered != version {
		t.Fatalf("after a yes the website reads %+v", mine.Terms)
	}
}

// alone says that the computers of the parts before this one have been gone for days. They all ended in the same second,
// and the queue would take that for an outage of ours: for ten minutes no program would leave its computer.
func (w *world) alone(t *testing.T) {
	t.Helper()
	if _, err := w.workloads.db.Exec(t.Context(), `UPDATE build_macs SET last_poll_at = last_poll_at - interval '2 days',
		program_poll_at = program_poll_at - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
}

// silent says that nobody has heard of this computer for two minutes.
func (m *mac) silent(t *testing.T) {
	t.Helper()
	for _, sql := range []string{`UPDATE workload_assignments SET last_seen_at = now() - interval '121 seconds' WHERE provider_id = $1`,
		`UPDATE build_macs SET last_poll_at = now() - interval '121 seconds' WHERE provider_id = $1`} {
		if _, err := m.w.workloads.db.Exec(t.Context(), sql, m.id); err != nil {
			t.Fatal(err)
		}
	}
}

// runsOn returns the run of a program that is ready, and the computer that has it.
func (w *world) runsOn(t *testing.T, program string) (run, computer string) {
	t.Helper()
	if err := w.gateway.db.QueryRow(t.Context(), `SELECT id, provider_id FROM program_runs WHERE program_id = $1 AND state = 'ready' AND ended_at IS NULL`,
		program).Scan(&run, &computer); err != nil {
		t.Fatalf("the run of %s: %v", program, err)
	}
	return run, computer
}

// door sends a request to build.iogrid.org with a key. refused is what the door says instead of the program.
func (w *world) door(t *testing.T, key, method, path, contentType, body string) (code int, answer, refused string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, w.front.build+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", contentType)
	resp, err := w.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw), resp.Header.Get("Iogrid-Error")
}

// page is what a page of the website gets for somebody who is signed in: the website says who he is.
func (w *world) page(t *testing.T, who user, method, path string, want int, into any) {
	t.Helper()
	code, body := w.website(t, who, method, path, "")
	if err := json.Unmarshal([]byte(body), into); code != want || err != nil {
		t.Fatalf("%s %s: %d, %v", method, path, code, err)
	}
}

// website is a call as the website sends it for somebody who is signed in.
func (w *world) website(t *testing.T, who user, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, w.pages.url()+"/api/v1"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+w.serviceToken)
	req.Header.Set("X-Iogrid-User-Id", who.id)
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

// runningNow is what an owner reads of something that runs on his computer.
type runningNow struct {
	Run      string `json:"build_id"`
	Computer string `json:"provider_id"`
	Program  bool
	Minutes  int
	Charged  int64 `json:",string"`
}

func (w *world) running(t *testing.T, owner user) []runningNow {
	t.Helper()
	var mine struct{ Running []runningNow }
	w.page(t, owner, "GET", "/provide/dashboard", 200, &mine)
	return mine.Running
}

// wholeWay: a customer orders with the tool. His pages show the program and the door leads to it. Its computer
// vanishes, another one takes over, and all three balances are right.
func wholeWay(t *testing.T, w *world) {
	w.alone(t)
	tool := func(args ...string) *tool {
		return w.program(t, t.TempDir(), nil, filepath.Join(w.bin, "iogrid"), args...)
	}
	first := w.pc(t)
	first.start(t)
	before := w.balance(t, w.apiKey)

	up := tool("up", someImage, "--port", "8080", "--ready", "/health", "--name", "echo")
	up.exits(t, 0)
	id := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(up.log.String()), "https://build.iogrid.org/v1/programs/"), "/http/")
	if len(id) != 32 || !strings.Contains(up.say.String(), "is ready") {
		t.Fatalf("the tool prints %q and says %q", up.log.String(), up.say.String())
	}
	run, on := w.runsOn(t, id)
	if on != first.id {
		t.Fatalf("it runs on %s, want %s", on, first.id)
	}

	// What he sees on the website, and nobody else does.
	one := "/customer/programs/" + id + "?workspace_id=" + workspace
	var p programView
	if w.page(t, w.customer, "GET", one, 200, &p); p.State != "ready" || len(p.Copies) != 1 {
		t.Errorf("the page of the program: %+v", p)
	}
	var list struct{ Programs []programView }
	if w.page(t, w.customer, "GET", "/customer/programs?workspace_id="+workspace, 200, &list); len(list.Programs) == 0 || list.Programs[0].ID != id {
		t.Errorf("the page of all programs: %+v", list)
	}
	var no struct{ Error any }
	w.page(t, w.foreigner, "GET", one, 404, &no)

	reaches := func(what string) bool {
		code, answer, refused := w.door(t, w.apiKey, "POST", "/v1/programs/"+id+"/http/a/b?c=d", "text/plain", what)
		if code == 200 && (answer != "POST /a/b?c=d\n"+what || refused != "") {
			t.Fatalf("the door brings %q %s", answer, refused)
		}
		return code == 200
	}
	if !reaches("hello") {
		t.Fatal("the door does not reach a program that is ready")
	}
	if code, _, refused := w.door(t, w.foreignKey, "GET", "/v1/programs/"+id+"/http/", "", ""); code != 404 || refused != "not_found" {
		t.Errorf("somebody else gets %d %s", code, refused)
	}
	eventually(t, "the log, by the tool", func() bool {
		logs := tool("logs", "echo")
		logs.exits(t, 0)
		log := logs.log.String()
		return strings.HasPrefix(log, "started\n") && strings.Contains(log, "\nPOST /a/b?c=d\n")
	})

	// It has run for 3 minutes and 10 seconds when somebody pulls the plug, and nobody has heard of the computer in
	// the last two of them.
	w.readySince(t, run, 3*time.Minute+10*time.Second)
	if now := w.running(t, first.owner); len(now) != 1 || now[0] != (runningNow{run, first.id, true, 4, 4 * programMinute}) {
		t.Errorf("the owner of the computer sees %+v", now)
	}
	first.switchOff()
	within(t, 10*time.Second, "the door to notice", func() bool {
		code, _, refused := w.door(t, w.apiKey, "GET", "/v1/programs/"+id+"/http/", "", "")
		return code == 503 && refused == "computer_gone"
	})
	second := w.pc(t)
	second.start(t)
	first.silent(t)
	within(t, 3*time.Minute, "the other computer to take over", func() bool { return reaches("again") })
	next, on := w.runsOn(t, id)
	if on != second.id || next == run {
		t.Fatalf("it goes on as %s on %s, want %s", next, on, second.id)
	}
	if w.page(t, w.customer, "GET", one, 200, &p); p.State != "ready" || p.Copies[0].Runs != 2 {
		t.Errorf("after that the page says %+v", p)
	}

	// He stops it on the website in the second minute of the second computer.
	w.readySince(t, next, 70*time.Second)
	w.page(t, w.customer, "DELETE", one, 202, &p)
	w.costs(t, run, &computer{mac: first}, 2) // 69 seconds
	w.costs(t, next, &computer{mac: second}, 2)
	for _, m := range []*mac{first, second} {
		if got := w.earned(t, m.owner); got != 2*programMinute*85/100 {
			t.Errorf("the owner of %s has earned %d, want two minutes", m.id, got)
		}
	}
	eventually(t, "the balance of the customer", func() bool {
		now := w.balance(t, w.apiKey)
		return now.Reserved == before.Reserved && now.Balance == before.Balance-4*programMinute
	})
	var books struct {
		Lines []struct {
			Kind    string
			Amount  int64 `json:"amount,string"`
			Minutes int
			Program bool
		}
	}
	w.page(t, w.customer, "GET", "/customer/billing/balance?workspace_id="+workspace, 200, &books)
	for i := range 2 {
		if l := books.Lines[i]; l.Kind != "close" || !l.Program || l.Minutes != 2 || l.Amount != -2*programMinute {
			t.Errorf("line %d of his balance is %+v", i, l)
		}
	}
	if code, _, refused := w.door(t, w.apiKey, "GET", "/v1/programs/"+id+"/http/", "", ""); code != 503 || refused != "not_ready" {
		t.Errorf("after the end the door says %d %s", code, refused)
	}
	ls := tool("ls", "--all")
	ls.exits(t, 0)
	if line := ls.log.String(); !strings.Contains(line, id[:8]) || !strings.Contains(line, "stopped") || !strings.Contains(line, "0.008") {
		t.Errorf("the tool lists %q", line)
	}
}

// wholeWayAI: the same for the door for AI. The model is one of ioGrid's own programs on a computer that ioGrid has
// checked, and a customer pays for the answers alone.
func wholeWayAI(t *testing.T, w *world) {
	w.alone(t)
	first := w.pc(t)
	first.trust(t)
	first.start(t)
	chat := `{"model":"gpt-oss-20b","messages":[{"role":"user","content":"one two"}]}`
	if code, answer, _ := w.door(t, w.apiKey, "POST", "/v1/ai/chat/completions", "application/json", chat); code != 503 {
		t.Fatalf("before it is switched on the door for AI says %d %s", code, answer)
	}
	p := w.programsBy(t, w.ownKey, "POST", "", `{"image":"`+someImage+`","stays":true,"port":8080,"ready":"/health","checked":true}`, 201)

	// The new version of program-gateway knows the models, and the computers of one customer. They come to it by themselves.
	second := w.pc(t)
	w.lines.kill()
	w.lines.env = append(w.lines.env, "PROGRAM_GATEWAY_AI=on", "PROGRAM_GATEWAY_AI_WORKSPACE="+ownWorkspace,
		"PROGRAM_GATEWAY_AI_MODELS=gpt-oss-20b="+p.ID+" whisper-large-v3-turbo="+p.ID, "PROGRAM_GATEWAY_AI_ONLY_ON="+workspace+"="+first.id+","+second.id)
	w.lines.start(t, w.bin)

	before := w.balance(t, w.apiKey)
	answers := func() bool {
		code, answer, _ := w.door(t, w.apiKey, "POST", "/v1/ai/chat/completions", "application/json", chat)
		var said struct {
			Choices []struct{ Message struct{ Content string } }
		}
		if code != 200 {
			return false
		}
		if err := json.Unmarshal([]byte(answer), &said); err != nil || len(said.Choices) != 1 || said.Choices[0].Message.Content != "one two" {
			t.Fatalf("an answer: %s", answer)
		}
		return true
	}
	eventually(t, "the first answer", answers) // 1,200 tokens in and 300 out: 4 units
	if _, on := w.runsOn(t, p.ID); on != first.id {
		t.Fatalf("the model is on %s, want %s", on, first.id)
	}
	// The computer is ready, and still nobody else's words go there: no setting names it for them.
	for whose, key := range map[string]string{"somebody else": w.foreignKey, "ioGrid itself": w.ownKey} {
		if code, answer, _ := w.door(t, key, "POST", "/v1/ai/chat/completions", "application/json", chat); code != 503 || !strings.Contains(answer, "model_not_ready") {
			t.Errorf("%s: %d %s", whose, code, answer)
		}
	}
	code, answer, _ := w.door(t, w.apiKey, "POST", "/v1/ai/chat/completions", "application/json", strings.Replace(chat, "{", `{"stream":true,`, 1))
	if code != 200 || strings.Count(answer, `"content":`) != 2 || !strings.HasSuffix(answer, "data: [DONE]\n\n") {
		t.Errorf("a stream: %d %s", code, answer)
	}
	var form bytes.Buffer
	fields := multipart.NewWriter(&form)
	_ = fields.WriteField("model", "whisper-large-v3-turbo") // a buffer takes everything
	sound, _ := fields.CreateFormFile("file", "a.mp3")
	_, _ = sound.Write(bytes.Repeat([]byte("sound"), 5000))
	_ = fields.Close()
	code, answer, _ = w.door(t, w.apiKey, "POST", "/v1/ai/audio/transcriptions", fields.FormDataContentType(), form.String())
	if code != 200 || !strings.Contains(answer, `"hello there"`) {
		t.Errorf("a transcript: %d %s", code, answer)
	}
	used := func(units int64) {
		t.Helper()
		eventually(t, fmt.Sprintf("a balance with %d units less", units), func() bool { return w.balance(t, w.apiKey).Balance == before.Balance-units*aiUnit })
	}
	used(4 + 4 + 5) // and 14 seconds of sound, which are a minute

	first.switchOff()
	within(t, 10*time.Second, "the door for AI to notice", func() bool {
		code, answer, _ := w.door(t, w.apiKey, "POST", "/v1/ai/chat/completions", "application/json", chat)
		return code == 503 && strings.Contains(answer, "model_not_ready")
	})
	second.trust(t)
	second.start(t)
	first.silent(t)
	within(t, 3*time.Minute, "the other computer to answer", answers)
	if _, on := w.runsOn(t, p.ID); on != second.id {
		t.Fatalf("the model is on %s, want %s", on, second.id)
	}
	used(13 + 4) // a call that nobody answered costs nothing

	// Ten minutes without a call, and it is in the books of both.
	if _, err := w.billing.db.Exec(t.Context(), `UPDATE ai_hold SET last_call_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	for m, units := range map[*mac]int64{first: 13, second: 4} {
		eventually(t, "the money of an owner", func() bool { return w.earned(t, m.owner) == units*aiUnit*85/100 })
	}
	used(17)
	if now := w.balance(t, w.apiKey); now.Reserved != before.Reserved {
		t.Errorf("%d are still held, want %d", now.Reserved, before.Reserved)
	}
	w.programsBy(t, w.ownKey, "DELETE", "/"+p.ID, "", 202)
	eventually(t, "the end", func() bool { return w.programsBy(t, w.ownKey, "GET", "/"+p.ID, "", 200).State == "stopped" })
	var paid int
	if err := w.billing.db.QueryRow(t.Context(), `SELECT count(*) FROM credit_hold WHERE workspace_id = $1`, ownWorkspace).Scan(&paid); err != nil || paid != 0 {
		t.Errorf("ioGrid's own program has %d holds, %v", paid, err)
	}
}
