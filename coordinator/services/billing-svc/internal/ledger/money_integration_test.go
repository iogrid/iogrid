//go:build integration

package ledger

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (l *Ledger) do(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := l.pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// back is what Ping says when it has given back so many units of a receipt.
func back(units int) func(*Money) {
	return func(m *Money) { m.GivenBack, m.Fault = units, SentBackAtPing }
}

// It is credit, and then Ping says something else. Only what went back to the buyer is taken
// back, at once and once, by an entry of its own. All the rest stays credit, and a person
// hears of it.
func TestWhatIsCreditStaysCredit(t *testing.T) {
	l := fresh(t, wide)
	for name, c := range map[string]struct {
		then  func(*Money) // nil: Ping does not name it
		left  int64        // GRID of 3
		odd   string       // what the alarm is about, when it stays as it is
		state string
	}{
		"nothing new":             {func(*Money) {}, 3, "", "added"},
		"given back":              {back(3), 0, "", "taken_back"},
		"a third is given back":   {back(1), 2, "", "added"},
		"more than there was":     {back(4), 0, "", "taken_back"},
		"a smaller amount":        {units(1), 3, Changed, "added"},
		"a larger amount":         {units(4), 3, Changed, "added"},
		"a smaller sum":           {func(m *Money) { m.Amount = "1" }, 3, Changed, "added"},
		"another transaction":     {outside("tx_other"), 3, Changed, "added"},
		"another currency":        {func(m *Money) { m.Token = "EUR" }, 3, Changed, "added"},
		"it pays for nothing now": {wrong, 3, Changed, "added"},
		"it is a crumb now":       {crumb, 3, "gone", "added"},
		"the payer is restricted": {check(Restricted), 3, Restricted, "added"},
		"the check starts again":  {check(Unchecked), 3, Unchecked, "added"},
		"it was only played":      {played, 3, Changed, "added"},
		"another wallet":          {func(m *Money) { m.Fault = OtherWallet }, 3, OtherWallet, "added"},
		"a check nobody knows":    {check("maybe"), 3, "maybe", "added"},
		"a word nobody knows":     {func(m *Money) { m.Fault = UnknownValue }, 3, UnknownValue, "added"},
		"it is not there":         {nil, 3, "gone", "added"},
	} {
		t.Run(name, func(t *testing.T) {
			ws := l.funded(t, 100)
			top := l.ordered(t, ws, 3)
			m := receipt(top)
			l.took(t, copyAt(top, 1, m))
			then := copyAt(top, 2)
			if c.then != nil {
				n := m
				c.then(&n)
				then = copyAt(top, 2, n)
			}
			for _, err := range l.atOnce(t, 10, func(int) error { _, err := l.Take(context.Background(), then); return err }) {
				refused(t, err, "", "")
			}
			l.took(t, copyAt(top, 1, m)) // from before that
			l.took(t, copyAt(top, 0))
			l.has(t, ws, 100+2*c.left, 0)
			l.is(t, top, c.state, c.left)
			if n := l.count(t, `credit_entry WHERE kind = 'topup' AND reference = $1 AND available = $2`, m.ID, 3*Grid); n != 1 {
				t.Error("the entry of the credit was changed")
			}
			went := map[bool]int{true: 1, false: 0}[c.left < 3]
			if n := l.count(t, `credit_entry WHERE kind = 'takeback' AND reference LIKE $1 AND available = $2 AND who = 'ping' AND why LIKE '%to the buyer'`,
				m.ID+" %", (c.left-3)*Grid); n != went {
				t.Errorf("%d entries that take it back, want %d", n, went)
			}
			if n := l.count(t, `alarm WHERE kind = 'ping_taken_back' AND reference LIKE $1`, m.ID+" %"); n != went {
				t.Errorf("%d alarms about what went back, want %d", n, went)
			}
			if n, want := l.count(t, `alarm WHERE kind = 'ping_changed' AND reference LIKE $1 || ' %' AND text LIKE '%Nothing was changed because of that.%'`, m.ID),
				map[bool]int{true: 1, false: 0}[c.odd != ""]; n != want || l.count(t, `alarm WHERE reference = $1`, m.ID+" "+c.odd) != want {
				t.Errorf("%d alarms that it looks different now, want %d", n, want)
			}
			if l.waits(t, m) != nil {
				t.Error("it stands on the list of what is no credit yet")
			}
		})
	}

	// It goes back in steps, and each step counts once.
	ws := l.funded(t, 100)
	top := l.ordered(t, ws, 3)
	m := receipt(top)
	l.took(t, copyAt(top, 1, m))
	for i, sent := range []int{1, 1, 3, 3} {
		n := m
		back(sent)(&n)
		l.took(t, copyAt(top, 2+i, n))
		l.has(t, ws, 100+2*int64(3-sent), 0)
	}
	if n := l.count(t, `alarm WHERE kind = 'ping_taken_back' AND reference LIKE $1`, m.ID+" %"); n != 2 {
		t.Errorf("%d alarms about two steps", n)
	}
	// Now Ping says that all of it is here. That is for a person to decide.
	l.took(t, copyAt(top, 9, m))
	l.took(t, copyAt(top, 10, m))
	l.has(t, ws, 100, 0)
	if n := l.count(t, `alarm WHERE reference LIKE $1 AND text LIKE '%give a grant%'`, m.ID+" good again %"); n != 1 {
		t.Errorf("%d alarms about credit that is good again, want 1", n)
	}
	// Ping tries once more, in two steps, and fails again. Who gave a grant hears of each.
	for i, c := range []struct {
		sent         int
		again, fails int
	}{{1, 1, 1}, {1, 1, 1}, {3, 2, 1}, {0, 2, 2}, {3, 3, 2}} {
		n := m
		if c.sent > 0 {
			back(c.sent)(&n)
		}
		l.took(t, copyAt(top, 11+i, n))
		l.has(t, ws, 100, 0)
		if a, b := l.count(t, `alarm WHERE reference LIKE $1 AND text LIKE '%3 GRID of it were taken back here all the same.%given them twice.'`, m.ID+" back again %"),
			l.count(t, `alarm WHERE reference LIKE $1`, m.ID+" good again %"); a != c.again || b != c.fails {
			t.Errorf("step %d: %d and %d alarms, want %d and %d", i, a, b, c.again, c.fails)
		}
	}
	// It fails once, and then more goes back than was taken before.
	top = l.ordered(t, ws, 3)
	m = receipt(top)
	l.took(t, copyAt(top, 1, m))
	for i, sent := range []int{1, 0, 2} {
		n := m
		if sent > 0 {
			back(sent)(&n)
		}
		l.took(t, copyAt(top, 2+i, n))
	}
	l.has(t, ws, 100+2, 0)
	if n := l.count(t, `alarm WHERE reference = $1 AND text LIKE '%given 1 GRID of it back%1 GRID of it were taken back here all the same.%given them twice.'`, fmt.Sprintf("%s %d", m.ID, 2*Grid)); n != 1 {
		t.Errorf("%d alarms that name the part of before, want 1", n)
	}
	back(3)(&m)
	l.took(t, copyAt(top, 5, m))
	l.has(t, ws, 100, 0)

	// What a person has booked goes back where he has booked it.
	lost := l.wish(t, ws, 2)
	other := l.funded(t, 100)
	m = receipt(lost)
	l.took(t, copyAt(lost, 1, m))
	if err := l.BookFromPing(t.Context(), l.waits(t, m).Number, other, who, "his other workspace"); err != nil {
		t.Fatal(err)
	}
	l.has(t, other, 100+2*unitMinutes, 0)
	back(2)(&m)
	l.took(t, copyAt(lost, 2, m))
	l.has(t, other, 100, 0)
	l.has(t, ws, 100, 0)

	// Test credit stays as well when this installation takes no test payments any more.
	top = l.ordered(t, ws, 3)
	m = receipt(top, func(m *Money) { m.Simulated = true })
	l.took(t, copyAt(top, 1, m))
	played(&m)
	l.took(t, copyAt(top, 2, m))
	l.has(t, ws, 100+3*unitMinutes, 0)
	if n := l.count(t, `alarm WHERE reference LIKE $1`, m.ID+" %"); n != 0 {
		t.Errorf("%d alarms about test credit of before, want 0", n)
	}
}

// The credit is spent when its payment goes back: the balance falls below zero, builds that
// run go on, and new ones wait until somebody has filled it up.
func TestCreditThatIsSpentIsTakenBack(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 10)
	top := l.ordered(t, ws, 100)
	m := receipt(top)
	l.took(t, copyAt(top, 1, m))
	runs := l.reserved(t, ws, 150)
	back(100)(&m)
	l.took(t, copyAt(top, 2, m))
	l.has(t, ws, 10-150, 150)
	if n := l.count(t, `alarm WHERE kind = 'ping_taken_back' AND text LIKE '%The balance is -70 GRID now. It was spent already: new builds wait until%'`); n != 1 {
		t.Errorf("%d alarms that name the balance, want 1", n)
	}

	// The build that runs may give some back, so a new one waits, and later there is a no.
	_, err := l.Reserve(t.Context(), order(ws, 1))
	refused(t, err, TryAgainLater, "credit")
	if h, code, err := l.Good(t.Context(), runs); err != nil || code != "" || h == nil {
		t.Errorf("the build that runs: %q, %v", code, err)
	}
	if _, err := l.Close(t.Context(), runs, ws, ran(100*time.Minute, uuid.New())); err != nil {
		t.Fatal(err)
	}
	l.has(t, ws, 10-100, 0)
	_, err = l.Reserve(t.Context(), order(ws, 1))
	if no := refused(t, err, InsufficientCredit, ""); no.Available != -45*Grid {
		t.Errorf("a new build is told that there is %d", no.Available)
	}

	// He may buy again, and a grant works, too.
	next := l.ordered(t, ws, 100)
	l.took(t, copyAt(next, 1, receipt(next)))
	l.has(t, ws, 10-100+100*unitMinutes, 0)
	l.reserved(t, ws, 60)
}

// The shop does not know a payment any more. That is no fault of the buyer: nothing is taken
// back, however long it lasts, and what waits goes on waiting.
func TestAPaymentIsNotFound(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 1)
	absent := Payment{Shop: 1, ID: copyAt(top, 0).ID, Reference: top.Reference(), Absent: true}
	m, waits := receipt(top), receipt(top, check(Unchecked))
	l.took(t, copyAt(top, 5, m, waits))
	for range 3 {
		l.took(t, absent)
		l.do(t, `UPDATE ping_money SET first_seen = first_seen - interval '40 days', changed_at = changed_at - interval '40 days'`)
		l.do(t, `UPDATE topup SET lost_at = lost_at - interval '40 days'`)
	}
	l.has(t, ws, 1+unitMinutes, 0)
	l.is(t, top, "checking", 1)
	if n := l.count(t, `alarm`); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}
	if n := l.count(t, `alarm WHERE kind = 'ping_lost_payment' AND text LIKE '%Credit that it gave stays.%'`); n != 1 {
		t.Errorf("%d alarms about a payment that is not found, want 1", n)
	}
	waits.Check = "clear"
	l.took(t, copyAt(top, 6, m, waits)) // and there it is again
	l.has(t, ws, 1+2*unitMinutes, 0)

	// Lost, without any money: nobody waits for ever.
	top = l.ordered(t, l.funded(t, 1), 1)
	l.took(t, Payment{Shop: 1, ID: copyAt(top, 0).ID, Reference: top.Reference(), Absent: true, Instead: "pay_test_new"})
	l.is(t, top, "help", 0)
	if n := l.count(t, `alarm WHERE kind = 'ping_lost_payment' AND reference = $1 AND text LIKE '%another one, pay_test_new.%'`, copyAt(top, 0).ID); n != 1 {
		t.Errorf("%d alarms that name both payments, want 1", n)
	}
	l.took(t, copyAt(top, 1))
	l.is(t, top, "waiting", 0)

	// Nobody here knows it, and Ping neither.
	l.took(t, Payment{Shop: 1, ID: "pay_test_nobody", Absent: true})
	if n := l.count(t, `alarm WHERE kind = 'ping_unknown_payment'`); n != 1 {
		t.Errorf("%d alarms about a payment that nobody knows, want 1", n)
	}
}

// Ping decides again about receipts that it has decided before. What was handled here is
// handled. What was not becomes credit when it is clear.
func TestPingDecidesASecondTime(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	credit, listed, less := receipt(top), receipt(top, check(Restricted)), receipt(top, units(3))
	l.took(t, copyAt(top, 1, credit, listed, less))
	if err := l.CloseFromPing(t.Context(), l.waits(t, less).Number, true, 1, who, "sent back"); err != nil {
		t.Fatal(err)
	}
	for i, c := range []string{Unchecked, Restricted, Unchecked, "clear", "clear"} {
		var all []Money
		for _, m := range []Money{credit, listed, less} {
			m.Check = c
			all = append(all, m)
		}
		l.took(t, copyAt(top, 2+i, all...))
		l.is(t, top, map[string]string{Unchecked: "checking", Restricted: "help", "clear": "added"}[c], map[bool]int64{true: 2, false: 1}[c == "clear"])
	}
	if n := l.count(t, `ping_money WHERE id = $1 AND state = 'sent_back' AND done_by = $2`, less.ID, who); n != 1 {
		t.Error("what a person has sent back was handled again")
	}
	l.took(t, copyAt(top, 20, credit, listed)) // nobody waits for the one that was sent back
	if n := l.count(t, `alarm WHERE kind = 'ping_changed' AND reference LIKE $1 || ' %'`, less.ID); n != 0 {
		t.Errorf("%d alarms about something that is done", n)
	}
	if n := l.count(t, `credit_entry WHERE kind IN ('topup', 'takeback')`); n != 2 {
		t.Errorf("%d entries, want one for each of two receipts", n)
	}
}

// The calls to one shop get their turns one after another, whoever makes them.
func TestTheTurnOfACall(t *testing.T) {
	l := fresh(t, wide)
	for _, wallet := range []string{"one", "two"} {
		if _, err := l.ShopAt(t.Context(), "https://pay.example.com", wallet); err != nil {
			t.Fatal(err)
		}
	}
	const apart = 10 * time.Second // so long that the time of the test itself is nothing
	turn := func(shop int64, order bool, most time.Duration) time.Duration {
		t.Helper()
		wait, ok, err := l.Turn(t.Context(), shop, order, apart, most)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return -1
		}
		return wait.Round(5 * time.Second)
	}
	waits := make([]time.Duration, 8)
	l.atOnce(t, len(waits), func(i int) error { waits[i] = turn(1, i%2 == 0, 65*time.Second); return nil })
	slices.Sort(waits)
	want := []time.Duration{-1, 0, 10 * time.Second, 20 * time.Second, 30 * time.Second, 40 * time.Second, 50 * time.Second, 60 * time.Second}
	if !slices.Equal(waits, want) {
		t.Errorf("eight calls at once wait for %v, want %v", waits, want)
	}
	if got := turn(1, false, 65*time.Second); got != -1 {
		t.Errorf("one more waits for %s, and nothing longer than a minute was to be reserved", got)
	}
	if got := turn(2, false, 0); got != 0 {
		t.Errorf("the other shop: %s", got)
	}

	l.do(t, `UPDATE ping_shop SET next_call = now()`)
	for _, c := range []struct {
		order         bool
		orders, reads time.Duration
	}{{true, -1, 0}, {false, -1, -1}} {
		if err := l.Rest(t.Context(), 1, c.order, time.Minute); err != nil {
			t.Fatal(err)
		}
		if orders, reads := turn(1, true, 0), turn(1, false, 0); orders != c.orders || reads != c.reads {
			t.Errorf("an order waits %s and another call %s, want %s and %s", orders, reads, c.orders, c.reads)
		}
	}
	if err := l.Rest(t.Context(), 1, false, time.Second); err != nil || turn(1, false, 30*time.Second) != -1 {
		t.Errorf("a shorter rest has ended a longer one (%v)", err)
	}
	if got := turn(2, true, time.Minute); got != 0 {
		t.Errorf("the other shop waits for %s", got)
	}
}

// The orders that an operator has marked, because Ping does not know them any more.
func TestOrdersAreRepeated(t *testing.T) {
	l := fresh(t, wide)
	top, other := l.ordered(t, l.funded(t, 1), 1), l.ordered(t, l.funded(t, 1), 1)
	m := receipt(top)
	l.took(t, copyAt(top, 1, m))
	next := func(shop int64, want bool) {
		t.Helper()
		got, err := l.ToRepeat(t.Context(), shop)
		if err != nil || (got != nil) != want || want && (got.ID != top.ID || !got.Again || got.Request != top.Request) {
			t.Errorf("to repeat: %+v, %v, want one: %v", got, err, want)
		}
	}
	next(1, false)
	l.do(t, `UPDATE topup SET again = true WHERE id = $1`, top.ID)
	l.do(t, `UPDATE topup SET expires_at = now() - interval '1 day' WHERE id = $1`, top.ID)
	next(2, false)
	if top, err := l.Unfinished(t.Context(), 1); top != nil || err != nil {
		t.Errorf("it is asked about instead of that: %+v, %v", top, err)
	}
	next(1, true)
	next(1, false) // somebody has it right now
	if top, err := l.Unfinished(t.Context(), 1); top != nil || err != nil {
		t.Errorf("it is asked about beside that: %+v, %v", top, err)
	}
	l.do(t, `UPDATE topup SET looked_at = now() - interval '6 minutes'`)
	next(1, true)

	// Ping does not know it, and does not make it either: the mark stays.
	l.took(t, Payment{Shop: 1, ID: copyAt(top, 0).ID, Reference: top.Reference(), Absent: true})
	l.do(t, `UPDATE topup SET looked_at = now() - interval '6 minutes', lost_at = NULL`)
	next(1, true)
	// It says nothing for a day: an alarm counts it as not asked.
	l.do(t, `UPDATE topup SET looked_at = now() - interval '2 minutes', read_at = now() - interval '1 day' WHERE id = $1`, top.ID)
	if err := l.Unread(t.Context(), 1, ""); err != nil || l.count(t, `alarm WHERE kind = 'ping_not_connected' AND text LIKE '%about: 1.%'`) != 1 {
		t.Errorf("no alarm about an order that is not repeated (%v)", err)
	}
	l.do(t, `DELETE FROM alarm`)

	// Ping makes the payment anew. That it does not name its money yet is no news. Then it does.
	l.took(t, copyAt(top, 9))
	l.do(t, `UPDATE topup SET looked_at = NULL`)
	next(1, false)
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms about a payment that was made anew", n)
	}
	l.took(t, copyAt(top, 10, m))
	l.is(t, top, "added", 1)
	l.took(t, copyAt(top, 11))
	if n := l.count(t, `alarm WHERE kind = 'ping_changed'`); n != 1 {
		t.Errorf("%d alarms about money that is gone again, want 1", n)
	}

	// Another payment for the same order: to repeat it once more makes no sense.
	l.do(t, `UPDATE topup SET again = true WHERE id = $1`, other.ID)
	l.took(t, Payment{Shop: 1, ID: copyAt(other, 0).ID, Reference: other.Reference(), Absent: true, Instead: "pay_test_new"})
	next(1, false)
}

// The signature is unique for a transaction, and not for the money in it. The same money can
// come under another id, in whichever payment: then Ping names the first one no more. Beside the
// first one it is other money of the same transaction, and nobody refuses that.
func TestASignatureIsUniqueForATransactionNotForItsMoney(t *testing.T) {
	for _, c := range []struct {
		name    string
		after   func(top TopUp, m Money) Payment // what Ping says about the first payment then
		sameOne bool                             // the second receipt may be the same money
	}{
		{"it names both", func(top TopUp, m Money) Payment { return copyAt(top, 2, m) }, false},
		{"it names another one", func(top TopUp, _ Money) Payment { return copyAt(top, 2) }, true},
		{"it does not know the payment", func(top TopUp, _ Money) Payment {
			return Payment{Shop: 1, ID: copyAt(top, 0).ID, Reference: top.Reference(), Absent: true}
		}, true},
		{"an older copy says nothing", func(top TopUp, _ Money) Payment { return copyAt(top, 0) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := fresh(t, wide)
			ws, other := l.funded(t, 1), l.funded(t, 1)
			one, two := l.ordered(t, ws, 1), l.ordered(t, other, 1)
			first := receipt(one)
			l.took(t, copyAt(one, 1, first))
			l.took(t, c.after(one, first))
			second := receipt(two, outside(first.Outside))
			l.took(t, copyAt(two, 1, second))
			l.is(t, one, "added", 1)
			if !c.sameOne {
				l.is(t, two, "added", 1)
				return
			}
			l.is(t, two, "help", 0)
			a := l.waits(t, second)
			if a == nil || a.Why != SameTransaction || a.MayBook() || a.MaySendBack() {
				t.Fatalf("what may be credit already: %+v", a)
			}
			refused(t, l.BookFromPing(t.Context(), a.Number, other, who, "x"), NotPossible, "")
			refused(t, l.CloseFromPing(t.Context(), a.Number, true, 1, who, "x"), NotPossible, "")

			// Ping names the first one again, so this is other money.
			l.took(t, copyAt(one, 3, first))
			l.took(t, copyAt(two, 1, second))
			l.is(t, one, "added", 1)
			l.is(t, two, "added", 1)
		})
	}
}

// A copy of a payment can be older than the one that we have read, and name the money under
// another id.
func TestAnOlderCopyWithAnotherID(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	first := receipt(top)
	second := receipt(top, outside(first.Outside))
	l.took(t, copyAt(top, 5, first))
	l.took(t, copyAt(top, 3, second))
	if a := l.waits(t, second); a == nil || a.Why != SameTransaction {
		t.Errorf("what may be credit already: %+v", a)
	}
	l.took(t, copyAt(top, 6, first, second))
	l.is(t, top, "added", 2)
}

// The same with receipts that a person books: the second one was judged while Ping still named
// the first one, or after that.
func TestNobodyBooksMoneyThatMayBeCreditAlready(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 1)
	first := receipt(top)
	l.took(t, copyAt(top, 1, first))
	of := func(payment string, m Money) Payment {
		return Payment{Shop: 1, ID: payment, Reference: "order-1", Status: "paid", ChangedAt: someTime, ExpiresAt: someTime, Money: []Money{m}}
	}
	early, late := receipt(top, outside(first.Outside)), receipt(top, outside(first.Outside))
	l.took(t, of("pay_test_early", early))
	if a := l.waits(t, early); a.Why != UnknownTopUp || !a.MayBook() {
		t.Fatalf("other money of the same transaction: %+v", a)
	}
	l.took(t, copyAt(top, 2)) // the first one is not named any more
	no := refused(t, l.BookFromPing(t.Context(), l.waits(t, early).Number, ws, who, "x"), NotPossible, "")
	if !strings.Contains(no.Message, "is credit, under a number that Ping names no more") {
		t.Errorf("the operator reads %q", no.Message)
	}
	l.took(t, of("pay_test_late", late))
	if a := l.waits(t, late); a.Why != SameTransaction || a.MayBook() {
		t.Errorf("what may be credit already: %+v", a)
	}
	l.has(t, ws, 1+unitMinutes, 0)
}

func (l *Ledger) line(t *testing.T, buyer uuid.UUID) (list []FromPing) {
	t.Helper()
	for after := ""; ; {
		page, _, next, err := l.WaitingFromPing(t.Context(), after)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range page {
			if ws, _, _ := ParseReference(a.Reference); a.Day != nil && ws == buyer {
				list = append(list, a)
			}
		}
		if after = next; next == "" {
			return list
		}
	}
}

// Somebody sends thousands of transfers below the price. They are one line for him and the
// day, with a number and a sum, and one alarm, however often and in whatever order they are read.
func TestSmallTransfersAreOneLine(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top, second := l.ordered(t, ws, 1), l.ordered(t, ws, 1)
	var crumbs []Money
	for range 3000 {
		crumbs = append(crumbs, receipt(top, crumb))
	}
	good := receipt(top)
	var copies []Payment
	for i := 0; i <= 3000; i += 500 {
		copies = append(copies, copyAt(top, i, append(slices.Clone(crumbs[:i]), good)...))
	}
	for _, err := range l.atOnce(t, 21, func(i int) error { _, err := l.Take(context.Background(), copies[(i*5)%7]); return err }) {
		refused(t, err, "", "")
	}
	l.took(t, copyAt(second, 1, receipt(second, crumb), receipt(second, loose("1"))))
	l.has(t, ws, 1+unitMinutes, 0) // and whoever paid the price gets his credit
	lines := l.line(t, ws)
	if len(lines) != 1 || lines[0].Transfers != 3002 || lines[0].Amount != fmt.Sprint(3001*500_000_000+1) || lines[0].Why != Small ||
		lines[0].Outside != "" || !strings.Contains(lines[0].Text(), "3002 transfers of one buyer") {
		t.Fatalf("the lines: %+v", lines)
	}
	if n := l.count(t, `alarm WHERE kind = 'ping_small'`); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}
	l.is(t, second, "help", 0)

	// The price, or a bit more, is not small.
	for _, amount := range []string{"1000000000", "1000000001"} {
		m := receipt(second, loose(amount))
		l.took(t, copyAt(second, 2, m))
		if a := l.waits(t, m); a == nil || a.Why != WrongMoney {
			t.Errorf("%s arrived: %+v", amount, a)
		}
	}

	// A person has seen 3002 transfers. Meanwhile there is one more.
	a := lines[0]
	refused(t, l.CloseFromPing(t.Context(), a.Number, true, a.Transfers, who, "x"), NotPossible, "")
	crumbs = append(crumbs, receipt(top, crumb))
	l.took(t, copyAt(top, 3001, append(slices.Clone(crumbs), good)...))
	refused(t, l.CloseFromPing(t.Context(), a.Number, false, a.Transfers, who, "x"), NotPossible, "")
	refused(t, l.CloseFromPing(t.Context(), a.Number, false, a.Transfers+1, who, "settled"), "", "")

	// What comes after that is a new line, of the next day, for this one is finished.
	crumbs = append(crumbs, receipt(top, crumb))
	for range 2 {
		l.took(t, copyAt(top, 3002, append(slices.Clone(crumbs), good)...))
	}
	lines = l.line(t, ws)
	if len(lines) != 1 || lines[0].Transfers != 1 || lines[0].Amount != "500000000" || !lines[0].Day.After(*a.Day) || lines[0].Outside != "" {
		t.Errorf("after the first line was closed: %+v", lines)
	}

	// Another token has a line of its own, and the worst check of any payer is the line's.
	top = l.ordered(t, l.funded(t, 1), 1)
	dollar := func(c string) Money {
		return receipt(top, func(m *Money) { crumb(m); m.Token, m.Decimals, m.Amount, m.Check = "USDC", 6, "9999999999999", c })
	}
	l.took(t, copyAt(top, 1, receipt(top, crumb), dollar("clear"), dollar(Restricted), dollar(Unchecked)))
	lines = l.line(t, top.WorkspaceID)
	if len(lines) != 2 || lines[0].Token != "GRID" || lines[1].Transfers != 3 || lines[1].Check != Restricted || lines[1].MaySendBack() || !lines[1].MayClose() {
		t.Errorf("two tokens: %+v", lines)
	}
}

// One small transfer alone keeps its name, so it can be sent back, once its payer is clear.
func TestOneSmallTransferGoesBack(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	m := receipt(top, crumb, check(Unchecked))
	l.took(t, copyAt(top, 1, m))
	a := l.line(t, top.WorkspaceID)[0]
	if a.Outside != m.Outside || a.Payer != "payer" || !a.MayClose() || a.MaySendBack() || a.MayBook() || !strings.Contains(a.Text(), "still checks the payer") {
		t.Errorf("while the payer is checked: %+v", a)
	}
	refused(t, l.CloseFromPing(t.Context(), a.Number, true, 1, who, "x"), NotPossible, "")
	m.Check = "clear"
	l.took(t, copyAt(top, 2, m))
	older := m
	older.Check = Restricted
	l.took(t, copyAt(top, 1, older))
	if a = l.line(t, top.WorkspaceID)[0]; !a.MaySendBack() || a.Transfers != 1 {
		t.Fatalf("the payer is clear: %+v", a)
	}

	// The same transaction is a receipt as well: it is one or the other.
	same := receipt(top, outside(m.Outside), check(Unchecked))
	l.took(t, copyAt(top, 3, m, same))
	refused(t, l.CloseFromPing(t.Context(), a.Number, true, 1, who, "x"), NotPossible, "")
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, same).Number, false, 1, who, "x"), NotPossible, "")
	l.do(t, `DELETE FROM ping_money WHERE id = $1`, same.ID)
	refused(t, l.CloseFromPing(t.Context(), a.Number, true, 1, who, "sent back"), "", "")
	same.Check = "clear"
	l.took(t, copyAt(top, 4, m, same))
	if w := l.waits(t, same); w == nil || w.Why != SameTransaction {
		t.Errorf("what went back is a receipt now: %+v", w)
	}
	l.has(t, top.WorkspaceID, 1, 0)
}

// A test payment of a wrong amount keeps its mark: nobody paid, so nobody sends anything back.
func TestAPlayedWrongAmountKeepsItsMark(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	test := func(m *Money) { m.Simulated = true }
	dollars := func(m *Money) { m.Token, m.Decimals, m.Amount = "USDC", 6, "90000" } // more than the price
	list := []Money{receipt(top, wrong, test), receipt(top, crumb, test), receipt(top, wrong, dollars, test)}
	l.took(t, copyAt(top, 1, list...))
	l.took(t, copyAt(top, 1, list...))
	for i, m := range list {
		a := l.waits(t, m)
		if a == nil || !a.Simulated || a.Why != WrongMoney || a.Day != nil || a.MayBook() || a.MaySendBack() || !a.MayClose() || a.Text() != playedWrong {
			t.Fatalf("%d: %+v", i, a)
		}
		refused(t, l.CloseFromPing(t.Context(), a.Number, true, 1, who, "sent back"), NotPossible, "")
		refused(t, l.BookFromPing(t.Context(), a.Number, top.WorkspaceID, who, "x"), NotPossible, "")
	}
	if lines := l.line(t, top.WorkspaceID); len(lines) != 0 {
		t.Errorf("a line of money that never came: %+v", lines)
	}
	l.has(t, top.WorkspaceID, 1, 0)
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, list[0]).Number, false, 1, who, "a test"), "", "")
}

// The operator's list comes in pages. Whoever has much on it stands behind everybody's first.
func TestNobodyHidesTheMoneyOfOthers(t *testing.T) {
	l := fresh(t, wide)
	l.here(t)
	loud := l.wish(t, l.funded(t, 1), 2)
	var many []Money
	for range 250 {
		many = append(many, receipt(loud, units(1)))
	}
	l.took(t, copyAt(loud, 1, many...))
	quiet := l.wish(t, l.funded(t, 1), 1)
	m := receipt(quiet)
	l.took(t, copyAt(quiet, 1, m))

	seen := map[int64]bool{}
	pages := 0
	for after := ""; ; pages++ {
		list, all, next, err := l.WaitingFromPing(t.Context(), after)
		if err != nil || all != 251 || len(list) > FromPingPage {
			t.Fatalf("%d of %d entries, %v", len(list), all, err)
		}
		if pages == 0 && !slices.ContainsFunc(list[:2], func(a FromPing) bool { return a.ID == m.ID }) {
			t.Error("the money of somebody else is not among the first two")
		}
		for _, a := range list {
			if seen[a.Number] {
				t.Errorf("entry %d stands on two pages", a.Number)
			}
			seen[a.Number] = true
		}
		if after = next; next == "" {
			break
		}
	}
	if len(seen) != 251 || pages != 2 {
		t.Errorf("%d entries on %d pages", len(seen), pages+1)
	}
	for _, after := range []string{"x", "1", "1.2.3", "1.x", " 1.2", "-1.-2 "} {
		if _, _, _, err := l.WaitingFromPing(t.Context(), after); err == nil {
			t.Errorf("%q is a page", after)
		} else {
			refused(t, err, UnknownMoney, "")
		}
	}
}

// Payments that cannot be asked about, and those of an older shop, raise an alarm every day.
func TestPaymentsThatNobodyCanAskAbout(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	old := l.here(t)
	next, err := l.ShopAt(t.Context(), old.Address, "another wallet")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := l.ShopAt(t.Context(), old.Address, "another wallet"); err != nil || again != next || next.Number == old.Number {
		t.Errorf("the same shop again: %+v, %v", again, err)
	}
	if list, err := l.Shops(t.Context()); err != nil || !slices.Equal(list, []Shop{next, old}) {
		t.Errorf("the shops: %+v, %v", list, err)
	}
	look := func(needs string, unread, changed int) {
		t.Helper()
		for range 2 {
			if err := errors.Join(l.Unread(t.Context(), old.Number, needs), l.Unread(t.Context(), next.Number, needs), l.ShopChanged(t.Context(), old, next, "Keep the files.")); err != nil {
				t.Fatal(err)
			}
		}
		if n := l.count(t, `alarm WHERE kind = 'ping_not_connected'`); n != unread {
			t.Errorf("%d alarms about payments that nobody can ask about, want %d", n, unread)
		}
		if n := l.count(t, `alarm WHERE kind = 'ping_shop_changed'`); n != changed {
			t.Errorf("%d alarms about the old shop, want %d", n, changed)
		}
	}
	look("the file token", 0, 0) // nobody has bought anything

	top := l.ordered(t, ws, 1)
	look("the file token", 1, 1)
	if n := l.count(t, `alarm WHERE text LIKE '%' || $1 || '%workspace ' || $2 || '%lacks: the file token.%'`, copyAt(top, 0).ID, ws.String()); n != 1 {
		t.Error("the alarm does not say which payment and what is missing")
	}
	// A day later it is still so.
	l.do(t, `UPDATE alarm SET reference = 'yesterday ' || id`)
	look("the file token", 2, 2)
	l.do(t, `DELETE FROM alarm`)

	// Nothing is missing, and Ping does not answer.
	look("", 0, 1)
	l.do(t, `UPDATE topup SET expires_at = now() - interval '61 minutes', looked_at = now() - interval '2 minutes', read_at = now() - interval '1 minute'`)
	look("", 0, 1) // it was read since
	l.do(t, `UPDATE topup SET read_at = now() - interval '1 day'`)
	look("", 1, 1)
	l.do(t, `DELETE FROM alarm`)

	// Somebody whose payer is checked waits, too. Then it is done.
	m := receipt(top, check(Unchecked))
	l.took(t, copyAt(top, 1, m))
	look("the file token", 1, 1)
	l.do(t, `DELETE FROM alarm`)
	m.Check = "clear"
	l.took(t, copyAt(top, 2, m))
	look("the file token", 0, 0)
	lost := l.ordered(t, ws, 1) // this one has an alarm of its own
	l.took(t, Payment{Shop: 1, ID: copyAt(lost, 0).ID, Reference: lost.Reference(), Absent: true})
	look("the file token", 0, 0)
}

// Nobody calls lookAtMoney but Watch.
func TestWatchLooksAtLongChecks(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	l.took(t, copyAt(top, 1, receipt(top, check(Unchecked))))
	l.do(t, `UPDATE ping_money SET first_seen = now() - interval '3 days'`)
	for _, days := range []int{1, 3} { // approved, and Ping does not know what became of it
		approved := l.ordered(t, top.WorkspaceID, 1)
		l.do(t, `UPDATE topup SET status = 'processing', created_at = now() - make_interval(days => $2) WHERE id = $1`, approved.ID, days)
	}
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	l.Watch(ctx, nil, nil, slog.New(slog.DiscardHandler))
	if n := l.count(t, `alarm WHERE kind = 'ping_unchecked'`); n != 2 {
		t.Errorf("%d alarms, want one of each kind", n)
	}
}

// A person books a receipt at the moment when Ping takes it away.
func TestBookedAndTakenBackAtOnce(t *testing.T) {
	l := fresh(t, wide)
	for range 20 {
		ws := l.funded(t, 1)
		lost := l.wish(t, l.funded(t, 1), 1)
		m := receipt(lost)
		l.took(t, copyAt(lost, 1, m))
		n := l.waits(t, m).Number
		back(1)(&m)
		for i, err := range l.atOnce(t, 2, func(i int) error {
			if i == 0 {
				return l.BookFromPing(context.Background(), n, ws, who, "x")
			}
			_, err := l.Take(context.Background(), copyAt(lost, 2, m))
			return err
		}) {
			if no := (*Refusal)(nil); err != nil && (i == 1 || !errors.As(err, &no)) {
				t.Error(err)
			}
		}
		l.has(t, ws, 1, 0)
	}

	// It was booked after we looked which accounts to lock: nothing is taken out of one that
	// is not locked, Take begins again with it.
	ws := l.funded(t, 1)
	lost := l.wish(t, l.funded(t, 1), 1)
	m := receipt(lost)
	l.took(t, copyAt(lost, 1, m))
	if err := l.BookFromPing(t.Context(), l.waits(t, m).Number, ws, who, "x"); err != nil {
		t.Fatal(err)
	}
	back(1)(&m)
	err := pgx.BeginFunc(t.Context(), l.pool, func(tx pgx.Tx) error {
		_, err := take(t.Context(), tx, copyAt(lost, 2, m), nil)
		return err
	})
	if other := (*otherAccount)(nil); !errors.As(err, &other) || other.workspace != ws {
		t.Errorf("taken back without the lock on the account: %v", err)
	}
	l.has(t, ws, 1+unitMinutes, 0)
}

func TestAmountsAsPeopleReadThem(t *testing.T) {
	for want, got := range map[string]string{
		"1.5 GRID": GridText(1_500_000_000), "-70 GRID": GridText(-70 * Grid), "0.000000001 GRID": GridText(1), "-0.5 GRID": GridText(-Grid / 2),
		"0 GRID": GridText(0), "12 X": amountText("12", 0, "X"), "0.07 USD": amountText("7", 2, "USD"),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
