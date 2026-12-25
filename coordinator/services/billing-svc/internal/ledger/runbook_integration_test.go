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

// After a restore the chain knows of a payout that the books have lost. The runbook says how a
// person enters it; this runs those very lines, because nobody tries them before that day.
func TestTheRunbookEntersALostPayout(t *testing.T) {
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
	builds := l.hours(t, l.funded(t, 1000), owner, 3)

	lines = strings.NewReplacer(
		"<owner>", owner.String(),
		"<amount>", "51000000000", // two of the three hours
		"<day>", time.Now().UTC().Format(time.DateOnly),
		"<wallet>", wallet.address,
		"<transaction>", "the-lost-one",
		"<your name>", "somebody",
	).Replace(lines)
	if strings.Contains(lines, "'<") {
		t.Fatalf("the runbook has a blank that this test does not fill:\n%s", lines)
	}
	l.exec(t, lines)

	p := l.one(t, owner)
	if !p.Paid || p.Returned || p.Amount != 2*anHour || p.Wallet != wallet.address || !slices.Equal(p.Builds, sorted(builds[:2]...)) {
		t.Fatalf("entered: %+v, want the two oldest of %v", p, builds)
	}
	// The next day pays what is left and nothing of that again.
	l.tomorrow(t)
	l.day(t)
	all := l.payouts(t, owner)
	if len(all) != 2 || all[1].Amount != anHour || !slices.Equal(all[1].Builds, builds[2:]) {
		t.Fatalf("the day after: %+v, want only the build %v", all, builds[2:])
	}
	if err := l.checkBooks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms about the books", n)
	}
}
