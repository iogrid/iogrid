//go:build integration

package ledger

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// After a restore the chain knows of payouts that the books have lost. The runbook says how a
// person enters them; this runs those very lines, because nobody tries them before that day.
func TestTheRunbookEntersLostPayouts(t *testing.T) {
	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, part, _ := strings.Cut(string(text), "\n### 10.4 After a restore of the database\n")
	part, _, _ = strings.Cut(part, "\n### ")
	_, part, _ = strings.Cut(part, "```sql\n")
	lines, _, found := strings.Cut(part, "```")
	if !found {
		t.Fatal("section 10.4 of the runbook has no lines of SQL")
	}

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
