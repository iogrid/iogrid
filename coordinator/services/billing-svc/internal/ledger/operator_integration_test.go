//go:build integration

package ledger

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

const another = "22222222-2222-4222-8222-222222222222"

// found is money that somebody has seen in our wallet. No two are of the same transaction.
func found(minutes int64) Arrived {
	return Arrived{Transaction: uuid.NewString(), Sender: "the wallet of a customer", Amount: minutes * minutePrice, Note: "seen on the chain", NotedBy: who}
}

func (l *Ledger) written(t *testing.T, a Arrived) int64 {
	t.Helper()
	n, err := l.WriteDown(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (l *Ledger) waiting(t *testing.T) []Arrived {
	t.Helper()
	list, all, err := l.Waiting(t.Context())
	if err != nil || all != len(list) {
		t.Fatalf("%d of %d entries, %v", len(list), all, err)
	}
	return list
}

func TestATransactionIsWrittenDownOnce(t *testing.T) {
	l := fresh(t, wide)
	a := found(200)
	numbers := make([]int64, 20)
	for _, err := range l.atOnce(t, len(numbers), func(i int) (err error) {
		numbers[i], err = l.WriteDown(context.Background(), a)
		return err
	}) {
		refused(t, err, "", "")
	}
	list := l.waiting(t)
	if len(list) != 1 || numbers[0] != list[0].Number || numbers[0] != numbers[19] || time.Since(list[0].CreatedAt) > time.Minute {
		t.Fatalf("the numbers %v, and on the list %+v", numbers, list)
	}
	a.Number, a.CreatedAt, a.State = list[0].Number, list[0].CreatedAt, "operator"
	if list[0] != a {
		t.Errorf("on the list %+v, want %+v", list[0], a)
	}

	// The same transaction is the same money, whatever somebody says about it.
	for _, change := range []func(*Arrived){
		func(a *Arrived) { a.Amount++ }, func(a *Arrived) { a.Sender = "" },
		func(a *Arrived) { a.Note = "another" }, func(a *Arrived) { a.NotedBy = another },
	} {
		b := a
		change(&b)
		_, err := l.WriteDown(t.Context(), b)
		if no := refused(t, err, AlreadyHandled, ""); !strings.HasSuffix(no.Message, "with 100 GRID: it waits on the page of the credit") {
			t.Error(no.Message)
		}
	}
	if err := l.CloseMoney(t.Context(), a.Number, false, who, "a play"); err != nil {
		t.Fatal(err)
	}
	if n := l.written(t, a); n != a.Number || len(l.waiting(t)) != 0 { // the first press of the button, repeated late
		t.Errorf("written down again as %d, and %d wait", n, len(l.waiting(t)))
	}

	// Two operators see the same transaction at the same moment.
	for range 10 {
		b, yes := found(1), 0
		for _, err := range l.atOnce(t, 8, func(i int) error {
			mine := b
			mine.NotedBy = uuid.NewString()
			_, err := l.WriteDown(context.Background(), mine)
			return err
		}) {
			if err == nil {
				yes++
			} else {
				refused(t, err, AlreadyHandled, "")
			}
		}
		if yes != 1 {
			t.Errorf("%d of them have written it down", yes)
		}
	}
}

func TestMoneyIsBookedOnce(t *testing.T) {
	l := fresh(t, Limits{GrantMax: 1000 * Grid, GrantsPerDay: 1000 * Grid, BookedPerDay: 1_000_000 * Grid})
	one, two := l.funded(t, 1), l.funded(t, 1)
	n := l.written(t, found(1_000_000)) // the limits of grants are not for money that came
	spaces := []uuid.UUID{one, two}
	yes := map[uuid.UUID]int{}
	for i, err := range l.atOnce(t, 20, func(i int) error {
		return l.Book(context.Background(), n, spaces[i%2], who, "the customer wrote to us")
	}) {
		if err == nil {
			yes[spaces[i%2]]++
			continue
		}
		if no := refused(t, err, AlreadyHandled, ""); !strings.Contains(no.Message, "booked into workspace "+spaces[1-i%2].String()) {
			t.Error(no.Message)
		}
	}
	if len(yes) != 1 {
		t.Errorf("the workspaces that got it: %v", yes)
	}
	for _, ws := range spaces {
		if yes[ws] > 0 {
			l.has(t, ws, 1_000_001, 0)
		} else {
			l.has(t, ws, 1, 0)
		}
	}
	for _, back := range []bool{true, false} {
		refused(t, l.CloseMoney(t.Context(), n, back, who, "x"), AlreadyHandled, "")
	}

	m := l.written(t, found(5))
	refused(t, l.Book(t.Context(), m, uuid.New(), who, "a mistyped id"), UnknownWorkspace, "")
	refused(t, l.Book(t.Context(), m+1000, one, who, "x"), UnknownMoney, "")
	refused(t, l.CloseMoney(t.Context(), m+1000, false, who, "x"), UnknownMoney, "")
	if list := l.waiting(t); len(list) != 1 || list[0].Number != m {
		t.Errorf("these wait: %+v", list)
	}
}

func TestMoneyIsBookedOrGoesBack(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	booked, back := 0, 0
	for range 30 {
		n := l.written(t, found(10))
		errs := l.atOnce(t, 2, func(i int) error {
			if i == 0 {
				return l.Book(context.Background(), n, ws, who, "x")
			}
			return l.CloseMoney(context.Background(), n, true, who, "x")
		})
		switch {
		case errs[0] == nil && errs[1] != nil:
			booked++
			refused(t, errs[1], AlreadyHandled, "")
		case errs[0] != nil && errs[1] == nil:
			back++
			refused(t, errs[0], AlreadyHandled, "")
		default:
			t.Errorf("booked: %v, sent back: %v", errs[0], errs[1])
		}
	}
	l.has(t, ws, 1+10*int64(booked), 0)
	if n := l.count(t, `credit_money WHERE state = 'sent_back'`); n != back {
		t.Errorf("%d went back, want %d", n, back)
	}
}

func TestMoneyThatIsClosed(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	for _, back := range []bool{true, false} {
		n := l.written(t, found(10))
		for range 2 { // the answer got lost, and he presses again
			refused(t, l.CloseMoney(t.Context(), n, back, who, "not for us"), "", "")
		}
		// Somebody else would send it a second time.
		refused(t, l.CloseMoney(t.Context(), n, back, another, "not for us"), AlreadyHandled, "")
		refused(t, l.CloseMoney(t.Context(), n, !back, who, "not for us"), AlreadyHandled, "")
		refused(t, l.Book(t.Context(), n, ws, who, "x"), AlreadyHandled, "")
	}
	l.has(t, ws, 1, 0)
	if n := l.count(t, `credit_money WHERE done_by = $1 AND done_why = 'not for us' AND done_at IS NOT NULL`, who); n != 2 {
		t.Errorf("%d entries say who and why, want 2", n)
	}
}

func TestTheOldestMoneyComesFirst(t *testing.T) {
	l := fresh(t, wide)
	first := l.written(t, found(1))
	for range 100 {
		l.written(t, found(1))
	}
	list, all, err := l.Waiting(t.Context())
	if err != nil || len(list) != 100 || all != 101 || list[0].Number != first {
		t.Errorf("%d of %d, the first is %d, %v", len(list), all, list[0].Number, err)
	}
	refused(t, l.CloseMoney(t.Context(), first, false, who, "x"), "", "")
	if list, all, _ := l.Waiting(t.Context()); len(list) != 100 || all != 100 || list[0].Number == first {
		t.Errorf("%d of %d after one was closed", len(list), all)
	}
}

func TestCreditIsTakenBack(t *testing.T) {
	l := fresh(t, wide)
	ws, id := l.funded(t, 60), uuid.New()
	refused(t, l.Book(t.Context(), l.written(t, found(40)), ws, who, "x"), "", "")
	for _, err := range l.atOnce(t, 20, func(int) error {
		return l.TakeBack(context.Background(), id, ws, 30*minutePrice, who, "a mistake")
	}) {
		refused(t, err, "", "")
	}
	l.has(t, ws, 70, 0)
	for _, err := range []error{
		l.TakeBack(t.Context(), id, ws, 31*minutePrice, who, "a mistake"),
		l.TakeBack(t.Context(), id, ws, 30*minutePrice, who, "another reason"),
		l.TakeBack(t.Context(), id, l.funded(t, 60), 30*minutePrice, who, "a mistake"),
	} {
		refused(t, err, OtherContent, "")
	}
	refused(t, l.TakeBack(t.Context(), uuid.New(), uuid.New(), 1, who, "a mistyped id"), UnknownWorkspace, "")
	if n := l.count(t, `credit_entry WHERE kind = 'takeback' AND reference = $1 AND who = $2 AND why = 'a mistake'`, id.String(), who); n != 1 {
		t.Errorf("%d entries say who and why, want 1", n)
	}

	// No more than it was given, also when many press at once.
	yes := 0
	for _, err := range l.atOnce(t, 10, func(int) error {
		return l.TakeBack(context.Background(), uuid.New(), ws, 30*minutePrice, who, "x")
	}) {
		if err == nil {
			yes++
		} else if no := refused(t, err, NotPossible, ""); !strings.Contains(no.Message, " 5 GRID can be taken back") {
			t.Error(no.Message)
		}
	}
	if yes != 2 {
		t.Errorf("%d times 15 of 35 GRID were taken back, want 2", yes)
	}
	l.has(t, ws, 10, 0)
}

// Credit that is spent is taken back all the same. Then no build is accepted until the balance
// is above zero again.
func TestABalanceBelowZero(t *testing.T) {
	l := fresh(t, wide)
	ws, mac := l.funded(t, 100), uuid.New()
	if _, err := l.Close(t.Context(), l.reserved(t, ws, 80), ws, ran(80*time.Minute, mac)); err != nil {
		t.Fatal(err)
	}
	open := l.reserved(t, ws, 15)
	refused(t, l.TakeBack(t.Context(), uuid.New(), ws, 100*minutePrice, who, "a mistake"), "", "")
	l.has(t, ws, -95, 15)

	_, err := l.Reserve(t.Context(), order(ws, 1))
	refused(t, err, InsufficientCredit, "")
	if _, err := l.Close(t.Context(), open, ws, ran(5*time.Minute, mac)); err != nil { // the build that runs goes on
		t.Error(err)
	}
	l.has(t, ws, -85, 0)
	refused(t, l.Grant(t.Context(), uuid.New(), ws, 85*minutePrice, who, "x"), "", "")
	_, err = l.Reserve(t.Context(), order(ws, 1))
	refused(t, err, InsufficientCredit, "")
	refused(t, l.Grant(t.Context(), uuid.New(), ws, 1*minutePrice, who, "x"), "", "")
	l.reserved(t, ws, 1)
	l.has(t, ws, 0, 1)
}

func TestGridText(t *testing.T) {
	for amount, want := range map[int64]string{0: "0 GRID", 1: "0.000000001 GRID", Grid / 2: "0.5 GRID", 1000 * Grid: "1000 GRID", 12*Grid + 340_000_000: "12.34 GRID"} {
		if got := GridText(amount); got != want {
			t.Errorf("%d is %q, want %q", amount, got, want)
		}
	}
}

// A letter was lost or mistyped when somebody copied the signature. It is the same transaction.
func TestAWrongCopyOfASignatureIsNoSecondTransaction(t *testing.T) {
	l := fresh(t, wide)
	a := found(200)
	a.Transaction = strings.Repeat("abcdefgh", 11)
	n := l.written(t, a)
	for name, copied := range map[string]string{
		"the last letter is lost": a.Transaction[:87], "the first one": a.Transaction[1:], "one in the middle": a.Transaction[:43] + a.Transaction[44:],
		"one is wrong at the end": a.Transaction[:87] + "9", "in the middle": a.Transaction[:43] + "9" + a.Transaction[44:],
	} {
		b := a
		b.Transaction = copied
		_, err := l.WriteDown(t.Context(), b)
		if no := refused(t, err, AlreadyHandled, ""); !strings.Contains(no.Message, fmt.Sprintf("entry %d has almost the same signature", n)) {
			t.Errorf("%s: a person reads %q", name, no.Message)
		}
	}
	if list := l.waiting(t); len(list) != 1 {
		t.Errorf("%d entries, want 1", len(list))
	}

	// Several people copy one at the same moment, each in his own way.
	for i := range 10 {
		b, yes := found(1), 0
		b.Transaction = (uuid.NewString() + uuid.NewString() + uuid.NewString())[:88]
		wrong := b.Transaction[:87]
		if i%2 == 1 {
			wrong = b.Transaction[1:]
		}
		for _, err := range l.atOnce(t, 8, func(i int) error {
			mine := b
			mine.NotedBy = uuid.NewString()
			if i%2 == 1 {
				mine.Transaction = wrong
			}
			_, err := l.WriteDown(context.Background(), mine)
			return err
		}) {
			if err == nil {
				yes++
			} else {
				refused(t, err, AlreadyHandled, "")
			}
		}
		if yes != 1 {
			t.Errorf("%d of them have written it down", yes)
		}
	}
}

// More than one grant may be is an alarm, and with it a mail. It says who has looked at the chain.
func TestALargeBookingIsAnAlarm(t *testing.T) {
	limits := wide
	limits.GrantMax = 10 * minutePrice
	l := fresh(t, limits)
	ws := l.funded(t, 1)
	small, large, confirmed := found(10), found(11), found(12)
	confirmed.Checked, large.NotedBy = true, another
	for _, a := range []Arrived{small, large, confirmed} {
		n := l.written(t, a)
		for range 2 {
			refused(t, l.Book(t.Context(), n, ws, who, "x"), "", "")
		}
	}
	if n := l.count(t, `alarm`); n != 2 {
		t.Errorf("%d alarms, want 2", n)
	}
	for a, words := range map[Arrived]string{large: "5.5 GRID%had not confirmed it when " + another, confirmed: "6 GRID%The chain has confirmed"} {
		if l.count(t, `alarm WHERE kind = 'money_booked' AND reference = $1 AND text LIKE '%' || $2 || '%'`, a.Transaction, words) != 1 {
			t.Errorf("no alarm says %q", words)
		}
	}
	l.has(t, ws, 34, 0)
}

// What operators can book in 24 hours has an end, over all workspaces and also at the same moment.
func TestTheLimitOfWhatIsBooked(t *testing.T) {
	limits := wide
	limits.BookedPerDay = 10 * minutePrice
	l := fresh(t, limits)
	spaces, numbers := make([]uuid.UUID, 20), make([]int64, 20)
	for i := range numbers {
		spaces[i], numbers[i] = l.funded(t, 1), l.written(t, found(3))
	}
	refused(t, l.CloseMoney(t.Context(), l.written(t, found(10)), true, who, "x"), "", "") // what goes back does not count
	try := func(i int) error { return l.Book(context.Background(), numbers[i], spaces[i], who, "x") }
	var booked, left []int
	for i, err := range l.atOnce(t, len(numbers), try) {
		if err == nil {
			booked = append(booked, i)
			continue
		}
		left = append(left, i)
		if no := refused(t, err, BookingsUsedUp, ""); !strings.Contains(no.Message, "5 GRID can be booked in 24 hours") {
			t.Error(no.Message)
		}
	}
	if len(booked) != 3 {
		t.Fatalf("%d were booked, want 3 of 3 minutes each, for the limit is 10", len(booked))
	}
	refused(t, try(booked[0]), "", "") // the same press of the button, repeated, is nothing new
	refused(t, l.Book(t.Context(), l.written(t, found(1)), spaces[0], who, "x"), "", "")
	refused(t, l.Book(t.Context(), l.written(t, found(1)), spaces[0], who, "x"), BookingsUsedUp, "")

	// A day later there is room again. Only the owner of the table can make it a day later.
	if _, err := l.pool.Exec(t.Context(), `
		ALTER TABLE credit_money DISABLE TRIGGER credit_money_row;
		UPDATE credit_money SET done_at = done_at - interval '24 hours' WHERE state = 'booked';
		ALTER TABLE credit_money ENABLE TRIGGER credit_money_row`); err != nil {
		t.Fatal(err)
	}
	refused(t, try(left[0]), "", "")
}

// The migration backwards forgets no decision about money: what went back stands nowhere else.
func TestTheWayBackKeepsWhatWasDecided(t *testing.T) {
	l := fresh(t, wide)
	file, err := store.Migrations.ReadFile("migrations/0017_money.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, down, _ := strings.Cut(string(file), "-- +goose Down")
	n := l.written(t, found(3))
	try := func() error {
		tx, err := l.pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		_, err = tx.Exec(t.Context(), down)
		return err
	}
	if err := try(); err != nil {
		t.Errorf("nobody has decided anything: %v", err)
	}
	refused(t, l.CloseMoney(t.Context(), n, true, who, "x"), "", "")
	if err := try(); err == nil || !strings.Contains(err.Error(), "so the table stays") {
		t.Errorf("something was sent back: %v", err)
	}
}
