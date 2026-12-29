//go:build integration

package programs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

const (
	team      = "7a1d6c9e-0000-4000-8000-000000000003" // a workspace of somebody else
	colleague = "7a1d6c9e-0000-4000-8000-0000000000bb"
)

func (w *world) ordersAs(c Customer, orderKey string, o Order) *Program {
	w.Helper()
	p, fresh, err := w.s.Order(w.Context(), c, orderKey, o)
	if err != nil || !fresh {
		w.Fatalf("order: fresh %v, %v", fresh, err)
	}
	return p
}

func (w *world) closes(workspace string) {
	w.Helper()
	if err := store.NewPostgres(w.pool, w.now).Close(w.Context(), workspace); err != nil {
		w.Fatal(err)
	}
}

// ends once: a call that takes longer than this has not got there.
func (w *world) endsWorkspace(workspace string, within time.Duration) error {
	ctx, cancel := context.WithTimeout(w.Context(), within)
	defer cancel()
	return w.s.EndWorkspace(ctx, workspace)
}

// rows of the tables of programs that have one of the words.
func (w *world) rows(words ...string) (found []string) {
	w.Helper()
	for _, table := range []string{"programs", "program_runs", "program_logs"} {
		text := "x::text"
		if table == "program_logs" {
			text = "x.run_id || encode(x.text, 'escape') || encode(coalesce(x.sealed, ''), 'escape')"
		}
		for _, word := range words {
			var n int
			if err := w.pool.QueryRow(w.Context(), `SELECT count(*) FROM `+table+` x WHERE strpos(`+text+`, $1) > 0`, word).Scan(&n); err != nil {
				w.Fatal(err)
			}
			if n > 0 {
				found = append(found, fmt.Sprintf("%d in %s with %s", n, table, word))
			}
		}
	}
	return found
}

// An owner deletes the account while programs run, wait and are over: each run ends, whoever had it on the
// computer is paid for what ran, the rest goes back, and nothing is left of what was ordered. Those of
// somebody else see nothing of it.
func TestAWorkspaceEndsWithItsPrograms(t *testing.T) {
	w := newWorld(t)
	w.ledger.Grant(team, 10*credit.Grid)
	w.mu.Lock()
	w.owners["own"] = customer
	w.mu.Unlock()
	say := func(run, text string) {
		t.Helper()
		if err := w.s.TakeLog(t.Context(), run, nil, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}

	two := w.ordersAs(me(), "their-order", Order{Name: "their-name", Image: "app", Stays: true, Copies: 2, Port: 80, Ready: "/their-path", Settings: map[string]string{"THEIR_SETTING": "x"}})
	first, second := w.newestRun(two.ID, 1), w.newestRun(two.ID, 2)
	w.comesTo(first, "a", "ready")
	w.comesTo(second, "b", "fetching")
	say(first, "their-log")
	atHome := w.orders(Order{Image: "app", Stays: true})
	w.comesTo(w.newestRun(atHome.ID, 1), "own", "ready")
	job := w.orders(Order{Image: "app", EndsAfterSecs: 3600})
	w.comesTo(w.newestRun(job.ID, 1), "c", "ready")
	waits := w.orders(Order{Image: "app", EndsAfterSecs: 600})
	over := w.orders(Order{Image: "app", Stays: true})
	if _, err := w.s.Stop(t.Context(), home, over.ID); err != nil {
		t.Fatal(err)
	}
	w.pass()
	theirs := w.ordersAs(Customer{WorkspaceID: team, UserID: colleague, KeyName: "their key"}, "", Order{Image: "app", Stays: true})
	other := w.newestRun(theirs.ID, 1)
	w.comesTo(other, "a", "ready")
	say(other, "of the team")
	w.goes(3*time.Minute + 10*time.Second)

	// What a program writes and the names of its settings are encrypted, so nobody finds them in the tables at any time.
	hidden := []string{"THEIR_SETTING", "their-log", "of the team"}
	if found := w.rows(hidden...); len(found) > 0 {
		t.Errorf("in clear: %v", found)
	}
	marks := []string{home, "their-order", "their-name", "their-path", first, second, atHome.ID, job.ID, waits.ID, over.ID}
	if found := w.rows(marks...); len(found) < len(marks) {
		t.Fatalf("not all of it is there, so this proves nothing: %v", found)
	}
	runs := append(w.queue.ofCopy(job.ID, 1), first, second, w.newestRun(waits.ID, 1), w.newestRun(atHome.ID, 1))
	w.closes(home)
	for _, when := range []string{"the first call", "the same call again"} {
		if err := w.endsWorkspace(home, 10*time.Second); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if found := w.rows(marks...); len(found) > 0 {
			t.Errorf("%s: still there: %v", when, found)
		}
	}
	for _, run := range runs {
		if st, err := w.queue.LookupProgram(t.Context(), run); err != nil || st.Status != "cancelled" {
			t.Errorf("a run is %+v in the queue, %v", st, err)
		}
	}
	w.charged(first, 4, stays, "owner of a")
	w.charged(runs[0], 4, ends, "owner of c")
	if left, want := w.ledger.Available(home), 100*credit.Grid-4*stays-4*ends; left != want {
		t.Errorf("%s are left, want %s: the rest goes back, the own computer and what only waited cost nothing", left, want)
	}
	if _, _, err := w.s.Order(t.Context(), me(), "", Order{Image: "app", Stays: true}); !errors.Is(err, errClosed) {
		t.Errorf("an order afterwards: %v", err)
	}
	// Nothing comes back: no run looks for another computer, and a late word of one is about nothing.
	w.goes(time.Minute)
	if n := len(w.queue.ofCopy(two.ID, 1)); n != 1 {
		t.Errorf("a copy had %d runs", n)
	}
	if err := w.s.TakeLog(t.Context(), first, nil, []byte("late")); !errors.Is(err, ErrNotFound) {
		t.Errorf("a late log: %v", err)
	}

	p, err := w.s.Get(t.Context(), team, theirs.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.isAt(p, Ready, Ready)
	if found := w.rows(theirs.ID, other); len(found) != 4 {
		t.Errorf("of the other workspace: %v", found)
	}
	w.quiet()
}

// As long as a run is not over, or not charged, the call says so and nothing is forgotten. The next one goes
// on, and pays once.
func TestAWorkspaceIsNotForgottenBeforeItIsPaid(t *testing.T) {
	for what, c := range map[string]struct{ goes, comes func(w *world) }{
		"the ledger is away": {func(w *world) { w.ledger.Away(true) }, func(w *world) { w.ledger.Away(false) }},
		"the answers of the queue are lost": {
			func(w *world) { w.queue.lose = func(string) error { return errors.New("connection refused") } },
			func(w *world) { w.queue.lose = nil },
		},
		"nobody can say whose computer it is": {
			func(w *world) { w.mu.Lock(); w.away = true; w.mu.Unlock() },
			func(w *world) { w.mu.Lock(); w.away = false; w.mu.Unlock() },
		},
	} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			p := w.orders(Order{Image: "app", EndsAfterSecs: 3600})
			run := w.newestRun(p.ID, 1)
			w.comesTo(run, "a", "ready")
			w.later(90 * time.Second)
			if what == "nobody can say whose computer it is" { // the run has not asked yet
				if _, err := w.pool.Exec(t.Context(), `UPDATE program_runs SET owner_id = ''`); err != nil {
					t.Fatal(err)
				}
			}
			c.goes(w)
			w.closes(home)
			if err := w.endsWorkspace(home, time.Second); err == nil {
				t.Fatal("it says that all is done")
			}
			if found := w.rows(p.ID, run); len(found) == 0 {
				t.Fatal("it is forgotten, and nobody was paid")
			}
			c.comes(w)
			w.later(time.Minute)
			if err := w.endsWorkspace(home, 10*time.Second); err != nil {
				t.Fatal(err)
			}
			if found := w.rows(p.ID, run, home); len(found) > 0 {
				t.Errorf("still there: %v", found)
			}
			h := w.ledger.Hold(run)
			if h.Open || h.ChargedMinutes != 2 || h.EarnedBy("owner of a") != 2 {
				t.Errorf("open %v, %d minutes, %d for its owner; want 2", h.Open, h.ChargedMinutes, h.EarnedBy("owner of a"))
			}
			w.quiet()
		})
	}
}

// Orders that arrive while the workspace is closed: each is ended with it, or refused.
func TestOrdersWhileAWorkspaceIsClosed(t *testing.T) {
	w := newWorld(t)
	w.s.Limits.PerHour = 1000
	var all sync.WaitGroup
	for range 12 {
		all.Go(func() {
			// ErrNotFound: it was taken, and ended before its first answer.
			if _, _, err := w.s.Order(t.Context(), me(), "", Order{Image: "app", Stays: true}); err != nil && !errors.Is(err, errClosed) && !errors.Is(err, ErrNotFound) {
				t.Error(err)
			}
		})
	}
	w.closes(home)
	if err := w.endsWorkspace(home, 30*time.Second); err != nil {
		t.Error(err)
	}
	all.Wait()
	if found := w.rows(home); len(found) > 0 {
		t.Errorf("still there: %v", found)
	}
	w.quiet()
}

// Somebody of a team deletes the account: what they have ordered there ends, and the others read why. What
// the others have ordered goes on.
func TestWhatAPersonHasOrderedInATeam(t *testing.T) {
	w := newWorld(t)
	w.ledger.Grant(team, 10*credit.Grid)
	hers := Customer{WorkspaceID: team, UserID: strings.ToUpper(customer), KeyName: "programs:" + team}
	theirs := Customer{WorkspaceID: team, UserID: colleague, KeyName: "programs:" + team}
	runs, waits, before, others := w.ordersAs(hers, "", Order{Image: "app", Stays: true}), w.ordersAs(hers, "", Order{Image: "app", EndsAfterSecs: 600}),
		w.ordersAs(hers, "", Order{Image: "app", Stays: true}), w.ordersAs(theirs, "", Order{Image: "app", Stays: true})
	if _, err := w.s.Stop(t.Context(), team, before.ID); err != nil {
		t.Fatal(err)
	}
	w.pass()
	run, other := w.newestRun(runs.ID, 1), w.newestRun(others.ID, 1)
	w.comesTo(run, "a", "ready")
	w.comesTo(other, "b", "ready")
	w.goes(70 * time.Second)
	for range 2 {
		if err := w.s.EndPerson(t.Context(), customer); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]string{runs.ID: ordererGone, waits.ID: ordererGone, before.ID: "You stopped it.", others.ID: ""} {
			p, err := w.s.Get(t.Context(), team, id)
			if err != nil {
				t.Fatal(err)
			}
			if over := p.State == Stopped; over != (want != "") || p.Reason != want || p.Copies[0].Reason != want {
				t.Errorf("%s: %q, its copy %q; want %q", p.State, p.Reason, p.Copies[0].Reason, want)
			}
		}
	}
	w.charged(run, 2, stays, "owner of a")
	w.quiet()
}

// Where programs are switched off, what is over goes all the same, and what is not is said.
func TestAWorkspaceWithProgramsOff(t *testing.T) {
	w := newWorld(t)
	off := NewTables(w.pool)
	p := w.orders(Order{Image: "app", Stays: true})
	w.closes(home)
	if err := off.EndWorkspace(t.Context(), home); !errors.Is(err, errNotOver) {
		t.Fatalf("one still waits: %v", err)
	}
	if _, err := w.s.Stop(t.Context(), home, p.ID); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if err := off.EndWorkspace(t.Context(), home); err != nil {
		t.Fatal(err)
	}
	if found := w.rows(home, p.ID); len(found) > 0 {
		t.Errorf("still there: %v", found)
	}
}

// Where programs are switched off nobody can end what a person has ordered in the team of others. So the deletion
// waits, as it does for a workspace, and does not leave the team with a program that goes on when they are on again.
func TestAPersonWithProgramsOff(t *testing.T) {
	w := newWorld(t)
	w.ledger.Grant(team, 10*credit.Grid)
	off := NewTables(w.pool)
	hers := Customer{WorkspaceID: team, UserID: strings.ToUpper(customer), KeyName: "programs:" + team}
	p := w.ordersAs(hers, "", Order{Image: "app", Stays: true})
	if err := off.EndPerson(t.Context(), colleague); err != nil {
		t.Fatalf("a colleague has ordered nothing: %v", err)
	}
	if err := off.EndPerson(t.Context(), customer); !errors.Is(err, errNotOver) {
		t.Fatalf("one still waits: %v", err)
	}
	w.sql(`UPDATE programs SET ended_at = now() WHERE id = $1`, p.ID)
	if err := off.EndPerson(t.Context(), customer); !errors.Is(err, errNotOver) {
		t.Fatalf("one is over, and nobody has paid for it: %v", err)
	}
	w.sql(`UPDATE programs SET ended_at = NULL WHERE id = $1`, p.ID)
	if _, err := w.s.Stop(t.Context(), team, p.ID); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if err := off.EndPerson(t.Context(), customer); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Get(t.Context(), team, p.ID); err != nil {
		t.Errorf("it stays in the list of the team: %v", err)
	}
}

// What ioGrid runs for its customers, as the models of AI, does not end with the one who has pressed the button.
func TestAPersonWhoHasOrderedForIoGrid(t *testing.T) {
	w := newWorld(t)
	p := w.ordersAs(Customer{WorkspaceID: ours, UserID: customer, KeyName: "ours"}, "", Order{Image: "app", Stays: true})
	w.comesTo(w.newestRun(p.ID, 1), "a", "ready")
	for name, end := range map[string]func(context.Context, string) error{"on": w.s.EndPerson, "off": NewTables(w.pool).EndPerson} {
		if err := end(t.Context(), customer); err != nil {
			t.Errorf("programs are %s: %v", name, err)
		}
	}
	if now, err := w.s.Get(t.Context(), ours, p.ID); err != nil || now.State != "ready" {
		t.Errorf("%+v, %v", now, err)
	}
	w.closes(ours) // but with its workspace
	if err := w.endsWorkspace(ours, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	w.quiet()
}

// sql changes a row as nothing here would.
func (w *world) sql(text string, args ...any) {
	w.Helper()
	if tag, err := w.pool.Exec(w.Context(), text, args...); err != nil || tag.RowsAffected() != 1 {
		w.Fatalf("%s: %v, %v", text, tag, err)
	}
}

// The queue has lost a run, as after an error of ours: it ends here all the same.
func TestAWorkspaceWhoseRunTheQueueDoesNotKnow(t *testing.T) {
	w := newWorld(t)
	p := w.orders(Order{Image: "app", Stays: true})
	w.queue.mu.Lock()
	w.queue.runs = map[string]*queued{}
	w.queue.mu.Unlock()
	if _, err := w.queue.LookupProgram(t.Context(), w.runOf(p.ID)); !errors.Is(err, workloadclient.ErrUnknownBuild) {
		t.Fatal(err)
	}
	w.closes(home)
	if err := w.endsWorkspace(home, 10*time.Second); err != nil {
		t.Fatal(err)
	}
}

// runOf is the run of a program as the table has it.
func (w *world) runOf(program string) (id string) {
	w.Helper()
	if err := w.pool.QueryRow(w.Context(), `SELECT id FROM program_runs WHERE program_id = $1`, program).Scan(&id); err != nil {
		w.Fatal(err)
	}
	return id
}
