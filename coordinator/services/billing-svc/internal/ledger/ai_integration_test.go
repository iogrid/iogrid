//go:build integration

package ledger

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

const unit = Grid / 1000

// aCall is a call of a customer at one run on another person's computer.
func aCall(ws uuid.UUID, units int) AICall {
	customer := uuid.New()
	return AICall{ID: build(), Workspace: ws, APIKey: "ci", Run: build(), Provider: uuid.New(), Owner: uuid.New(), OrderedBy: &customer, Units: units}
}

// next is one more call of the same key at the same run.
func (c AICall) next(units int) AICall {
	c.ID, c.Units = build(), units
	return c
}

func (l *Ledger) begins(t *testing.T, c AICall) {
	t.Helper()
	if free, err := l.BeginAI(t.Context(), c); err != nil || free {
		t.Fatalf("a call of %d units: free %v, %v", c.Units, free, err)
	}
}

func (l *Ledger) ends(t *testing.T, c AICall, units int, want int64) {
	t.Helper()
	if charged, err := l.EndAI(t.Context(), c.ID, c.Workspace, units); err != nil || charged != want*unit {
		t.Fatalf("a call that used %d of %d units is charged %d, %v; want %d", units, c.Units, charged, err, want*unit)
	}
}

// ages makes the holds, their slices and their calls so much older.
func (l *Ledger) ages(t *testing.T, by time.Duration) {
	t.Helper()
	for _, q := range []string{
		`UPDATE credit_hold SET created_at = created_at - $1::interval, renewed_at = renewed_at - $1::interval WHERE closed_at IS NULL`,
		`UPDATE ai_hold SET last_call_at = last_call_at - $1::interval`, `UPDATE ai_call SET began_at = began_at - $1::interval`,
	} {
		if _, err := l.pool.Exec(t.Context(), q, by); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.closeAI(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// A loop of a customer cannot use up all of his credit in an hour: the calls of a workspace have a limit for a day,
// whichever key and model they have. What is open counts with the most that it may cost.
func TestCallsForAIHaveALimitForADay(t *testing.T) {
	limits := wide
	limits.AIPerDay = 100 * unit
	l := fresh(t, limits)
	ws := l.funded(t, 20)
	refused := func(c AICall) {
		t.Helper()
		no := (*Refusal)(nil)
		if _, err := l.BeginAI(t.Context(), c); !errors.As(err, &no) || no.Code != DailyLimitReached || no.Needed != 100*unit {
			t.Errorf("%d units more: %v", c.Units, err)
		}
	}

	first, other := aCall(ws, 60), aCall(ws, 40)
	other.APIKey = "another"
	l.begins(t, first)
	refused(aCall(ws, 41))
	l.begins(t, other)
	refused(first.next(1))
	l.begins(t, other)     // one that is open goes on, also when it is asked twice
	l.ends(t, first, 5, 5) // it gives back what it did not use
	l.begins(t, first.next(55))
	refused(first.next(1))
	l.begins(t, aCall(l.funded(t, 20), 100)) // another workspace has its own

	// A day after the end of a hold its calls count no more.
	l.ends(t, other, 40, 40)
	l.ages(t, 31*time.Minute) // the open one is lost, and free
	if _, err := l.pool.Exec(t.Context(), `UPDATE credit_hold SET closed_at = closed_at - interval '23 hours'`); err != nil {
		t.Fatal(err)
	}
	refused(aCall(ws, 56))
	if _, err := l.pool.Exec(t.Context(), `UPDATE credit_hold SET closed_at = closed_at - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	l.begins(t, aCall(ws, 100))
}

// leaves checks what can be spent and what is held.
func (l *Ledger) leaves(t *testing.T, ws uuid.UUID, available, reserved int64) {
	t.Helper()
	a, err := l.Account(t.Context(), ws)
	if err != nil || a.Available != available || a.Reserved != reserved {
		t.Errorf("%d can be spent and %d is held (%v), want %d and %d", a.Available, a.Reserved, err, available, reserved)
	}
}

func TestACallForAIIsChargedOnce(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 2) // 1 GRID: 1000 units
	first := aCall(ws, 30)
	l.begins(t, first)
	l.begins(t, first) // the answer was lost
	l.leaves(t, ws, Grid-30*unit, 30*unit)

	second := first.next(20)
	l.begins(t, second)
	l.leaves(t, ws, Grid-50*unit, 50*unit)
	l.ends(t, first, 7, 7)
	l.ends(t, first, 7, 7)
	l.ends(t, first, 9, 7) // what was said first stays
	l.leaves(t, ws, Grid-27*unit, 27*unit)
	l.ends(t, second, 25, 20) // never more than it holds
	usedNow := func(want int64) {
		t.Helper()
		if a, err := l.Account(t.Context(), ws); err != nil || a.ProgramsUsed != want*unit {
			t.Errorf("the account says %d are used, %v, want %d units", a.ProgramsUsed, err, want)
		}
	}
	usedNow(27) // the customer sees it at once, and not when the hold is closed

	other := first
	other.Units = 31
	if _, err := l.BeginAI(t.Context(), other); codeOf(err) != OtherContent {
		t.Errorf("the id of a call for another one: %v", err)
	}
	if _, err := l.EndAI(t.Context(), build(), ws, 1); codeOf(err) != UnknownCall {
		t.Errorf("the end of a call that nobody began: %v", err)
	}
	if _, err := l.EndAI(t.Context(), first.ID, uuid.New(), 1); codeOf(err) != UnknownCall {
		t.Errorf("the end of the call of another workspace: %v", err)
	}

	l.ages(t, 11*time.Minute)
	l.leaves(t, ws, Grid-27*unit, 0)
	var entries int
	if err := l.pool.QueryRow(t.Context(), `SELECT count(*) FROM credit_entry WHERE workspace_id = $1 AND kind <> 'grant'`, ws).Scan(&entries); err != nil || entries != 2 {
		t.Errorf("%d entries for two calls, %v; want one hold and its close", entries, err)
	}
	his := Sum{Builds: 1, Amount: 27 * unit / 100 * 85}
	l.shows(t, first.Owner, his, map[string]Sum{Payable: his})
	l.ends(t, second, 3, 20) // also after its hold was closed
	usedNow(0)

	// Both of them read that it was AI. Its units are no minutes.
	if b, err := l.Balance(t.Context(), ws); err != nil || !b.Lines[0].AI || b.Lines[0].Minutes != 0 || b.Lines[0].Amount != -27*unit || b.Lines[1].AI {
		t.Errorf("the lines are %+v, %v", b.Lines, err)
	}
	if e, err := l.EarningBuilds(t.Context(), first.Owner, Which{Limit: 5}); err != nil || len(e) != 1 || !e[0].AI || e[0].Program || e[0].Phone || e[0].Minutes != 0 {
		t.Errorf("he earned %+v, %v", e, err)
	}
}

func codeOf(err error) string {
	var no *Refusal
	errors.As(err, &no)
	if no == nil {
		return ""
	}
	return no.Code
}

func TestTheOwnerEarnsWhileTheCallsGoOn(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 2)
	c := aCall(ws, 10)
	l.begins(t, c)
	l.ends(t, c, 4, 4)
	l.shows(t, c.Owner, Sum{}, nil) // no slice is over

	// A call that goes on keeps the hold open. The one that ends after ten minutes closes a slice.
	long := c.next(100)
	l.begins(t, long)
	l.ages(t, 11*time.Minute)
	again := c.next(10)
	l.begins(t, again)
	l.ends(t, again, 5, 5)
	part := Sum{Builds: 1, Amount: 9 * unit / 100 * 85}
	l.shows(t, c.Owner, part, map[string]Sum{Payable: part})
	l.leaves(t, ws, Grid-109*unit, 109*unit)

	// Whoever made the long call is gone. It is free, and the rest is as it was.
	l.ages(t, 31*time.Minute)
	l.leaves(t, ws, Grid-9*unit, 0)
	if _, err := l.EndAI(t.Context(), long.ID, ws, 50); err != nil {
		t.Errorf("the late end of a call that was given up: %v", err)
	}
	l.shows(t, c.Owner, part, map[string]Sum{Payable: part})

	// After a day a new hold takes the calls, and the old one is closed.
	c = c.next(10)
	l.begins(t, c)
	l.ends(t, c, 1, 1)
	if _, err := l.pool.Exec(t.Context(), `UPDATE credit_hold SET created_at = created_at - interval '25 hours' WHERE closed_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	c = c.next(10)
	l.begins(t, c)
	if err := l.closeAI(t.Context()); err != nil {
		t.Fatal(err)
	}
	var open, closed int
	if err := l.pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE closed_at IS NULL), count(*) FILTER (WHERE closed_at IS NOT NULL)
		FROM credit_hold WHERE kind = 'ai'`).Scan(&open, &closed); err != nil || open != 1 || closed != 2 {
		t.Errorf("%d holds are open and %d closed, %v; want 1 and 2", open, closed, err)
	}
	l.ends(t, c, 2, 2)
}

func TestWhoMayNotCallForAI(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 2)

	own := aCall(ws, 10)
	own.OrderedBy = &own.Owner
	if free, err := l.BeginAI(t.Context(), own); err != nil || !free {
		t.Errorf("a call at one's own computer: free %v, %v", free, err)
	}
	l.leaves(t, ws, Grid, 0)

	if _, err := l.BeginAI(t.Context(), aCall(ws, 1001)); codeOf(err) != InsufficientCredit {
		t.Errorf("a call that costs more than there is: %v", err)
	}
	c := aCall(ws, 600)
	l.begins(t, c)
	var no *Refusal
	if _, err := l.BeginAI(t.Context(), c.next(600)); !errors.As(err, &no) || no.Code != TryAgainLater || no.Reason != "credit" {
		t.Errorf("a call while another one holds the credit: %v", err)
	}
	if err := l.Freeze(t.Context(), ws, true, who, "a test"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.BeginAI(t.Context(), c.next(1)); codeOf(err) != AccountFrozen {
		t.Errorf("a call of a frozen workspace: %v", err)
	}
	l.ends(t, c, 600, 600) // what began goes on and is charged

	revoked := aCall(l.funded(t, 2), 1)
	revoked.APIKey = uuid.NewString()
	if _, err := l.BeginAI(t.Context(), revoked); codeOf(err) != KeyRevoked {
		t.Errorf("a call with a key that is not there: %v", err)
	}

	// Two programs of the same workspace, or two keys, never share a hold.
	if _, err := l.BeginAI(t.Context(), aCall(uuid.New(), 1)); codeOf(err) != InsufficientCredit {
		t.Errorf("a call without any credit: %v", err)
	}
}

func TestManyCallsForAIAtOnce(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 2)
	first := aCall(ws, 10)
	const calls = 60
	var all sync.WaitGroup
	for range calls {
		all.Go(func() {
			c := first.next(10)
			for range 2 { // each of them comes twice
				if _, err := l.BeginAI(t.Context(), c); err != nil {
					t.Error(err)
				}
			}
			for range 2 {
				if _, err := l.EndAI(t.Context(), c.ID, ws, 3); err != nil {
					t.Error(err)
				}
			}
		})
	}
	all.Wait()
	l.leaves(t, ws, Grid-3*calls*unit, 3*calls*unit)
	l.ages(t, 11*time.Minute)
	l.leaves(t, ws, Grid-3*calls*unit, 0)
	his := Sum{Builds: 1, Amount: 3 * calls * unit / 100 * 85}
	l.shows(t, first.Owner, his, map[string]Sum{Payable: his})
}

func TestARefundOfCallsForAI(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 2)
	c := aCall(ws, 10)
	l.begins(t, c)
	l.ends(t, c, 8, 8)
	var hold string
	if err := l.pool.QueryRow(t.Context(), `SELECT build_id FROM ai_hold`).Scan(&hold); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Refund(t.Context(), hold, who, "a test"); err != nil {
		t.Fatal(err)
	}
	l.leaves(t, ws, Grid, 0)
	// The next call opens another hold.
	n := c.next(10)
	l.begins(t, n)
	l.ends(t, n, 2, 2)
	l.ages(t, 11*time.Minute)
	l.leaves(t, ws, Grid-2*unit, 0)
}
