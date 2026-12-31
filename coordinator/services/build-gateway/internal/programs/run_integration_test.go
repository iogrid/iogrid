//go:build integration

package programs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

const (
	home     = "7a1d6c9e-0000-4000-8000-000000000001" // a workspace
	ours     = "7a1d6c9e-0000-4000-8000-000000000002" // one of ioGrid
	customer = "7a1d6c9e-0000-4000-8000-0000000000aa"
	stays    = credit.Grid / 500 // a minute of the smallest program that stays, 0.002 GRID
	ends     = credit.Grid / 50  // and of one that ends
	someKey  = "a key for tests with more than 32 characters"
)

// aQueue is workloads-svc with computers that the test moves. It keeps one run for each id, as the real one.
type aQueue struct {
	mu      sync.Mutex
	now     func() time.Time
	runs    map[string]*queued
	order   []string
	cancels int
	lose    func(step string) error // instead of the answer
	away    atomic.Bool
}

var errAway = errors.New("connection refused")

type queued struct {
	workloadclient.ProgramRun
	workloadclient.ProgramState
}

func (q *aQueue) lost(step string) error {
	if q.lose == nil {
		return nil
	}
	return q.lose(step)
}

func (q *aQueue) SubmitProgram(_ context.Context, r workloadclient.ProgramRun) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.runs[r.RunID] == nil {
		q.runs[r.RunID] = &queued{r, workloadclient.ProgramState{Status: "queued", Waits: "no computer is free"}}
		q.order = append(q.order, r.RunID)
	}
	return "w-" + r.RunID, q.lost("submit")
}

func (q *aQueue) LookupProgram(_ context.Context, id string) (workloadclient.ProgramState, error) {
	if q.away.Load() {
		return workloadclient.ProgramState{}, errAway
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	r := q.runs[id]
	if r == nil {
		return workloadclient.ProgramState{}, workloadclient.ErrUnknownBuild
	}
	return r.ProgramState, q.lost("lookup")
}

func final(status string) bool {
	return status != "queued" && status != "dispatched" && status != "running"
}

func (q *aQueue) Cancel(_ context.Context, id, _ string) error {
	if q.away.Load() {
		return errAway
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	switch r := q.runs[id]; {
	case r == nil:
		return workloadclient.ErrUnknownBuild
	case final(r.Status):
		return workloadclient.ErrAlreadyTerminal
	default:
		q.cancels++
		r.Status, r.FinishedAt = "cancelled", q.now()
		return q.lost("cancel")
	}
}

// ofCopy are the runs of a copy, the oldest first.
func (q *aQueue) ofCopy(program string, n int) (ids []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, id := range q.order {
		if r := q.runs[id]; r.Request.GetProgramId() == program && int(r.Request.GetCopy()) == n {
			ids = append(ids, id)
		}
	}
	return ids
}

type world struct {
	*testing.T
	pool   *pgxpool.Pool
	ledger *credittest.Ledger
	queue  *aQueue
	s      *Service
	images images

	mu     sync.Mutex
	at     time.Time
	owners map[string]string
	away   bool // providers-svc
	// line is what program-gateway sees: nil when it is away, else whether a run on this computer answers.
	line func(provider string) bool
}

// asks is what program-gateway does all the time (internal/door/asks.go).
func (w *world) asks() {
	w.Helper()
	w.mu.Lock()
	line := w.line
	w.mu.Unlock()
	if line == nil {
		return
	}
	tables := NewTables(w.pool)
	all, err := tables.Asked(w.Context())
	for _, r := range all {
		if line(r.ProviderID) {
			err = errors.Join(err, tables.Answered(w.Context(), r.ID, w.now()))
		} else {
			err = errors.Join(err, tables.Unanswered(w.Context(), r.ID, w.now()))
		}
	}
	if err != nil {
		w.Fatal(err)
	}
}

func (w *world) sees(line func(provider string) bool) {
	w.mu.Lock()
	w.line = line
	w.mu.Unlock()
}

type images func(image, processor string) (Image, error)

func (f images) Find(_ context.Context, image, processor string) (Image, error) {
	return f(image, processor)
}

func (w *world) now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.at
}

func (w *world) later(d time.Duration) {
	w.mu.Lock()
	w.at = w.at.Add(d)
	w.mu.Unlock()
}

func (w *world) owner(_ context.Context, provider string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.away {
		return "", errors.New("connection refused")
	}
	return w.owners[provider], nil
}

const pinned = "docker.io/library/app@sha256:0000000000000000000000000000000000000000000000000000000000000000"

func newWorld(t *testing.T) *world {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w := &world{T: t, pool: pool, ledger: credittest.New(), at: time.Now().Truncate(time.Second), owners: map[string]string{},
		line: func(string) bool { return true }}
	w.ledger.Clock(w.now)
	w.queue = &aQueue{now: w.now, runs: map[string]*queued{}}
	w.images = func(string, string) (Image, error) { return Image{Name: pinned, MiB: 5}, nil }
	w.ledger.Grant(home, 100*credit.Grid)
	w.s = w.service(Limits{})
	if err := store.NewPostgres(pool, nil).EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `TRUNCATE programs, build_gateway_closed_workspaces CASCADE`); err != nil {
		t.Fatal(err)
	}
	return w
}

// service is another pod on the same database.
func (w *world) service(l Limits) *Service {
	w.Helper()
	s, err := New(w.Context(), Options{Pool: w.pool, Queue: w.queue, Ledger: w.ledger, Owner: w.owner, Key: someKey, Limits: l, Ours: []string{ours}, Everybody: true,
		Images: images(func(i, p string) (Image, error) { return w.images(i, p) }),
		Base:   "https://programs.example", Logger: slog.New(slog.DiscardHandler), Now: w.now})
	if err != nil {
		w.Fatal(err)
	}
	return s
}

// pass lets the service look until nothing is due.
func (w *world) pass() {
	for range 100 {
		if w.s.Pass(w.Context()) == 0 {
			return
		}
	}
	w.Fatal("the service does not come to rest")
}

// goes lets time pass as it does: the service looks every few seconds.
func (w *world) goes(d time.Duration) {
	for ; d > 0; d -= 10 * time.Second {
		w.later(min(d, 10*time.Second))
		w.asks()
		w.pass()
	}
}

func me() Customer { return Customer{WorkspaceID: home, UserID: customer, KeyName: "key"} }

func (w *world) orders(o Order) *Program {
	w.Helper()
	p, fresh, err := w.s.Order(w.Context(), me(), "", o)
	if err != nil || !fresh {
		w.Fatalf("order: fresh %v, %v", fresh, err)
	}
	return p
}

func (w *world) program(id string) *Program {
	w.Helper()
	p, err := w.s.Get(w.Context(), home, id)
	if err != nil {
		w.Fatal(err)
	}
	return p
}

// newestRun of a copy.
func (w *world) newestRun(program string, n int) string {
	w.Helper()
	all := w.queue.ofCopy(program, n)
	if len(all) == 0 {
		w.Fatalf("copy %d is not in the queue", n)
	}
	return all[len(all)-1]
}

// says is news of the computer of a run.
func (w *world) says(run string, change func(*workloadclient.ProgramState)) {
	w.Helper()
	w.queue.mu.Lock()
	change(&w.queue.runs[run].ProgramState)
	w.queue.mu.Unlock()
	if err := w.s.poke(w.Context(), run); err != nil {
		w.Fatal(err)
	}
	w.pass()
}

// comesTo brings a run on a computer to a stage.
func (w *world) comesTo(run, provider, stage string) {
	w.Helper()
	w.mu.Lock()
	if w.owners[provider] == "" {
		w.owners[provider] = "owner of " + provider
	}
	w.mu.Unlock()
	w.says(run, func(st *workloadclient.ProgramState) {
		st.Status, st.Stage, st.ProviderID, st.Waits = "running", stage, provider, ""
		if stage == "" {
			st.Status = "dispatched"
		}
		if stage == "ready" {
			st.ReadyAt = w.now()
		}
	})
	if stage == "ready" {
		w.asks()
		if err := w.s.poke(w.Context(), run); err != nil {
			w.Fatal(err)
		}
		w.pass()
	}
}

func (w *world) ends(run, status, failure string, retry bool) {
	w.Helper()
	w.says(run, func(st *workloadclient.ProgramState) {
		st.Status, st.Failure, st.Retry, st.FinishedAt = status, failure, retry, w.now()
	})
}

func (w *world) isAt(p *Program, state State, copies ...State) {
	w.Helper()
	got := make([]State, len(p.Copies))
	for i, c := range p.Copies {
		got[i] = c.State
	}
	if p.State != state || fmt.Sprint(got) != fmt.Sprint(copies) {
		w.Fatalf("%s %v (%s), want %s %v", p.State, got, p.Reason, state, copies)
	}
}

// charged compares a run with what it has to cost: so many started minutes, all of them for the owner of its
// computer.
func (w *world) charged(run string, minutes int, price credit.Amount, owner string) {
	w.Helper()
	h := w.ledger.Hold(run)
	if h == nil {
		w.Fatal("no hold")
	}
	if h.Open || h.ChargedMinutes != minutes || h.Charged != price*credit.Amount(minutes) || h.EarnedBy(owner) != minutes {
		w.Fatalf("open %v, %d minutes, %s, %d for %s, want %d at %s", h.Open, h.ChargedMinutes, h.Charged, h.EarnedBy(owner), owner, minutes, price)
	}
}

func (w *world) quiet() {
	w.Helper()
	if a := w.ledger.Alarms(); len(a) > 0 {
		w.Fatalf("alarms: %v", a)
	}
	var open int
	if err := w.pool.QueryRow(w.Context(), `SELECT count(*) FROM program_runs WHERE ended_at IS NOT NULL AND NOT settled`).Scan(&open); err != nil || open != 0 {
		w.Fatalf("%d runs are over and not settled, %v", open, err)
	}
}

// Two copies, and the home of the first goes away in each state it can be in. The copy gets another home each
// time, the other copy sees nothing of it, and only the time in which it was ready is charged.
func TestAHomeThatGoesAwayInEachState(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true, Copies: 2, Port: 80, Settings: map[string]string{"PASSWORD": "very secret"}})
	w.isAt(p, Waiting, Waiting, Waiting)
	w.goes(time.Second)
	p = w.program(p.ID)
	if p.Copies[0].Reason != "No computer is free." || p.PerMinute != "0.004" || p.Charged != "0" || p.URL != "https://programs.example/v1/programs/"+p.ID+"/http/" {
		t.Fatalf("%+v", p)
	}
	second := w.newestRun(p.ID, 2)
	w.comesTo(second, "b", "ready")
	r := w.queue.runs[second]
	if r.Request.GetCopies() != 2 || r.Request.GetImage() != pinned || !r.Request.GetChecked() || fmt.Sprint(r.Request.GetEnvNames()) != "[*]" ||
		strings.Contains(r.Request.String(), "secret") || r.Income != int64(stays) {
		t.Fatalf("the queue got %+v", r)
	}

	stages := []string{"", "fetching", "starting", "ready"}
	for i, stage := range stages {
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, fmt.Sprint("a", i), stage)
		want := map[string]State{"": Fetching, "fetching": Fetching, "starting": Starting, "ready": Ready}[stage]
		w.isAt(w.program(p.ID), Ready, want, Ready)
		w.goes(90 * time.Second)
		// The last sign of life was 20 seconds ago.
		w.says(run, func(st *workloadclient.ProgramState) {
			st.Status, st.Failure, st.FinishedAt = "failed", "gone", w.now().Add(-20*time.Second)
		})
		if i == computers {
			w.goes(time.Minute) // the fourth in a row: a pause
		}
		now := w.program(p.ID)
		w.isAt(now, Ready, Waiting, Ready)
		if now.Copies[0].Runs != i+1 || w.newestRun(p.ID, 1) == run {
			t.Fatalf("after %q: %+v", stage, now.Copies[0])
		}
		switch h := w.ledger.Hold(run); {
		case stage == "ready":
			w.charged(run, 2, stays, "owner of a3") // 70 seconds
		case h != nil:
			t.Fatalf("lost while %q, and it held credit: %+v", stage, h)
		}
	}
	if n := len(w.queue.ofCopy(p.ID, 2)); n != 1 {
		t.Errorf("the other copy had %d runs", n)
	}
	w.comesTo(w.newestRun(p.ID, 1), "a9", "ready")
	w.isAt(w.program(p.ID), Ready, Ready, Ready)

	if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
		t.Fatal(err)
	}
	w.pass()
	last := w.program(p.ID)
	w.isAt(last, Stopped, Stopped, Stopped)
	w.charged(second, 7, stays, "owner of b") // 4 times 90 seconds, and the pause
	w.charged(w.newestRun(p.ID, 1), 1, stays, "owner of a9")
	if last.Charged != "0.02" || w.ledger.Available(home) != 100*credit.Grid-10*stays || last.EndedAt == nil {
		t.Errorf("charged %s, left %s", last.Charged, w.ledger.Available(home))
	}
	w.quiet()
}

// The credit is held in slices of ten minutes and charged to the started minute.
func TestSlicesAreExact(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true})
	run := w.newestRun(p.ID, 1)
	w.goes(30 * time.Minute) // waiting costs nothing
	if w.ledger.Hold(run) != nil {
		t.Fatal("it holds credit while it waits")
	}
	w.comesTo(run, "a", "ready")
	if h := w.ledger.Hold(run); h == nil || h.ReservedMinutes < 10 || h.ReservedMinutes > 11 {
		t.Fatalf("at first it holds %+v", h)
	}
	w.goes(42*time.Minute + 10*time.Second)
	h := w.ledger.Hold(run)
	if h.EarnedMinutes < 30 || h.ReservedMinutes < 43 || h.ReservedMinutes > 56 {
		t.Errorf("after 42 minutes: %+v", h)
	}
	if now := w.program(p.ID); now.Charged != "0.086" {
		t.Errorf("it says %s, want 43 minutes", now.Charged)
	}
	if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
		t.Fatal(err)
	}
	if again, err := w.s.Stop(t.Context(), home, p.ID); err != nil || again.State != Stopping {
		t.Fatalf("stopped twice: %+v, %v", again, err)
	}
	w.pass()
	w.charged(run, 43, stays, "owner of a")
	if w.ledger.Available(home) != 100*credit.Grid-43*stays {
		t.Errorf("left %s", w.ledger.Available(home))
	}
	w.quiet()
}

// Without credit for another slice it goes on to the end of what is paid, and is then stopped.
func TestItStopsWhenTheCreditEnds(t *testing.T) {
	w := newWorld(t)
	w.ledger.Grant(home, 17*stays)
	p := w.orders(Order{Image: "app", Stays: true})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	if got := w.program(p.ID).Reason; !strings.HasPrefix(got, "Your GRID last until ") {
		t.Errorf("one day before the end it says %q", got)
	}
	w.goes(16*time.Minute + 50*time.Second)
	w.isAt(w.program(p.ID), Ready, Ready)
	w.goes(30 * time.Second)
	last := w.program(p.ID)
	w.isAt(last, Stopped, Stopped)
	if last.Reason != "Your GRID are used up." || w.queue.cancels != 1 {
		t.Errorf("%q, %d cancels", last.Reason, w.queue.cancels)
	}
	w.charged(run, 17, stays, "owner of a")
	if left := w.ledger.Available(home); left != 0 {
		t.Errorf("left %s", left)
	}
	w.quiet()

	// Nor is anything ordered without credit, and a computer that would begin one hears no.
	if _, _, err := w.s.Order(t.Context(), me(), "", Order{Image: "app", Stays: true}); err == nil || !strings.Contains(err.Error(), "insufficient_credit") {
		t.Errorf("an order without credit: %v", err)
	}
	w.ledger.Grant(home, 10*stays)
	p = w.orders(Order{Image: "app", Stays: true})
	w.ledger.Grant(home, 0)
	run = w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "")
	if _, err := w.s.Job(t.Context(), run); !errors.Is(err, ErrOver) {
		t.Errorf("its computer gets %v", err)
	}
	w.pass()
	w.isAt(w.program(p.ID), Stopped, Stopped)
	w.quiet()
}

// Somebody adds credit: the warning goes, and so does the end.
func TestTheWarningGoesWithNewCredit(t *testing.T) {
	w := newWorld(t)
	w.ledger.Grant(home, 23*60*stays)
	p := w.orders(Order{Image: "app", Stays: true})
	w.comesTo(w.newestRun(p.ID, 1), "a", "ready")
	want := "Your GRID last until " + w.now().Add(23*time.Hour).UTC().Format("2 January, 15:04") + " UTC. Add some, or it stops then."
	if got := w.program(p.ID).Reason; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	w.ledger.Grant(home, 100*credit.Grid)
	w.goes(10 * time.Minute)
	if got := w.program(p.ID).Reason; got != "" {
		t.Errorf("with new credit it says %q", got)
	}
}

func TestTheOwnComputerIsFree(t *testing.T) {
	w := newWorld(t)
	w.owners["mine"] = customer
	for _, o := range []Order{{Image: "app", Stays: true}, {Image: "app", EndsAfterSecs: 3600}} {
		p := w.orders(o)
		w.comesTo(w.newestRun(p.ID, 1), "mine", "ready")
		w.goes(25 * time.Minute)
		if now := w.program(p.ID); now.State != Ready || now.Charged != "0" {
			t.Errorf("%+v", now)
		}
		if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
			t.Fatal(err)
		}
		w.pass()
		w.isAt(w.program(p.ID), Stopped, Stopped)
	}
	if left := w.ledger.Available(home); left != 100*credit.Grid {
		t.Errorf("left %s", left)
	}
	w.quiet()
}

// The owner of a computer reads what runs on it now, minute by minute, and nothing about who ordered it.
func TestWhatRunsOnAComputer(t *testing.T) {
	w := newWorld(t)
	w.owners["mine"] = customer
	p := w.orders(Order{Image: "app", Stays: true, Copies: 2})
	other, own := w.newestRun(p.ID, 1), w.newestRun(p.ID, 2)
	w.comesTo(other, "theirs", "fetching")
	on := func(owner string, computers ...string) string {
		all, err := w.s.RunningOn(t.Context(), owner, computers)
		if err != nil {
			t.Fatal(err)
		}
		said, _ := json.Marshal(all)
		return string(said)
	}
	line := func(run, provider string, minutes int, charged int64, own bool) string {
		return fmt.Sprintf(`{"build_id":%q,"provider_id":%q,"phone":false,"program":true,"minutes":%d,"charged":"%d","own":%v}`, run, provider, minutes, charged, own)
	}
	if got, want := on("owner of theirs", "theirs"), "["+line(other, "theirs", 0, 0, false)+"]"; got != want {
		t.Errorf("while it is fetched: %s, want %s", got, want)
	}
	w.comesTo(other, "theirs", "ready")
	w.comesTo(own, "mine", "ready")
	w.goes(2*time.Minute + 30*time.Second)
	price := int64(w.ledger.Hold(other).Price)
	if got, want := on("owner of theirs", "theirs"), "["+line(other, "theirs", 3, 3*price, false)+"]"; price == 0 || got != want {
		t.Errorf("in its third minute: %s, want %s", got, want)
	}
	if got, want := on(customer, "mine"), "["+line(own, "mine", 3, 0, true)+"]"; got != want {
		t.Errorf("his own: %s, want %s", got, want)
	}
	if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
		t.Fatal(err)
	}
	w.ends(other, "cancelled", "", false)
	w.ends(own, "cancelled", "", false)
	if got := on("owner of theirs", "theirs", "mine"); got != "[]" {
		t.Errorf("after the end: %s", got)
	}
}

// One that ends holds the price of all its time when it is ordered, and is charged what it ran.
func TestAProgramThatEnds(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", EndsAfterSecs: 3600})
	if left := w.ledger.Available(home); left != 100*credit.Grid-60*ends {
		t.Errorf("held is %s", 100*credit.Grid-left)
	}
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	w.goes(4*time.Minute + 1*time.Second)
	w.says(run, func(st *workloadclient.ProgramState) {
		st.Status, st.Failure, st.ExitCode, st.FinishedAt = "failed", "program", 3, w.now()
	})
	last := w.program(p.ID)
	w.isAt(last, Ended, Ended)
	if last.Copies[0].ExitCode == nil || *last.Copies[0].ExitCode != 3 || last.Charged != "0.1" {
		t.Errorf("%+v", last)
	}
	w.charged(run, 5, ends, "owner of a")

	// Its home goes away: it begins again elsewhere, but not for ever.
	p = w.orders(Order{Image: "app", EndsAfterSecs: 600})
	for i := range computers {
		w.isAt(w.program(p.ID), Waiting, Waiting)
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, fmt.Sprint("a", i), "ready")
		w.ends(run, "failed", "owner", false)
	}
	last = w.program(p.ID)
	w.isAt(last, Failed, Failed)
	if last.Reason != "It was begun 3 times and never got to its end. Its computer gave it back." || last.Copies[0].Runs != 3 {
		t.Errorf("%+v", last)
	}
	if left, want := w.ledger.Available(home), 100*credit.Grid-8*ends; left != want {
		t.Errorf("left %s, want %s", left, want)
	}
	w.quiet()
}

// A computer that could not run it is no reason to give up, three are: a program that no computer can take does not
// go from one to the next for ever.
func TestThreeComputersTry(t *testing.T) {
	for _, o := range []Order{{Image: "app", Stays: true}, {Image: "app", EndsAfterSecs: 3600}} {
		w := newWorld(t)
		p := w.orders(o)
		for i := range computers {
			w.isAt(w.program(p.ID), Waiting, Waiting)
			run := w.newestRun(p.ID, 1)
			w.comesTo(run, fmt.Sprint("a", i), "starting")
			w.ends(run, "failed", "owner", true)
			w.goes(time.Minute)
		}
		last := w.program(p.ID)
		w.isAt(last, Failed, Failed)
		if last.Reason != "3 computers have tried it. Its computer gave it back." || last.Charged != "0" || last.Copies[0].Runs != computers {
			t.Errorf("%+v", last)
		}
		w.quiet()
	}
}

// A single computer that tries it again and again says less than three, and those that only go away say little. But
// there is an end to that, too, unless it works in between.
func TestItIsNotTriedForEver(t *testing.T) {
	for _, c := range []struct {
		stage, failure string
		retry          bool
		says           string
	}{
		{"starting", "owner", true, "Its computer gave it back."},
		{"fetching", "gone", false, "Its computer went away."},
		{"ready", "owner", false, "Its computer gave it back."},
	} {
		w := newWorld(t)
		p := w.orders(Order{Image: "app", Stays: true})
		lose := func(times int) {
			for range times {
				w.isAt(w.program(p.ID), Waiting, Waiting)
				run := w.newestRun(p.ID, 1)
				w.comesTo(run, "a", c.stage)
				w.goes(time.Minute)
				w.ends(run, "failed", c.failure, c.retry)
				w.later(longestRest) // longer than any pause before the next one
				w.pass()
			}
		}
		lose(tries - 1)
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, "b", "ready")
		w.goes(worked)
		w.ends(run, "failed", "gone", false)
		lose(tries)
		last := w.program(p.ID)
		w.isAt(last, Failed, Failed)
		if last.Reason != "It was tried 10 times. "+c.says {
			t.Errorf("%s while %s: %+v", c.failure, c.stage, last)
		}
		w.quiet()
	}
}

// It ran for hours, and its computer goes away while the registry of its image does not answer: each computer gives it
// back within seconds. It is there again when the registry is.
func TestItsRegistryIsAwayForAWhile(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	w.goes(time.Hour)
	w.ends(run, "failed", "gone", false)
	for i, away := 0, w.now(); w.now().Sub(away) < 25*time.Minute; w.goes(10 * time.Second) {
		w.isAt(w.program(p.ID), Waiting, Waiting)
		if next := w.newestRun(p.ID, 1); next != run {
			run = next
			w.comesTo(run, fmt.Sprint("b", i), "fetching")
			w.ends(run, "failed", "owner", true)
			i++
		}
	}
	w.goes(longestRest)
	w.comesTo(w.newestRun(p.ID, 1), "c", "ready")
	w.isAt(w.program(p.ID), Ready, Ready)
	w.quiet()
}

// One that ends goes to another computer while providers-svc does not say who earns from the first one. The credit that
// the first run still holds is not used up.
func TestTheNextRunWaitsForTheHoldBeforeIt(t *testing.T) {
	w := newWorld(t)
	w.ledger.Grant(home, 90*ends)
	p := w.orders(Order{Image: "app", EndsAfterSecs: 3600})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "starting")
	w.mu.Lock()
	w.away = true
	w.mu.Unlock()
	w.comesTo(run, "a", "ready")
	w.goes(2 * time.Minute)
	w.ends(run, "failed", "owner", false)
	w.goes(time.Minute)
	if last := w.program(p.ID); last.State != Waiting || last.Reason != "Your GRID are being checked." {
		t.Fatalf("%+v", last)
	}
	w.mu.Lock()
	w.away = false
	w.mu.Unlock()
	w.goes(time.Minute)
	next := w.newestRun(p.ID, 1)
	if h := w.ledger.Hold(next); next == run || h == nil || !h.Open {
		t.Fatalf("the next run %s holds %+v", next, h)
	}
	w.charged(run, 2, ends, "owner of a")
	w.quiet()
}

// What the program of a computer says of the end of a run, and what that makes of the copy: the words of the
// contract, which the queue passes on as they are.
func TestWhatAComputerSaysOfTheEnd(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/programs-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Ends []struct {
			Why                  string
			Stays, Ready, Before bool
			Body                 struct {
				Status, Failure string
				Exit_code       int32
				Retry           bool
			}
			Copy   State
			Counts bool
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Ends) == 0 {
		t.Fatalf("%d ends, %v", len(v.Ends), err)
	}
	for _, c := range v.Ends {
		t.Run(fmt.Sprintf("%s (%s %s, stays %v)", c.Why, c.Body.Status, c.Body.Failure, c.Stays), func(t *testing.T) {
			w := newWorld(t)
			o := Order{Image: "app", Stays: c.Stays}
			if !c.Stays {
				o.EndsAfterSecs = 3600
			}
			p := w.orders(o)
			if c.Before {
				run := w.newestRun(p.ID, 1)
				w.comesTo(run, "before", "ready")
				w.goes(2 * time.Hour)
				w.ends(run, "failed", "gone", false)
			}
			run := w.newestRun(p.ID, 1)
			stage := map[bool]string{true: "ready", false: "starting"}[c.Ready]
			w.comesTo(run, "a", stage)
			w.goes(time.Minute)
			w.says(run, func(st *workloadclient.ProgramState) {
				st.Status, st.Failure, st.ExitCode, st.Retry, st.FinishedAt = c.Body.Status, c.Body.Failure, c.Body.Exit_code, c.Body.Retry, w.now()
			})
			w.goes(time.Minute)
			w.isAt(w.program(p.ID), c.Copy, c.Copy)
			var counts bool
			var reason string
			if err := w.pool.QueryRow(t.Context(), `SELECT retry, reason FROM program_runs WHERE id = $1`, run).Scan(&counts, &reason); err != nil {
				t.Fatal(err)
			}
			if counts != c.Counts || reason == "" && c.Copy != Ended {
				t.Errorf("it counts: %v, %q", counts, reason)
			}
			w.quiet()
		})
	}
}

// The customer has stopped it, or has no credit: then it is over, whatever its computer says at that moment.
func TestAStopIsAStop(t *testing.T) {
	for _, status := range []string{"cancelled", "timed_out", "failed"} {
		w := newWorld(t)
		p := w.orders(Order{Image: "app", Stays: true})
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, "a", "ready")
		w.goes(time.Minute)
		if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
			t.Fatal(err)
		}
		w.ends(run, status, "ready", false)
		last := w.program(p.ID)
		w.isAt(last, Stopped, Stopped)
		if last.Reason != "You stopped it." || len(w.queue.ofCopy(p.ID, 1)) != 1 {
			t.Errorf("%s: %+v", status, last)
		}
		w.quiet()
	}
}

// silent is a computer of which the queue hears nothing any more. It says when it did for the last time.
func (w *world) silent(run string) time.Time {
	w.queue.mu.Lock()
	defer w.queue.mu.Unlock()
	seen := w.now()
	w.queue.runs[run].LastSeen = seen
	return seen
}

// The customer stops it, and the queue is away. Its computer hears of that an hour later.
func TestNothingIsChargedAfterTheStop(t *testing.T) {
	for name, c := range map[string]struct {
		port, minutes int
		late          bool // it is ready only after the stop
	}{"without a port": {0, 4, false}, "with a port": {80, 4, false}, "ready after the stop": {0, 0, true}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			p := w.orders(Order{Image: "app", Stays: true, Port: c.port})
			run := w.newestRun(p.ID, 1)
			if c.late {
				w.comesTo(run, "a", "starting")
			} else {
				w.comesTo(run, "a", "ready")
			}
			w.goes(3*time.Minute + 10*time.Second)
			// The queue does not hear of the stop for an hour, and so its computer does not either.
			w.queue.away.Store(true)
			if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
				t.Fatal(err)
			}
			w.goes(time.Hour)
			if c.late {
				w.queue.mu.Lock()
				w.queue.runs[run].Status, w.queue.runs[run].ReadyAt = "running", w.now()
				w.queue.mu.Unlock()
			}
			want := grid(int64(stays) * int64(c.minutes))
			if got := w.program(p.ID).Charged; got != want {
				t.Errorf("while it stops its customer reads %s, want %s", got, want)
			}
			w.queue.away.Store(false)
			w.goes(time.Minute)
			p = w.program(p.ID)
			w.isAt(p, Stopped, Stopped)
			if h := w.ledger.Hold(run); c.minutes == 0 {
				if h != nil && h.Charged != 0 {
					t.Errorf("charged %s", h.Charged)
				}
			} else {
				w.charged(run, c.minutes, stays, "owner of a")
			}
			if p.Charged != want {
				t.Errorf("its customer reads %s, want %s", p.Charged, want)
			}
			w.quiet()
		})
	}
}

// The pod is gone in the moment in which a hold is closed that was opened in the same step. The next one finds out what
// it has cost.
func TestAPodIsGoneWhileItCloses(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true})
	run := w.newestRun(p.ID, 1)
	w.ledger.Away(true)
	w.comesTo(run, "a", "ready")
	w.goes(90 * time.Second)
	if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
		t.Fatal(err)
	}
	w.goes(20 * time.Second)
	dies, die := context.WithCancel(t.Context())
	w.ledger.Lose(func(step, _ string, done bool) error {
		if step == credittest.Close && done {
			die()
		}
		return nil
	})
	w.later(time.Minute)
	w.s.Pass(dies)
	if dies.Err() == nil {
		t.Fatal("nothing was closed")
	}
	w.ledger.Lose(nil)
	w.goes(5 * time.Minute)
	w.charged(run, 2, stays, "owner of a")
	if got := w.program(p.ID).Charged; got != "0.004" {
		t.Errorf("its customer reads %s", got)
	}
	w.quiet()
}

// The computer is cut off in the moment in which a slice is due. The slice charges nothing after that.
func TestNothingIsChargedAfterTheLastSignOfLife(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	w.goes(5*time.Minute + 50*time.Second)
	w.later(20 * time.Second) // now it is due, and nobody has looked yet
	seen := w.silent(run)
	w.goes(119 * time.Second)
	if h := w.ledger.Hold(run); h.EarnedMinutes != 6 || h.ReservedMinutes != 17 {
		t.Errorf("with the slice: %+v", h)
	}
	w.says(run, func(st *workloadclient.ProgramState) { st.Status, st.Failure, st.FinishedAt = "failed", "gone", seen })
	w.goes(time.Minute)
	w.charged(run, 7, stays, "owner of a")
	w.quiet()
}

// Our own entry is broken for three hours, so nobody hears anything of the computer, and the queue does not take the
// program away. Meanwhile it needs no more credit, and is not stopped because there is none.
func TestNobodyIsHeardForThreeHours(t *testing.T) {
	w := newWorld(t)
	w.ledger.Grant(home, 17*stays)
	p := w.orders(Order{Image: "app", Stays: true})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	w.goes(3 * time.Minute)
	seen := w.silent(run)
	before := w.ledger.Hold(run).ReservedMinutes
	w.goes(3 * time.Hour)
	w.isAt(w.program(p.ID), Ready, Ready)
	if h := w.ledger.Hold(run); h.ReservedMinutes != before || h.EarnedMinutes > 3 {
		t.Errorf("after three hours without a sign of life: %+v", h)
	}
	w.says(run, func(st *workloadclient.ProgramState) { st.Status, st.Failure, st.FinishedAt = "failed", "gone", seen })
	w.pass()
	w.charged(run, 3, stays, "owner of a")
	w.quiet()
}

// A computer that says "ready" earns nothing by that. One with a port is charged from its first answer on, and not while
// nobody can reach it: here program-gateway is away for an hour.
func TestOnlyTheTimeWithAnswersIsCharged(t *testing.T) {
	for _, o := range []Order{{Image: "app", Port: 80, Stays: true}, {Image: "app", Port: 80, EndsAfterSecs: 5 * 3600}} {
		w := newWorld(t)
		price := map[bool]credit.Amount{true: stays, false: ends}[o.Stays]
		w.sees(nil)
		p := w.orders(o)
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, "a", "ready")
		w.goes(20 * time.Minute)
		now := w.program(p.ID)
		w.isAt(now, Ready, Ready)
		if h := w.ledger.Hold(run); o.Stays && h != nil || now.Charged != "0" || !strings.HasPrefix(now.Copies[0].Reason, "It has not answered") {
			t.Errorf("nobody has seen an answer: %+v, %+v", h, now)
		}

		w.sees(func(string) bool { return true })
		w.goes(12*time.Minute + 10*time.Second) // the first answer after 10 seconds
		if got := w.program(p.ID).Charged; got != grid(12*int64(price)) {
			t.Errorf("after 12 minutes with answers it says %s", got)
		}
		w.sees(nil)
		w.goes(time.Hour)
		w.isAt(w.program(p.ID), Ready, Ready)
		if h := w.ledger.Hold(run); o.Stays && (h.EarnedMinutes > 12 || h.ReservedMinutes > 22) {
			t.Errorf("nobody reached it for an hour: %+v", h)
		}
		w.sees(func(string) bool { return true })
		w.goes(8*time.Minute + 10*time.Second)
		if got := w.program(p.ID).Charged; got != grid(20*int64(price)) {
			t.Errorf("after 8 more minutes it says %s", got)
		}
		if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
			t.Fatal(err)
		}
		w.pass()
		w.charged(run, 20, price, "owner of a")
		if left := w.ledger.Available(home); left != 100*credit.Grid-20*price {
			t.Errorf("left %s", left)
		}
		w.quiet()
	}
}

// Its computer says "ready", and no request gets an answer there. The copy goes elsewhere after five minutes, for nothing.
// One that has never answered anywhere is itself at fault after three computers. One that answers and then does not goes on.
func TestACopyThatDoesNotAnswerGoesElsewhere(t *testing.T) {
	w := newWorld(t)
	w.sees(func(string) bool { return false })
	p := w.orders(Order{Image: "app", Port: 80, Stays: true})
	for _, provider := range []string{"a", "b", "c"} {
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, provider, "ready")
		w.goes(4 * time.Minute)
		w.isAt(w.program(p.ID), Ready, Ready)
		w.goes(2 * time.Minute)
		if h := w.ledger.Hold(run); h != nil {
			t.Errorf("it held credit on %s: %+v", provider, h)
		}
	}
	last := w.program(p.ID)
	w.isAt(last, Failed, Failed)
	if last.Reason != "3 computers have tried it. It gave no answer to requests there." || last.Charged != "0" {
		t.Errorf("%+v", last)
	}

	answers := map[string]bool{"d": true, "f": true}
	w.sees(func(provider string) bool { return answers[provider] })
	p = w.orders(Order{Image: "app", Port: 80, Stays: true})
	first := w.newestRun(p.ID, 1)
	w.comesTo(first, "d", "ready")
	w.goes(20*time.Minute + 30*time.Second)
	delete(answers, "d") // it hangs
	w.goes(6 * time.Minute)
	w.isAt(w.program(p.ID), Waiting, Waiting)
	w.charged(first, 21, stays, "owner of d")
	for _, provider := range []string{"a", "b", "c", "f"} {
		w.goes(3 * time.Minute) // also the pause before the fourth
		w.comesTo(w.newestRun(p.ID, 1), provider, "ready")
		if provider != "f" {
			w.goes(6 * time.Minute)
		}
	}
	w.goes(6 * time.Minute)
	w.isAt(w.program(p.ID), Ready, Ready)
	w.quiet()
}

// A copy has to move while other orders of its customer hold its credit. It waits for what they give back, in the queue
// or before it, and is stopped only when there is really none.
func TestACopyThatMovesWaitsForItsCredit(t *testing.T) {
	holds := "Your other orders hold your GRID. It goes on when enough of them are back."
	waits := func(w *world, id string) {
		w.Helper()
		now := w.program(id)
		w.isAt(now, Waiting, Waiting)
		if now.Copies[0].Reason != holds {
			w.Errorf("it says %q", now.Copies[0].Reason)
		}
	}
	half := Order{Image: "app", EndsAfterSecs: 1800}

	t.Run("one that stays", func(t *testing.T) {
		w := newWorld(t)
		w.ledger.Grant(home, 11*stays+30*ends)
		p := w.orders(Order{Image: "app", Stays: true})
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, "a", "ready")
		other := w.orders(half)
		if left := w.ledger.Available(home); left > stays {
			t.Fatalf("left %s", left)
		}
		w.goes(3 * time.Minute)
		w.ends(run, "failed", "gone", false)
		w.goes(10 * time.Minute)
		waits(w, p.ID)
		if n := len(w.queue.ofCopy(p.ID, 1)); n != 1 {
			t.Errorf("%d of its runs are in the queue", n)
		}
		if _, err := w.s.Stop(t.Context(), home, other.ID); err != nil {
			t.Fatal(err)
		}
		w.goes(time.Minute)
		if now := w.newestRun(p.ID, 1); now == run {
			t.Fatal("the credit is back, and it does not go on")
		}
		w.comesTo(w.newestRun(p.ID, 1), "b", "ready")
		w.isAt(w.program(p.ID), Ready, Ready)

		// In the queue: the credit is taken by another order before a computer comes, and before the first slice.
		w.ends(w.newestRun(p.ID, 1), "failed", "gone", false)
		w.goes(time.Minute)
		run = w.newestRun(p.ID, 1)
		other = w.orders(half)
		w.ledger.Grant(home, 0)
		if _, err := w.s.Job(t.Context(), run); !errors.Is(err, ErrOver) {
			t.Errorf("its computer gets %v", err)
		}
		w.goes(time.Minute)
		waits(w, p.ID)
		w.ledger.Grant(home, 10*stays)
		w.goes(time.Minute)
		run = w.newestRun(p.ID, 1)
		w.ledger.Grant(home, 0)
		w.comesTo(run, "b", "ready")
		waits(w, p.ID)
		if h := w.ledger.Hold(run); h == nil || h.Open || h.Charged != 0 {
			t.Errorf("it could hold nothing: %+v", h)
		}

		// Now the other one uses it up.
		w.ends(w.newestRun(other.ID, 1), "succeeded", "", false)
		w.ledger.Grant(home, 0)
		w.goes(time.Minute)
		last := w.program(p.ID)
		w.isAt(last, Stopped, Stopped)
		if last.Reason != "Your GRID are used up." {
			t.Errorf("%q", last.Reason)
		}
		w.quiet()
	})

	t.Run("one that ends", func(t *testing.T) {
		w := newWorld(t)
		w.ledger.Grant(home, 40*ends)
		p := w.orders(half)
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, "a", "ready")
		other := w.orders(Order{Image: "app", EndsAfterSecs: 600})
		w.goes(5 * time.Minute)
		w.ends(run, "failed", "gone", false)
		w.goes(10 * time.Minute)
		waits(w, p.ID)
		if _, err := w.s.Stop(t.Context(), home, other.ID); err != nil {
			t.Fatal(err)
		}
		w.goes(time.Minute)
		if now := w.newestRun(p.ID, 1); now == run || w.ledger.Hold(now) == nil || !w.ledger.Hold(now).Open {
			t.Fatal("the credit is back, and it does not go on")
		}
		w.quiet()
	})

	// Somebody is faster between the question and the hold. The "no" stays with that run, and another one asks again.
	t.Run("the credit goes in between", func(t *testing.T) {
		w := newWorld(t)
		p := w.orders(half)
		run := w.newestRun(p.ID, 1)
		w.comesTo(run, "a", "ready")
		w.ledger.Refuse(home, &credit.Refusal{Code: credit.TryLater, Reason: "credit"})
		w.ends(run, "failed", "gone", false)
		w.goes(10 * time.Minute)
		waits(w, p.ID)
		w.ledger.Refuse(home, nil)
		w.goes(time.Minute)
		w.comesTo(w.newestRun(p.ID, 1), "b", "ready")
		w.isAt(w.program(p.ID), Ready, Ready)
		w.quiet()
	})
}

// Each answer of billing-svc, of the queue and of providers-svc is lost once, at each step. Nothing is charged
// twice and nothing is forgotten.
func TestLostAnswers(t *testing.T) {
	for _, o := range []Order{{Image: "app", Stays: true}, {Image: "app", EndsAfterSecs: 3600}} {
		for _, step := range []string{credittest.Reserve, credittest.Extend, credittest.Close, credittest.Account, "submit", "lookup", "cancel", "owner"} {
			t.Run(fmt.Sprintf("%s, stays %v", step, o.Stays), func(t *testing.T) {
				w := newWorld(t)
				p := w.orders(Order{Image: "app", Stays: true}) // so that there is a price for sure
				if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
					t.Fatal(err)
				}
				var mu sync.Mutex
				lost := 0
				gone := errors.New("connection reset")
				w.ledger.Lose(func(s, _ string, done bool) error {
					mu.Lock()
					defer mu.Unlock()
					if s == step && done && lost < 3 && s != credittest.Account {
						lost++
						return gone
					}
					return nil
				})
				w.queue.lose = func(s string) error {
					if s == step && lost < 3 {
						lost++
						return gone
					}
					return nil
				}
				w.away = step == "owner"
				p = w.orders(o)
				w.goes(time.Minute)
				run := w.newestRun(p.ID, 1)
				w.comesTo(run, "a", "ready")
				w.goes(13 * time.Minute)
				w.mu.Lock()
				w.away = false
				w.mu.Unlock()
				w.goes(9*time.Minute + 30*time.Second)
				if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
					t.Fatal(err)
				}
				ended := w.now()
				w.goes(2 * time.Minute)
				w.isAt(w.program(p.ID), Stopped, Stopped)
				minutes := startedMinutes(ended.Sub(*w.program(p.ID).Copies[0].ReadyAt))
				w.charged(run, minutes, map[bool]credit.Amount{true: stays, false: ends}[o.Stays], "owner of a")
				if n := len(w.queue.ofCopy(p.ID, 1)); n != 1 {
					t.Errorf("%d runs", n)
				}
				w.quiet()
			})
		}
	}
}

// billing-svc is away for an hour: a fault of ours ends no program, and its minutes are charged afterwards.
func TestBillingIsAwayForAnHour(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	w.ledger.Away(true)
	w.goes(time.Hour)
	w.isAt(w.program(p.ID), Ready, Ready)
	if _, _, err := w.s.Order(t.Context(), me(), "", Order{Image: "app", Stays: true}); err == nil || !strings.Contains(err.Error(), "billing_unavailable") {
		t.Errorf("a new order: %v", err)
	}
	w.ends(run, "failed", "gone", false)
	w.isAt(w.program(p.ID), Waiting, Waiting)
	w.ledger.Away(false)
	w.goes(time.Minute)
	w.charged(run, 60, stays, "owner of a")
}

// Two pods look at the same programs at once: each run is ordered, charged and closed once.
func TestTwoPodsAtOnce(t *testing.T) {
	w := newWorld(t)
	other := w.service(Limits{})
	const many = 12
	ids := make([]string, many)
	for i := range ids {
		ids[i] = w.orders(Order{Image: "app", Stays: true}).ID
		w.owners[fmt.Sprint("c", i)] = fmt.Sprint("owner ", i)
	}
	both := func() {
		var wait sync.WaitGroup
		for _, s := range []*Service{w.s, other, w.s, other} {
			wait.Go(func() {
				for n := 0; s.Pass(t.Context()) > 0; n++ {
					if n == 100 {
						t.Error("the service does not come to rest")
						return
					}
				}
			})
		}
		wait.Wait()
	}
	change := func(f func(i int, st *workloadclient.ProgramState)) {
		w.queue.mu.Lock()
		for i, id := range ids {
			for _, run := range w.queue.order {
				if r := w.queue.runs[run]; r.Request.GetProgramId() == id && !final(r.Status) {
					f(i, &r.ProgramState)
				}
			}
		}
		w.queue.mu.Unlock()
	}
	ready := func(i int, st *workloadclient.ProgramState) {
		st.Status, st.Stage, st.ProviderID, st.ReadyAt = "running", "ready", fmt.Sprint("c", i), w.now()
	}
	step := func(times int) {
		for range times {
			w.later(20 * time.Second)
			both()
		}
	}
	change(ready)
	step(63) // 21 minutes
	change(func(_ int, st *workloadclient.ProgramState) {
		st.Status, st.Failure, st.FinishedAt = "failed", "gone", w.now()
	})
	step(3)
	change(ready)
	step(3)
	for i, id := range ids {
		if i%2 == 0 { // the other pod stops some
			_, err := other.Stop(t.Context(), home, id)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	both()
	spent := credit.Amount(0)
	for i, id := range ids {
		runs := w.queue.ofCopy(id, 1)
		if len(runs) != 2 {
			t.Fatalf("program %d had %d runs", i, len(runs))
		}
		w.charged(runs[0], 21, stays, fmt.Sprint("owner ", i))
		spent += 21 * stays
		if i%2 == 0 {
			w.charged(runs[1], 1, stays, fmt.Sprint("owner ", i))
			spent += stays
		} else {
			w.isAt(w.program(id), Ready, Ready)
			spent += w.ledger.Hold(runs[1]).Reserved
		}
	}
	if left := w.ledger.Available(home); left != 100*credit.Grid-spent {
		t.Errorf("left %s, want %s", left, 100*credit.Grid-spent)
	}
	w.quiet()
}

// A pod dies in the middle of a step: the next one waits for the end of its lease, and the first one writes
// nothing any more.
func TestALeaseEnds(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true})
	w.later(time.Minute)
	ids, until, err := w.s.claim(t.Context(), 10, `true`)
	if err != nil || len(ids) != 1 {
		t.Fatalf("%v, %v", ids, err)
	}
	pr, r, err := w.s.one(t.Context(), ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if n := w.s.Pass(t.Context()); n != 0 {
		t.Fatalf("another pod took %d", n)
	}
	w.later(lease)
	w.comesTo(ids[0], "a", "ready")
	w.isAt(w.program(p.ID), Ready, Ready)
	r.State = Failed
	if err := w.s.save(t.Context(), pr, r, nil); !errors.Is(err, errLost) {
		t.Errorf("the late one stored it: %v", err)
	}
	if err := w.s.step(t.Context(), ids[0], until); err != nil {
		t.Errorf("a late step: %v", err)
	}
	w.isAt(w.program(p.ID), Ready, Ready)
}

func TestTheSameOrderTwice(t *testing.T) {
	w := newWorld(t)
	o := Order{Image: "app", EndsAfterSecs: 600, Settings: map[string]string{"A": "1"}}
	var wait sync.WaitGroup
	var mu sync.Mutex
	ids, fresh := map[string]int{}, 0
	for range 5 {
		wait.Go(func() {
			p, isNew, err := w.s.Order(t.Context(), me(), "key 1", o)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
				return
			}
			if ids[p.ID]++; isNew {
				fresh++
			}
		})
	}
	wait.Wait()
	if len(ids) != 1 || fresh != 1 || len(w.ledger.Builds()) != 1 {
		t.Errorf("programs %v, %d new, holds %v", ids, fresh, w.ledger.Builds())
	}
	o.Settings = map[string]string{"A": "2"}
	if _, _, err := w.s.Order(t.Context(), me(), "key 1", o); err == nil || !strings.Contains(err.Error(), "idempotency_conflict") {
		t.Errorf("another order with the key: %v", err)
	}
	// No credit after all: there is no such program, and the key can be used again.
	w.ledger.Refuse(home, &credit.Refusal{Code: credit.Insufficient, Message: "no"})
	if _, _, err := w.s.Order(t.Context(), me(), "key 2", o); err == nil || !strings.Contains(err.Error(), "insufficient_credit") {
		t.Errorf("refused by the ledger: %v", err)
	}
	w.ledger.Refuse(home, nil)
	if _, isNew, err := w.s.Order(t.Context(), me(), "key 2", o); err != nil || !isNew {
		t.Errorf("the same key with credit: %v, %v", isNew, err)
	}
	if all, err := w.s.List(t.Context(), home); err != nil || len(all) != 2 {
		t.Errorf("the list has %d, %v", len(all), err)
	}
	if all, err := w.s.List(t.Context(), "another"); err != nil || len(all) != 0 {
		t.Errorf("another workspace sees %d, %v", len(all), err)
	}
}

// A mistake in a loop does not empty a workspace.
func TestLimits(t *testing.T) {
	small := Order{Image: "app", Stays: true}
	for _, c := range []struct {
		limits Limits
		order  Order
		fits   int
		says   string
	}{
		{Limits{Runs: 3, PerHour: 100, PerDay: 1000 * credit.Grid}, small, 3, "At most 3 copies"},
		{Limits{Runs: 5, PerHour: 100, PerDay: 1000 * credit.Grid}, Order{Image: "app", Stays: true, Copies: 2}, 2, "there are 4"},
		{Limits{Runs: 100, PerHour: 4, PerDay: 1000 * credit.Grid}, small, 4, "At most 4 programs can be started in an hour"},
		{Limits{Runs: 100, PerHour: 100, PerDay: 6 * credit.Grid}, small, 2, "with this one they would cost 8.64 GRID"}, // 2.88 a day
		{Limits{Runs: 100, PerHour: 100, PerDay: 3 * credit.Grid}, Order{Image: "app", EndsAfterSecs: 3000}, 3, "cost 4 GRID"},
	} {
		w := newWorld(t)
		w.s = w.service(c.limits)
		var wait sync.WaitGroup
		var mu sync.Mutex
		made := 0
		for range c.fits + 4 {
			wait.Go(func() {
				_, _, err := w.s.Order(t.Context(), me(), "", c.order)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					made++
				case !strings.Contains(err.Error(), "too_many") || !strings.Contains(err.Error(), c.says):
					t.Errorf("%v, want %q", err, c.says)
				}
			})
		}
		wait.Wait()
		if made != c.fits {
			t.Errorf("%+v: %d orders were taken, want %d", c.limits, made, c.fits)
		}
	}

	// Our own programs have none, cost nothing and go first.
	w := newWorld(t)
	w.s = w.service(Limits{Runs: 1, PerHour: 1, PerDay: 1})
	for range 3 {
		p, _, err := w.s.Order(t.Context(), Customer{WorkspaceID: ours}, "", small)
		if err != nil {
			t.Fatal(err)
		}
		if r := w.queue.runs[w.newestRun(p.ID, 1)]; !r.Ours || p.PerMinute != "0" {
			t.Errorf("%+v, %+v", p, r)
		}
	}
}

func TestWhatIsSecretIsNowhere(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true, Arguments: []string{"--word", "hidden-argument"}, Settings: map[string]string{"TOKEN": "hidden-value"}})
	run := w.newestRun(p.ID, 1)
	var row string
	if err := w.pool.QueryRow(t.Context(), `SELECT p::text || r::text || encode(p.sealed, 'escape') FROM programs p JOIN program_runs r ON r.program_id = p.id`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row+fmt.Sprintf("%+v", p)+w.queue.runs[run].Request.String(), "hidden") {
		t.Error("a setting or an argument can be read")
	}
	if strings.Contains(row+w.queue.runs[run].Request.String(), "TOKEN") {
		t.Error("the name of a setting is in a table or in the queue")
	}
	if fmt.Sprint(p.Order.SettingNames) != "[TOKEN]" {
		t.Errorf("the answer has %v", p.Order.SettingNames)
	}
	w.comesTo(run, "a", "")
	job, err := w.s.Job(t.Context(), run)
	if err != nil || fmt.Sprint(job) != "{[--word hidden-argument] map[TOKEN:hidden-value]}" {
		t.Errorf("its computer gets %v, %v", job, err)
	}
	if err := w.s.TakeLog(t.Context(), run, nil, []byte("hidden-output")); err != nil {
		t.Fatal(err)
	}
	var logs string
	if err := w.pool.QueryRow(t.Context(), `SELECT string_agg(encode(l.text, 'escape') || encode(l.sealed, 'escape'), '') FROM program_logs l`).Scan(&logs); err != nil || logs == "" || strings.Contains(logs, "output") {
		t.Errorf("what it has written can be read in the table: %q, %v", logs, err)
	}
	if _, err := w.s.Job(t.Context(), "none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown run: %v", err)
	}
	if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Job(t.Context(), run); !errors.Is(err, ErrOver) {
		t.Errorf("after the stop: %v", err)
	}
	w.pass()
	var gone bool
	if err := w.pool.QueryRow(t.Context(), `SELECT sealed IS NULL FROM programs WHERE id = $1`, p.ID).Scan(&gone); err != nil || !gone {
		t.Errorf("after its end the settings are still there, %v", err)
	}
	if names := w.program(p.ID).Order.SettingNames; names != nil {
		t.Errorf("after its end the names of its settings are still there: %v", names)
	}
}

// Parts from before they were encrypted, and one that somebody has put elsewhere in the table.
func TestAPartOfALogIsReadOnlyWhereItBelongs(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", EndsAfterSecs: 3600})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	if _, err := w.pool.Exec(t.Context(), `INSERT INTO program_logs (run_id, begins, text) VALUES ($1, 0, 'before ')`, run); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(t.Context(), `UPDATE program_runs SET log_end = 7, log_got = 7 WHERE id = $1`, run); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"one ", "two"} {
		if err := w.s.TakeLog(t.Context(), run, nil, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	for from, want := range map[int64]string{0: "before one two", 3: "ore one two", 8: "ne two", 12: "wo"} {
		if l, err := w.s.ReadLog(t.Context(), home, p.ID, 1, from, 0); err != nil || string(l.Text) != want {
			t.Errorf("from %d: %q, %v", from, l.Text, err)
		}
	}
	if _, err := w.pool.Exec(t.Context(), `UPDATE program_logs SET sealed = (SELECT sealed FROM program_logs WHERE begins = 7) WHERE begins = 11`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.ReadLog(t.Context(), home, p.ID, 1, 0, 0); err == nil {
		t.Error("a part that belongs elsewhere is read")
	}
}

func TestLogs(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", EndsAfterSecs: 3600})
	run := w.newestRun(p.ID, 1)
	w.comesTo(run, "a", "ready")
	at := func(n uint64) *uint64 { return &n }
	put := func(from *uint64, text string) {
		t.Helper()
		if err := w.s.TakeLog(t.Context(), run, from, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(from int64, wait time.Duration, want string, next int64) {
		t.Helper()
		l, err := w.s.ReadLog(t.Context(), home, p.ID, 1, from, wait)
		if err != nil || string(l.Text) != want || l.Next != next || l.RunID != run {
			t.Errorf("from %d: %q, next %d, %v, want %q, %d", from, l.Text, l.Next, err, want, next)
		}
	}
	read(0, 0, "", 0)
	put(at(0), "one\n")
	put(at(0), "one\ntwo\n") // the answer to the first was lost
	put(at(4), "two\n")
	read(0, 0, "one\ntwo\n", 8)
	read(4, 0, "two\n", 8)
	read(8, 0, "", 8)
	read(99, 0, "one\ntwo\n", 8) // it was the log of another run
	go func() {
		time.Sleep(700 * time.Millisecond)
		_ = w.s.TakeLog(context.WithoutCancel(t.Context()), run, nil, []byte("three\n"))
	}()
	read(8, 10*time.Second, "three\n", 14)

	// Only the last MiB stays.
	line := strings.Repeat("x", 1<<18)
	for range 6 {
		put(nil, line)
	}
	l, err := w.s.ReadLog(t.Context(), home, p.ID, 1, 0, 0)
	if err != nil || len(l.Text) != logKept || l.Next != 14+6<<18 {
		t.Errorf("%d bytes, next %d, %v", len(l.Text), l.Next, err)
	}
	put(nil, strings.Repeat("y", logKept+5)+"end")
	if l, err = w.s.ReadLog(t.Context(), home, p.ID, 1, 0, 0); err != nil || len(l.Text) != logKept || !strings.HasSuffix(string(l.Text), "yend") || strings.Contains(string(l.Text), "x") {
		t.Errorf("%d bytes, %v", len(l.Text), err)
	}
	if _, err := w.s.ReadLog(t.Context(), "another", p.ID, 1, 0, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("another workspace: %v", err)
	}
	w.ends(run, "succeeded", "", false)
	put(nil, "last words")
	w.later(logLate + time.Second)
	if err := w.s.TakeLog(t.Context(), run, nil, []byte("too late")); !errors.Is(err, ErrOver) {
		t.Errorf("long after its end: %v", err)
	}
	w.later(logsKept)
	if err := w.s.tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM program_logs`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d parts of old logs, %v", left, err)
	}
	w.program(p.ID)
	w.later(overKept)
	if err := w.s.tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Get(t.Context(), home, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("30 days after its end: %v", err)
	}
}

// On a Mac a model of ours gives way to each build and each phone, while it starts and after it was ready. However
// often that is, its program waits for the Mac and is never over.
func TestAModelOfOursWaitsForItsMac(t *testing.T) {
	w := newWorld(t)
	p, _, err := w.s.Order(t.Context(), Customer{WorkspaceID: ours}, "", Order{
		Image: ownAI + "zonos3-mini", Processor: "arm64", Stays: true, Checked: true, Port: 8080, Ready: "/health"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 15 {
		run := w.newestRun(p.ID, 1)
		ready := i%5 == 4
		w.comesTo(run, fmt.Sprint("a", i%4), map[bool]string{true: "ready", false: "starting"}[ready])
		w.goes(time.Minute)
		w.ends(run, "failed", "owner", !ready)
		w.goes(time.Minute)
		if p, err = w.s.Get(t.Context(), ours, p.ID); err != nil {
			t.Fatal(err)
		}
		w.isAt(p, Waiting, Waiting)
	}
}
