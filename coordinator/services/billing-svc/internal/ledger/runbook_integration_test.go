//go:build integration

package ledger

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// ofTheRunbook returns the lines of SQL number n of its section about a restore.
func ofTheRunbook(t *testing.T, n int) string {
	t.Helper()
	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, part, _ := strings.Cut(string(text), "\n### 10.4 After a restore of the database\n")
	part, _, _ = strings.Cut(part, "\n### ")
	all := strings.Split(part, "```sql\n")
	if len(all) != 3 {
		t.Fatalf("section 10.4 of the runbook has lines of SQL in %d places, not in 2", len(all)-1)
	}
	lines, _, _ := strings.Cut(all[n+1], "```")
	return lines
}

// After a restore the chain knows of payouts that the books have lost. The runbook says how a
// person enters them; this runs those very lines, because nobody tries them before that day.
func TestTheRunbookEntersLostPayouts(t *testing.T) {
	lines := ofTheRunbook(t, 0)
	l := paying(t, 10, 1000, 10000)
	owner, wallet := uuid.New(), newWallet()
	l.setUsable(t, owner, wallet)
	builds := l.hours(t, l.funded(t, 1000), owner, 4)

	filled := func(amount, transaction string) string {
		s := strings.NewReplacer(
			"<owner>", owner.String(),
			"<amount>", amount,
			"<day>", time.Now().UTC().Format(time.DateOnly),
			"<wallet>", wallet.address,
			"<transaction>", transaction,
			"<your name>", "somebody",
		).Replace(lines)
		if strings.Contains(s, "'<") {
			t.Fatalf("the runbook has a blank that this test does not fill:\n%s", s)
		}
		return s
	}
	// Two on one day, as the rhythm of the test network makes them.
	l.exec(t, filled("51000000000", "the-first-one")) // two of the four hours
	l.exec(t, filled("25500000000", "the-second-one"))
	all := l.payouts(t, owner)
	if len(all) != 2 || !slices.Equal(all[0].Builds, sorted(builds[:2]...)) || !slices.Equal(all[1].Builds, builds[2:3]) {
		t.Fatalf("entered: %+v, want the three oldest of %v", all, builds)
	}
	for i, p := range all {
		if !p.Paid || p.Returned || p.Amount != int64(2-i)*anHour || p.Wallet != wallet.address {
			t.Errorf("entered: %+v", p)
		}
	}
	// The next one pays what is left and nothing of that again.
	l.tomorrow(t)
	l.day(t)
	all = l.payouts(t, owner)
	if len(all) != 3 || all[2].Amount != anHour || !slices.Equal(all[2].Builds, builds[3:]) {
		t.Fatalf("the one after: %+v, want only the build %v", all, builds[3:])
	}
	if err := l.checkBooks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms about the books", n)
	}
}

// What a customer sent is lost in the same way, and he has it in his balance a second time. When
// he has spent of it since, the balance goes below zero, as when a payment is given back.
func TestTheRunbookEntersALostSend(t *testing.T) {
	for _, c := range []struct{ had, left, takenBack int64 }{{100, 60, 0}, {40, 0, 0}, {10, -30, 30}} {
		t.Run(fmt.Sprintf("of %d", c.had), func(t *testing.T) { lostSend(t, c.had, c.left, c.takenBack) })
	}
}

func lostSend(t *testing.T, had, left, takenBack int64) {
	l := sending(t, 1000, 10_000)
	ws, by, w := l.someone(t, had)
	filled := strings.NewReplacer(
		"<owner>", by.String(),
		"<workspace>", ws.String(),
		"<amount>", "40000000000",
		"<wallet>", w.Address,
		"<transaction>", "the-lost-one",
		"<your name>", "somebody",
	).Replace(ofTheRunbook(t, 1))
	if strings.Contains(filled, "'<") {
		t.Fatalf("the runbook has a blank that this test does not fill:\n%s", filled)
	}
	l.exec(t, filled)
	l.left(t, ws, left)
	if n := l.count(t, `credit_account WHERE workspace_id = $1 AND taken_back = $2`, ws, takenBack*Grid); n != 1 {
		t.Errorf("not %d GRID count as taken back", takenBack)
	}
	can := l.can(t, ws, by)
	if can.Most != max(left, 0)*Grid {
		t.Errorf("he can send %+v", can)
	}
	last := can.Last
	if last == nil || last.State != SendArrived || last.Amount != 40*Grid || last.Signature == nil || *last.Signature != "the-lost-one" {
		t.Errorf("entered: %+v", last)
	}
	if err := l.checkBooks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms about the books", n)
	}
	// It is paid, so nothing brings it back.
	if _, err := l.pool.Exec(t.Context(), `SELECT payout_return(payout_id, 'x') FROM wallet_send`); err == nil {
		t.Error("it can be given back")
	}
	l.left(t, ws, left)
}
