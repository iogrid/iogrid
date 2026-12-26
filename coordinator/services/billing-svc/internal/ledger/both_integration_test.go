//go:build integration

package ledger

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

// byHand is what a person writes down about the transaction of some money.
func byHand(m Money) Arrived {
	amount := int64(m.Quantity) * UnitAmount
	if !m.Receipt {
		amount = number(m.Amount).Int64()
	}
	return Arrived{Transaction: m.Outside, Amount: amount, Note: "seen on the chain", NotedBy: who}
}

// A person has decided about a transaction. What Ping says about it later changes nothing by
// itself, and nobody can make credit of it or send it back a second time.
func TestAPersonWasFirst(t *testing.T) {
	for name, decide := range map[string]func(l *Ledger, n int64, ws uuid.UUID) error{
		"booked": func(l *Ledger, n int64, ws uuid.UUID) error { return l.Book(context.Background(), n, ws, who, "x") },
		"sent back": func(l *Ledger, n int64, _ uuid.UUID) error {
			return l.CloseMoney(context.Background(), n, true, who, "x")
		},
		"closed": func(l *Ledger, n int64, _ uuid.UUID) error {
			return l.CloseMoney(context.Background(), n, false, who, "x")
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := fresh(t, wide)
			ws := l.funded(t, 1)
			has := int64(1)
			if name == "booked" {
				has += unitMinutes
			}
			for what, change := range map[string]func(*Money){
				"a receipt": func(*Money) {}, "its payer is checked": check(Unchecked), "wrong money": wrong, "a small transfer": crumb,
			} {
				top := l.ordered(t, l.funded(t, 1), 1)
				m := receipt(top, change)
				hand := byHand(m)
				hand.Amount = UnitAmount
				refused(t, decide(l, l.written(t, hand), ws), "", "")
				for i := range 3 {
					l.took(t, copyAt(top, 1+i, m))
				}
				m.Check = "clear"
				l.took(t, copyAt(top, 5, m))
				l.has(t, ws, has, 0)
				l.has(t, top.WorkspaceID, 1, 0)
				var a *FromPing
				if what == "a small transfer" {
					a = &l.line(t, top.WorkspaceID)[0]
				} else if a = l.waits(t, m); a == nil || a.Why != SameTransaction {
					t.Fatalf("%s: %+v", what, a)
				}
				refused(t, l.BookFromPing(t.Context(), a.Number, ws, who, "x"), NotPossible, "")
				refused(t, l.CloseFromPing(t.Context(), a.Number, true, 1, who, "x"), NotPossible, "")
				refused(t, l.CloseFromPing(t.Context(), a.Number, false, 1, who, "it was handled by hand"), "", "")
				if name == "booked" {
					has += unitMinutes
				}
				l.do(t, `DELETE FROM alarm`)
			}
		})
	}
}

// Ping names a transaction that a person wrote down and that nobody has decided about. Its
// receipts count as always, and the entry by hand is over.
func TestPingNamesWhatWaits(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 1)
	one := receipt(top, check(Unchecked))
	two := receipt(top, outside(one.Outside))
	n := l.written(t, byHand(one))
	l.took(t, copyAt(top, 1, one))
	if list := l.waiting(t); len(list) != 0 {
		t.Errorf("by hand there still waits %+v", list)
	}
	for _, err := range []error{l.Book(t.Context(), n, ws, who, "x"), l.CloseMoney(t.Context(), n, true, who, "x"), l.CloseMoney(t.Context(), n, false, who, "x")} {
		if no := refused(t, err, AlreadyHandled, ""); !strings.Contains(no.Message, "Ping has named its transaction") {
			t.Errorf("a person reads %q", no.Message)
		}
	}
	l.has(t, ws, 1, 0)
	one.Check = "clear"
	l.took(t, copyAt(top, 2, one, two))
	l.has(t, ws, 1+2*unitMinutes, 0) // one transaction can pay twice
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms", n)
	}

	// A small transfer that a person can name still waits for him.
	less := receipt(top, crumb)
	n = l.written(t, byHand(less))
	l.took(t, copyAt(top, 3, one, two, less))
	line := l.line(t, ws)[0]
	if no := refused(t, l.CloseFromPing(t.Context(), line.Number, true, 1, who, "x"), NotPossible, ""); !strings.Contains(no.Message, "another entry of the same transaction") {
		t.Errorf("a person reads %q", no.Message)
	}
	refused(t, l.CloseMoney(t.Context(), n, true, who, "sent back"), "", "")
}

// What came through Ping is not written down once more.
func TestNobodyWritesDownWhatPingHasNamed(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 1)
	credit, waits, small, closed := receipt(top), receipt(top, wrong), receipt(top, crumb), receipt(top, wrong)
	l.took(t, copyAt(top, 1, credit, waits, small, closed))
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, closed).Number, true, 1, who, "x"), "", "")
	for text, m := range map[string]Money{
		"already booked into workspace " + ws.String(): credit, "it waits on the page": waits, "for payment pay_test_": small, "already sent back": closed,
	} {
		_, err := l.WriteDown(t.Context(), byHand(m))
		if no := refused(t, err, AlreadyHandled, ""); !strings.Contains(no.Message, text) {
			t.Errorf("a person reads %+v, want %q in it", no, text)
		}
	}
	if list := l.waiting(t); len(list) != 0 {
		t.Errorf("written down: %+v", list)
	}
}

// A person writes money down and books it while Ping names it. It is credit once, by the one
// or by the other.
func TestAPersonAndPingAtOnce(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	var by [2]int
	for range 40 {
		top := TopUp{ID: uuid.New(), WorkspaceID: ws, Units: 1, UnitAmount: UnitAmount, Currency: "USD", UnitPrice: 8}
		l.do(t, `INSERT INTO topup (id, workspace_id, shop, units, unit_amount, currency, unit_price, who, request) VALUES ($1, $2, $3, 1, $4, 'USD', 8, $5, '')`,
			top.ID, ws, l.here(t).Number, UnitAmount, who)
		m := receipt(top)
		for _, err := range l.atOnce(t, 6, func(i int) error {
			if i%2 == 0 {
				_, err := l.Take(context.Background(), copyAt(top, 1, m))
				return err
			}
			n, err := l.WriteDown(context.Background(), byHand(m))
			if err == nil {
				err = l.Book(context.Background(), n, ws, who, "x")
			}
			return err
		}) {
			if no := (*Refusal)(nil); err != nil && !errors.As(err, &no) {
				t.Fatal(err)
			}
		}
		hand := l.count(t, `credit_entry WHERE kind = 'topup' AND reference = $1`, m.Outside)
		ping := l.count(t, `credit_entry WHERE kind = 'topup' AND reference = $1`, m.ID)
		if hand+ping != 1 {
			t.Fatalf("credit %d times by hand and %d times through Ping", hand, ping)
		}
		by[ping]++
	}
	t.Logf("by hand %d, through Ping %d", by[0], by[1])
	l.has(t, ws, 1+40*unitMinutes, 0)
}

// Ping gives back what a person had taken back before. The balance goes below zero, and the
// next person hears that nothing is left to take.
func TestTakenBackByHandAndByPing(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 1)
	m := receipt(top)
	l.took(t, copyAt(top, 1, m))
	refused(t, l.TakeBack(t.Context(), uuid.New(), ws, UnitAmount, who, "x"), "", "")
	back(1)(&m)
	l.took(t, copyAt(top, 2, m))
	l.has(t, ws, 1-unitMinutes, 0)
	if no := refused(t, l.TakeBack(t.Context(), uuid.New(), ws, 1, who, "x"), NotPossible, ""); !strings.Contains(no.Message, ", 0 GRID can") {
		t.Errorf("a person reads %q", no.Message)
	}
}

// The tables of the top-ups do not go while credit came through them.
func TestTheWayBackOfTheTablesOfPing(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	file, err := store.Migrations.ReadFile("migrations/0018_topup.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, down, _ := strings.Cut(string(file), "-- +goose Down")
	l.took(t, copyAt(top, 1, receipt(top)))
	if _, err := l.pool.Exec(t.Context(), down); err == nil || !strings.Contains(err.Error(), "came through Ping") {
		t.Errorf("the tables went: %v", err)
	}
	if l.count(t, `ping_money`) != 1 {
		t.Error("the receipt is gone")
	}
}

func longSignature() string {
	const letters = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	var s strings.Builder
	for range 88 {
		s.WriteByte(letters[rand.IntN(len(letters))])
	}
	return s.String()
}

// A person copied the signature without its last letter, and booked it. Then Ping names it.
func TestAWrongCopyByHandIsKnownWhenPingNamesIt(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	badly := map[string]func(s string) string{
		"without its last letter": func(s string) string { return s[:87] }, "without its first": func(s string) string { return s[1:] },
	}
	for how, copied := range badly {
		for name, decide := range map[string]func(n int64) error{
			"booked":    func(n int64) error { return l.Book(t.Context(), n, ws, who, "x") },
			"sent back": func(n int64) error { return l.CloseMoney(t.Context(), n, true, who, "x") },
		} {
			top := l.ordered(t, l.funded(t, 1), 1)
			m := receipt(top, outside(longSignature()))
			hand := byHand(m)
			hand.Transaction = copied(m.Outside)
			refused(t, decide(l.written(t, hand)), "", "")
			l.took(t, copyAt(top, 1, m))
			if a := l.waits(t, m); a == nil || a.Why != SameTransaction {
				t.Errorf("%s by hand %s, then named by Ping: %+v", name, how, a)
			}
			l.has(t, top.WorkspaceID, 1, 0)
		}

		// The other way round: it came through Ping, and a person copies it badly.
		top := l.ordered(t, l.funded(t, 1), 1)
		m := receipt(top, outside(longSignature()))
		l.took(t, copyAt(top, 1, m))
		hand := byHand(m)
		hand.Transaction = copied(m.Outside)
		_, err := l.WriteDown(t.Context(), hand)
		refused(t, err, AlreadyHandled, "")

		// And at the same moment: whoever is first, it is credit once.
		for range 20 {
			top := l.ordered(t, l.funded(t, 1), 1)
			m := receipt(top, outside(longSignature()))
			hand := byHand(m)
			hand.Transaction = copied(m.Outside)
			var n int64
			for _, err := range l.atOnce(t, 2, func(i int) (err error) {
				if i == 0 {
					n, err = l.WriteDown(context.Background(), hand)
				} else {
					_, err = l.Take(context.Background(), copyAt(top, 1, m))
				}
				return err
			}) {
				if err != nil {
					refused(t, err, AlreadyHandled, "")
				}
			}
			if n != 0 {
				refused(t, l.Book(t.Context(), n, top.WorkspaceID, who, "x"), AlreadyHandled, "")
			}
			l.has(t, top.WorkspaceID, 1+unitMinutes, 0)
		}
	}
}
