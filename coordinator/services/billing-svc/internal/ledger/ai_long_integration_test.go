//go:build integration

package ledger

import (
	"errors"
	"testing"
	"time"
)

// A pass straight to a computer is one call, and its receipts may come hours later. So it says itself how long it is held.
func TestACallSaysHowLongItIsHeld(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 2)
	usual := aCall(ws, 30)
	long, lost := usual.next(50), usual.next(40)
	long.LostAfter, lost.LostAfter = 6*time.Hour, 6*time.Hour
	for _, c := range []AICall{usual, long, lost, long} { // one of them is asked twice
		l.begins(t, c)
	}
	other := long
	other.LostAfter = 0
	if _, err := l.BeginAI(t.Context(), other); codeOf(err) != OtherContent {
		t.Errorf("the same call with another time: %v", err)
	}
	l.leaves(t, ws, Grid-120*unit, 120*unit)

	l.ages(t, 31*time.Minute) // who says nothing has half an hour, as before
	l.leaves(t, ws, Grid-90*unit, 90*unit)
	l.ages(t, 5*time.Hour)
	l.leaves(t, ws, Grid-90*unit, 90*unit)
	// What it has used still counts, and the rest is there again in the same moment, however long it might have been held.
	l.ends(t, long, 45, 45)
	l.leaves(t, ws, Grid-85*unit, 85*unit)
	l.ages(t, 30*time.Minute)
	l.leaves(t, ws, Grid-45*unit, 0)
	his := Sum{Builds: 1, Amount: 45 * unit / 100 * 85}
	l.shows(t, long.Owner, his, map[string]Sum{Payable: his})
	l.ends(t, lost, 40, 0) // too late now
}

// Whoever wants to leave something for its other calls gets a no before it takes that too, and hears what is free.
func TestACallLeavesSomethingFree(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 2)
	refused := func(c AICall, code string) {
		t.Helper()
		no := (*Refusal)(nil)
		a, err := l.Account(t.Context(), ws)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.BeginAI(t.Context(), c); !errors.As(err, &no) || no.Code != code || no.Needed != int64(c.Units)*unit || no.Available != a.Available {
			t.Errorf("%d units that leave %d: %+v", c.Units, c.Leave, no)
		}
	}
	c := aCall(ws, 701)
	c.Leave = 300
	refused(c, TryAgainLater)
	c.Units = 700
	l.begins(t, c)
	l.leaves(t, ws, Grid-700*unit, 700*unit) // what it leaves is not held
	n := c.next(20)
	n.Leave = 281
	refused(n, TryAgainLater)
	n.Leave = 280
	l.begins(t, n)
	refused(c.next(1001), InsufficientCredit)
	l.ends(t, c, 0, 0)
	l.ends(t, n, 20, 20)
}

// 500 passes that wait for their receipts for hours keep no other hold from being closed.
func TestHoldsThatWaitTakeNoPlaces(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 4)
	c := aCall(ws, 1)
	c.LostAfter = 6 * time.Hour
	l.begins(t, c)
	if _, err := l.pool.Exec(t.Context(), `
		WITH h AS (INSERT INTO credit_hold (build_id, workspace_id, api_key, price, reserved_minutes, first_minutes, kind)
		           SELECT md5(n::text), $1, 'ci', 0, 1, 1, 'ai' FROM generate_series(1, 500) n RETURNING build_id),
		     a AS (INSERT INTO ai_hold (build_id, workspace_id, api_key, run_id, provider_id, owner_user_id)
		           SELECT build_id, $1, 'ci', build_id, $2, $3 FROM h RETURNING build_id)
		SELECT count(*) FROM a`, ws, c.Provider, c.Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := l.pool.Exec(t.Context(), `INSERT INTO ai_call (call_id, build_id, held, lost_after)
		SELECT md5('call ' || build_id), build_id, 1, interval '6 hours' FROM ai_hold WHERE run_id = build_id`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.pool.Exec(t.Context(), `UPDATE ai_hold SET last_call_at = last_call_at - interval '1 hour' WHERE run_id = build_id`); err != nil {
		t.Fatal(err)
	}
	l.ends(t, c, 1, 1)
	l.ages(t, 11*time.Minute)
	l.leaves(t, ws, 2*Grid-unit, 0)
}
