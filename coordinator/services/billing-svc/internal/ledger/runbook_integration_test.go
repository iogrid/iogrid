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
	"github.com/jackc/pgx/v5"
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

// An older billing-svc raises an alarm for each phone with minutes at the low price. The runbook
// has the lines that tell a false one from a true one; this runs those very lines.
func TestTheRunbookTellsAFalseAlarm(t *testing.T) {
	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(text), "\n*False alarms after that:*")
	_, after, _ = strings.Cut(after, "```sql\n")
	lines, _, whole := strings.Cut(after, "```")
	if !whole || !strings.Contains(lines, "minutes_cost") {
		t.Fatalf("not the lines of the runbook:\n%s", lines)
	}

	l := fresh(t, wide)
	ws := l.funded(t, 1000)
	wrong := func() []string {
		t.Helper()
		rows, err := l.pool.Query(t.Context(), lines)
		if err != nil {
			t.Fatal(err)
		}
		builds, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return sorted(builds...)
	}
	// Good books: a phone that ended, one that runs, one that was paid back, a build.
	ended, runs, back := l.opens(t, ws, "a", base()), l.opens(t, ws, "b", base()), l.opens(t, ws, "c", base())
	l.runs(t, ended, 60)
	l.goesOn(t, runs, 60)
	l.runs(t, back, 60)
	if _, err := l.Refund(t.Context(), back.id, who, "a test"); err != nil {
		t.Fatal(err)
	}
	build := l.charged(t, ws, uuid.New(), uuid.New(), time.Hour)
	const older = `(SELECT h.build_id FROM earning e JOIN credit_hold h ON h.build_id = e.build_id
		GROUP BY h.build_id HAVING sum(e.charged) <> h.price * sum(e.minutes)) alarms`
	if n := l.count(t, older); n != 3 {
		t.Errorf("the older version raises %d alarms, and the runbook speaks of one for each of the 3 phones", n)
	}
	if got := wrong(); len(got) != 0 {
		t.Errorf("the books are right, and the runbook calls %v wrong", got)
	}

	// Whatever the look of this version finds, the lines find too. The charge fits the wrong
	// minutes, so that nothing else gives them away.
	moved := func(minutes, low string) string {
		return `UPDATE earning e SET minutes = e.minutes ` + minutes + `, low_minutes = e.low_minutes ` + low + `,
			charged = minutes_cost(h.price, h.low_price, e.minutes ` + minutes + `, e.low_minutes ` + low + `)
			FROM credit_hold h WHERE h.build_id = e.build_id AND e.build_id = $1
			 AND e.closed_at = (SELECT min(o.closed_at) FROM earning o WHERE o.build_id = $1)`
	}
	for name, sql := range map[string][2]string{
		"a charge":             {`UPDATE earning SET charged = charged + 1 WHERE build_id = $1`, `UPDATE earning SET charged = charged - 1 WHERE build_id = $1`},
		"the minutes":          {moved("+ 1", ""), moved("- 1", "")},
		"the low minutes":      {moved("", "+ 1"), moved("", "- 1")},
		"another owner":        {`UPDATE earning SET provider_id = gen_random_uuid() WHERE build_id = $1`, `UPDATE earning e SET provider_id = h.provider_id FROM credit_hold h WHERE h.build_id = e.build_id AND e.build_id = $1`},
		"back without a cause": {`UPDATE earning SET reversed_at = now() WHERE build_id = $1`, `UPDATE earning SET reversed_at = NULL WHERE build_id = $1`},
	} {
		t.Run(name, func(t *testing.T) {
			for _, id := range []string{ended.id, build} {
				l.around(t, sql[0], id)
				if got := wrong(); !slices.Equal(got, []string{id}) {
					t.Errorf("wrong is %s, and the runbook names %v", id, got)
				}
				l.around(t, sql[1], id)
			}
		})
	}
	if got := wrong(); len(got) != 0 {
		t.Errorf("put right again, and the runbook calls %v wrong", got)
	}

	// The newer version is back. False alarms of the older one, open or closed, are taken away, and
	// the next look raises again what is wrong by now. What is about something else stays.
	_, after, _ = strings.Cut(after, "```sql\n")
	takeAway, _, whole := strings.Cut(after, "```")
	if !whole || !strings.HasPrefix(takeAway, "DELETE FROM alarm") {
		t.Fatalf("not the lines of the runbook:\n%s", takeAway)
	}
	for id, closed := range map[string]bool{ended.id: true, runs.id: false} {
		l.exec(t, `INSERT INTO alarm (kind, reference, text, closed_at) VALUES ('books_do_not_balance', $1,
			'Build ' || $1 || ': its earning does not fit its charge and its refund.', CASE WHEN $2::boolean THEN now() END)`, id, closed)
	}
	l.exec(t, `INSERT INTO alarm (kind, reference, text, closed_at) VALUES ('books_do_not_balance', $1::text,
		'The balance of workspace ' || $1::text || ' does not fit its entries and its open holds.', now())`, ws.String())
	l.exec(t, `INSERT INTO alarm (kind, reference, text) VALUES ('books_do_not_balance', 'another', 'Payout another does not fit its builds.'),
		('another', $1, 'Something else about this build.')`, ended.id)
	l.around(t, `UPDATE earning SET charged = charged + 1 WHERE build_id = $1`, ended.id)
	l.around(t, `UPDATE credit_account SET available = available + 1 WHERE workspace_id = $1`, ws)
	books := func(want ...string) {
		t.Helper()
		if err := l.checkBooks(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows, err := l.pool.Query(t.Context(), `SELECT reference FROM alarm WHERE closed_at IS NULL`)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(sorted(got...), sorted(want...)) {
			t.Errorf("open are the alarms about %v (%v), want %v", got, err, want)
		}
	}
	books(runs.id, "another", ended.id) // the two true ones are hidden by closed ones
	l.exec(t, takeAway)
	books(ended.id, ws.String(), "another", ended.id)

	l.around(t, `UPDATE earning SET charged = charged - 1 WHERE build_id = $1`, ended.id)
	l.around(t, `UPDATE credit_account SET available = available - 1 WHERE workspace_id = $1`, ws)
	l.exec(t, `DELETE FROM alarm`)
	books()
}

// Whoever connects a wallet while an older billing-svc runs is paid to it and leaves no choice. The
// runbook writes it before the newer one comes back; this runs those very lines.
func TestTheRunbookWritesTheChoice(t *testing.T) {
	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, part, _ := strings.Cut(string(text), "\n### 10.8 Earnings go into the balance\n")
	_, part, _ = strings.Cut(part, "```sql\n")
	lines, _, _ := strings.Cut(part, "```")
	if strings.Count(lines, "'<since>'") != 1 {
		t.Fatalf("section 10.8 of the runbook has other lines:\n%s", lines)
	}

	// A wallet through Ping leaves no choice, as every wallet did with the version before.
	l := connecting(t)
	before, during, chose := uuid.New(), uuid.New(), uuid.New()
	l.connects(t, before, newWallet())
	var since string
	if err := l.pool.QueryRow(t.Context(), `SELECT clock_timestamp()::text`).Scan(&since); err != nil {
		t.Fatal(err)
	}
	l.connects(t, during, newWallet())
	l.connects(t, chose, newWallet())
	l.chooses(t, chose, ToBalance)
	for range 2 {
		l.exec(t, strings.Replace(lines, "<since>", since, 1))
	}
	for owner, want := range map[uuid.UUID]string{before: ToBalance, during: ToWallet, chose: ToBalance} {
		if to, _, err := l.GoesTo(t.Context(), owner); err != nil || to != want {
			t.Errorf("the earnings go to %q, %v; want %q", to, err, want)
		}
	}
	if n := l.count(t, `earning_choice`); n != 2 {
		t.Errorf("%d choices, want 2", n)
	}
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
