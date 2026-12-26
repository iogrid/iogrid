//go:build integration

package ledger

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

var someTime = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

// copyAt is what Ping says about a top-up at one moment; later ones are newer.
func copyAt(top TopUp, moment int, money ...Money) Payment {
	p := Payment{
		Shop: max(top.Shop.Number, 1), ID: "pay_test_" + top.ID.String()[:13], Reference: top.Reference(), Status: "open", PayAt: "https://pay.example.com/x",
		ExpiresAt: time.Now().Add(15 * time.Minute), ChangedAt: someTime.Add(time.Duration(moment) * time.Second), Money: money,
	}
	if slices.ContainsFunc(money, func(m Money) bool { return m.Receipt }) {
		p.Status = "paid"
	}
	return p
}

// receipt is the money for a top-up, as it should be.
func receipt(top TopUp, change ...func(*Money)) Money {
	m := Money{
		ID: "rcp_" + uuid.NewString(), Receipt: true, Token: "USD", Decimals: 2, Amount: fmt.Sprint(8 * top.Units), Quantity: top.Units, UnitPrice: 8, Kind: "expected",
		Outside: "tx_" + uuid.NewString(), Payer: "payer", Check: "clear", ReceivedAt: someTime,
	}
	for _, f := range change {
		f(&m)
	}
	return m
}

func check(c string) func(*Money)    { return func(m *Money) { m.Check = c } }
func outside(tx string) func(*Money) { return func(m *Money) { m.Outside = tx } }

// units is a receipt for another number of units than was ordered.
func units(n int) func(*Money) {
	return func(m *Money) { m.Quantity, m.Amount = n, fmt.Sprint(8*n) }
}

// played is a test payment at an installation that does not take them.
func played(m *Money) { m.Simulated, m.Fault = true, Played }

// loose is money in GRID that pays for nothing. Wrong is more than any price, and crumb is less.
func loose(amount string) func(*Money) {
	return func(m *Money) {
		m.Receipt, m.Token, m.Decimals, m.Amount, m.Quantity, m.UnitPrice, m.Kind = false, "GRID", 9, amount, 0, 0, ""
	}
}

var wrong, crumb = loose("15000500000000"), loose("500000000")

// here is the shop that the settings name.
func (l *Ledger) here(t *testing.T) Shop {
	t.Helper()
	s, err := l.ShopAt(t.Context(), "https://payments.example.com", "wallet")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// an order that Ping has not heard of
func (l *Ledger) wish(t *testing.T, ws uuid.UUID, units int) TopUp {
	t.Helper()
	return TopUp{ID: uuid.New(), WorkspaceID: ws, Shop: l.here(t), Units: units, UnitAmount: UnitAmount, Currency: "USD", UnitPrice: 8, Who: who, Request: "{}"}
}

// ordered returns a top-up that Ping has answered.
func (l *Ledger) ordered(t *testing.T, ws uuid.UUID, units int) TopUp {
	t.Helper()
	top, err := l.OrderTopUp(t.Context(), l.wish(t, ws, units))
	if err != nil {
		t.Fatal(err)
	}
	l.took(t, copyAt(top, 0))
	return top
}

func (l *Ledger) took(t *testing.T, p Payment) {
	t.Helper()
	if _, err := l.Take(t.Context(), p); err != nil {
		t.Fatal(err)
	}
}

// waits returns the entry of some money on the operator's list, or nil.
func (l *Ledger) waits(t *testing.T, m Money) *FromPing {
	t.Helper()
	for after := ""; ; {
		list, _, next, err := l.WaitingFromPing(t.Context(), after)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.ID == m.ID {
				return &a
			}
		}
		if after = next; next == "" {
			return nil
		}
	}
}

func (l *Ledger) is(t *testing.T, top TopUp, state string, added int64) {
	t.Helper()
	list, err := l.TopUps(t.Context(), top.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range list {
		if got.ID == top.ID {
			if got.State() != state || got.Added != added*Grid {
				t.Errorf("the top-up is %q with %d added, want %q with %d GRID", got.State(), got.Added, state, added)
			}
			return
		}
	}
	t.Errorf("the top-up is not listed")
}

const unitMinutes = 2 // one unit is 1 GRID, a minute costs 0.5

func TestOrderATopUp(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	first := l.wish(t, ws, 5)
	first.Request = "the first"
	for _, err := range l.atOnce(t, 20, func(i int) error {
		again := first
		again.Request = fmt.Sprintf("text %d", i)
		got, err := l.OrderTopUp(context.Background(), again)
		if err == nil && (got.ID != first.ID || !strings.HasPrefix(got.Request, "text ")) {
			err = fmt.Errorf("the order is %+v", got)
		}
		return err
	}) {
		refused(t, err, "", "")
	}
	if n := l.count(t, `topup`); n != 1 {
		t.Errorf("%d orders, want 1", n)
	}
	// What is sent again is what was sent first, whatever a newer version would write.
	kept, err := l.OrderTopUp(t.Context(), first)
	if err != nil || kept.Request == "the first" {
		t.Errorf("the repeated order sends %q (%v)", kept.Request, err)
	}
	for name, other := range map[string]TopUp{
		"another amount":    {ID: first.ID, WorkspaceID: ws, Units: 6, Who: who},
		"another workspace": {ID: first.ID, WorkspaceID: l.funded(t, 1), Units: 5, Who: who},
		"another person":    {ID: first.ID, WorkspaceID: ws, Units: 5, Who: "x"},
	} {
		other.UnitAmount, other.Shop = UnitAmount, first.Shop
		t.Log(name)
		_, err := l.OrderTopUp(t.Context(), other)
		refused(t, err, OtherContent, "")
	}

	// Only so many may wait for their payment, however many ask at once.
	ws, yes := l.funded(t, 1), 0
	wishes := make([]TopUp, 20)
	for i := range wishes {
		wishes[i] = l.wish(t, ws, 1)
	}
	for _, err := range l.atOnce(t, 20, func(i int) error {
		_, err := l.OrderTopUp(context.Background(), wishes[i])
		return err
	}) {
		if err == nil {
			yes++
		} else {
			refused(t, err, TooManyTopUps, "")
		}
	}
	if yes != openTopUps {
		t.Errorf("%d orders went through at once, want %d", yes, openTopUps)
	}

	// Whoever comes for the first time may buy at once, and nobody has to give him anything before.
	stranger := l.ordered(t, uuid.New(), 10)
	l.has(t, stranger.WorkspaceID, 0, 0)
	l.took(t, copyAt(stranger, 1, receipt(stranger)))
	l.has(t, stranger.WorkspaceID, 10*unitMinutes, 0)
	ws = l.funded(t, 1)
	if err := l.Freeze(t.Context(), ws, true, who, "abuse"); err != nil {
		t.Fatal(err)
	}
	_, err = l.OrderTopUp(t.Context(), l.wish(t, ws, 1))
	refused(t, err, AccountFrozen, "")
}

// The answer of Ping got lost, and the buyer presses again, once, or after something happened.
func TestAnOrderIsRepeated(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	again := func(top TopUp, code string) string {
		t.Helper()
		_, err := l.OrderTopUp(t.Context(), top)
		return refused(t, err, code, "").Message
	}
	first := l.wish(t, ws, 1)
	again(first, "")
	again(first, "")

	freeze := func(yes bool) {
		t.Helper()
		if err := l.Freeze(t.Context(), ws, yes, who, "abuse"); err != nil {
			t.Fatal(err)
		}
	}
	freeze(true)
	again(first, AccountFrozen)
	freeze(false)
	again(first, "")

	// What nobody has answered counts as open for as long as its payment could be paid, from
	// the last time that we asked. So many old ones do not all become payments at once.
	var old []TopUp
	for range openTopUps + 1 {
		old = append(old, l.wish(t, ws, 1))
		if _, err := l.pool.Exec(t.Context(), `UPDATE topup SET asked_at = now() - interval '17 minutes'`); err != nil {
			t.Fatal(err)
		}
		again(old[len(old)-1], "")
	}
	last := openTopUps - 1
	for _, top := range old[:last] {
		again(top, "")
	}
	again(old[last], TooManyTopUps)
	l.do(t, `UPDATE topup SET asked_at = asked_at - interval '15 minutes' WHERE asked_at > now() - interval '15 minutes'`)
	again(old[last], TooManyTopUps) // Ping may have made them a bit later than we asked
	again(old[last-1], "")          // it is one of those that count
	// He was shown none of them. Only when there is one to pay is he sent to it.
	if text := again(l.wish(t, ws, 1), TooManyTopUps); !strings.Contains(text, "in a quarter of an hour") {
		t.Errorf("Ping answers nothing, and the buyer reads %q", text)
	}
	l.took(t, copyAt(old[1], 0))
	if text := again(l.wish(t, ws, 1), TooManyTopUps); !strings.Contains(text, "pay one") {
		t.Errorf("one can be paid, and the buyer reads %q", text)
	}

	// Ping said no to one: it makes room.
	if err := l.NotMade(t.Context(), old[0].ID); err != nil {
		t.Fatal(err)
	}
	again(old[last], "")

	// One that was answered stays what it is, also when its workspace is frozen since.
	l.took(t, copyAt(old[last], 0))
	freeze(true)
	again(old[last], "")
	freeze(false)
	if err := l.NotMade(t.Context(), old[last].ID); err != nil || l.count(t, `topup WHERE id = $1 AND asked_at IS NOT NULL`, old[last].ID) != 1 {
		t.Errorf("Ping made the payment, and its no from before counts (%v)", err)
	}

	// The settings name another shop now. A payment there would have the old wallet.
	moved := old[last-1]
	var err error
	if moved.Shop, err = l.ShopAt(t.Context(), "https://payments.example.com", "another wallet"); err != nil {
		t.Fatal(err)
	}
	if no := func() Refusal { _, err := l.OrderTopUp(t.Context(), moved); return refused(t, err, NotPossible, "") }(); !strings.Contains(no.Message, "order again") {
		t.Errorf("the buyer reads %q", no.Message)
	}
	moved = old[last]
	moved.Shop.Number++
	kept, err := l.OrderTopUp(t.Context(), moved)
	if err != nil || kept.Shop != old[last].Shop || kept.PaymentID == "" {
		t.Errorf("a payment of the old shop: %+v, %v", kept, err)
	}
}

// How somebody pays is no matter of ours, and neither is the sum that a receipt names: how much
// GRID it adds stands in our own order.
func TestTheOrderSaysHowMuchIsAdded(t *testing.T) {
	l := fresh(t, wide)
	for name, change := range map[string]func(*Money){
		"as it was ordered":     func(*Money) {},
		"in another currency":   func(m *Money) { m.Token, m.UnitPrice, m.Amount = "EUR", 7, "84" },
		"with more decimals":    func(m *Money) { m.Token, m.Decimals, m.UnitPrice, m.Amount = "XYZ", 9, 400_000_000, "4800000000" },
		"no wallet has paid":    func(m *Money) { m.Payer, m.Check = "", NoPayer },
		"after its time":        func(m *Money) { m.Kind = "late" },
		"a test, allowed here":  func(m *Money) { m.Simulated = true },
		"in GRID, a huge price": func(m *Money) { m.Token, m.Decimals, m.UnitPrice, m.Amount = "GRID", 9, 1000*Grid, "12000000000000" },
	} {
		ws := l.funded(t, 1)
		top := l.ordered(t, ws, 12)
		m := receipt(top, change)
		for range 2 {
			l.took(t, copyAt(top, 1, m))
		}
		l.has(t, ws, 1+12*unitMinutes, 0)
		l.is(t, top, "added", 12)
		marked := l.count(t, `credit_entry WHERE kind = 'topup' AND reference = $1 AND why LIKE 'test credit, nobody paid: %'`, m.ID)
		if want := map[bool]int{true: 1, false: 0}[m.Simulated]; marked != want {
			t.Errorf("%s: %d entries are marked as test credit, want %d", name, marked, want)
		}
	}
}

// A purchase has its receipt for as long as the balance shows its line, however many orders
// came to nothing after it.
func TestAPurchaseStaysListed(t *testing.T) {
	l := fresh(t, wide)
	bought, other := l.ordered(t, l.funded(t, 100), 2), l.ordered(t, l.funded(t, 100), 3)
	l.took(t, copyAt(bought, 1, receipt(bought)))
	l.took(t, copyAt(other, 1, receipt(other)))
	var newest TopUp
	for range 25 {
		newest = l.ordered(t, bought.WorkspaceID, 1)
		nothing := copyAt(newest, 1)
		nothing.Status = "canceled"
		l.took(t, nothing)
	}
	l.is(t, bought, "added", 2)
	list, err := l.TopUps(t.Context(), bought.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(list); n != 21 || list[0].ID != newest.ID || list[20].ID != bought.ID {
		t.Errorf("%d top-ups are listed, want the 20 newest and then the one that was paid", n)
	}
}

func TestAReceiptIsCreditOnce(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 100), 2)
	l.is(t, top, "waiting", 0)
	paid := copyAt(top, 1, receipt(top))
	for _, err := range l.atOnce(t, 1000, func(int) error { _, err := l.Take(context.Background(), paid); return err }) {
		refused(t, err, "", "")
	}
	l.has(t, top.WorkspaceID, 100+2*unitMinutes, 0)
	l.is(t, top, "added", 2)
	l.took(t, copyAt(top, 0)) // from before it was paid
	if n := l.count(t, `topup WHERE id = $1 AND status = 'paid'`, top.ID); n != 1 {
		t.Error("an older copy of the payment took the place of a newer one")
	}

	// A late one and a double one are money of their own. Each counts once, in any order.
	double, late := receipt(top), receipt(top)
	copies := []Payment{paid, copyAt(top, 2, paid.Money[0], double), copyAt(top, 3, paid.Money[0], double, late)}
	for _, err := range l.atOnce(t, 60, func(i int) error { _, err := l.Take(context.Background(), copies[(i*7)%3]); return err }) {
		refused(t, err, "", "")
	}
	l.has(t, top.WorkspaceID, 100+6*unitMinutes, 0)
	l.is(t, top, "added", 6)
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms about good money", n)
	}

	// It pays builds like any other credit.
	l.reserved(t, top.WorkspaceID, 100)
	l.has(t, top.WorkspaceID, 12, 100)
}

// One transaction can pay two payments of ours, and one of them twice. Each receipt is money of
// its own: credit once, also when all come at the same moment, and nobody has to look.
func TestReceiptsOfOneTransaction(t *testing.T) {
	l := fresh(t, wide)
	for i := range 40 {
		ws := l.funded(t, 1)
		other := ws
		if i%2 == 0 {
			other = l.funded(t, 1)
		}
		one, two := l.ordered(t, ws, 1), l.ordered(t, other, 1)
		a := receipt(one)
		b, double := receipt(two, outside(a.Outside)), receipt(two, outside(a.Outside))
		copies := []Payment{copyAt(one, 1, a), copyAt(two, 1, b), copyAt(two, 2, b, double)}
		for _, err := range l.atOnce(t, 9, func(i int) error { _, err := l.Take(context.Background(), copies[i%3]); return err }) {
			refused(t, err, "", "")
		}
		for _, m := range []Money{a, b, double} {
			if n := l.count(t, `credit_entry WHERE kind = 'topup' AND reference = $1`, m.ID); n != 1 || l.waits(t, m) != nil {
				t.Fatalf("%d entries for one receipt, and on the list: %+v", n, l.waits(t, m))
			}
		}
		l.is(t, one, "added", 1)
		l.is(t, two, "added", 2)
	}
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms about good money", n)
	}
}

// Wrong money and a receipt have one transaction. Somebody sends the wrong money back at the
// moment when the receipt arrives: it is credit or it went back, never both.
func TestSentBackOrCredit(t *testing.T) {
	l := fresh(t, wide)
	for range 60 {
		top := l.ordered(t, l.funded(t, 1), 1)
		odd := receipt(top, wrong)
		l.took(t, copyAt(top, 1, odd))
		n := l.waits(t, odd).Number
		good := receipt(top, outside(odd.Outside))
		errs := l.atOnce(t, 2, func(i int) error {
			if i == 0 {
				return l.CloseFromPing(context.Background(), n, true, 1, who, "x")
			}
			_, err := l.Take(context.Background(), copyAt(top, 2, odd, good))
			return err
		})
		refused(t, errs[1], "", "")
		if errs[0] != nil {
			refused(t, errs[0], NotPossible, "")
			l.is(t, top, "help", 1) // the wrong money still waits
		} else if a := l.waits(t, good); a == nil || a.Why != SameTransaction || a.MayBook() {
			t.Fatalf("a receipt for money that went back: %+v", a)
		}
	}
}

func TestTheCheckOfThePayer(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	m := receipt(top, check(Unchecked))
	with := func(moment int, c string) Payment { n := m; n.Check = c; return copyAt(top, moment, n) }
	l.took(t, with(1, Unchecked))
	l.has(t, top.WorkspaceID, 1, 0)
	l.is(t, top, "checking", 0)
	if n := l.count(t, `alarm`); n != 0 {
		t.Errorf("%d alarms while Ping checks", n)
	}
	for range 2 {
		l.took(t, with(2, "clear"))
	}
	l.has(t, top.WorkspaceID, 1+unitMinutes, 0)
	l.is(t, top, "added", 1)

	// Restricted: nothing, and an alarm. An older copy that comes late does not hide it.
	top = l.ordered(t, top.WorkspaceID, 1)
	m = receipt(top)
	l.took(t, with(1, Unchecked))
	l.took(t, with(2, Restricted))
	l.took(t, with(1, Unchecked))
	l.has(t, top.WorkspaceID, 1+unitMinutes, 0)
	l.is(t, top, "help", 0)
	a := l.waits(t, m)
	if a == nil || a.Why != Restricted || a.MayBook() || a.MayClose() || !strings.Contains(a.Text(), "send nothing back") {
		t.Fatalf("a restricted payer: %+v", a)
	}
	refused(t, l.BookFromPing(t.Context(), a.Number, top.WorkspaceID, who, "x"), NotPossible, "")
	for _, back := range []bool{true, false} {
		refused(t, l.CloseFromPing(t.Context(), a.Number, back, 1, who, "x"), NotPossible, "")
	}
	if n := l.count(t, `alarm WHERE kind = 'ping_money' AND reference = $1`, m.ID+" "+Restricted); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}
	// Ping says clear after all. Then it is credit like any other.
	l.took(t, with(3, "clear"))
	l.has(t, top.WorkspaceID, 1+2*unitMinutes, 0)
	l.took(t, with(2, Restricted))
	l.is(t, top, "added", 1)

	// Nobody answers for two days.
	top = l.ordered(t, top.WorkspaceID, 1)
	m = receipt(top)
	l.took(t, with(1, Unchecked))
	for _, want := range []int{0, 1, 1} {
		if err := l.lookAtMoney(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := l.count(t, `alarm WHERE kind = 'ping_unchecked' AND reference = $1`, m.ID); n != want {
			t.Errorf("%d alarms about a long check, want %d", n, want)
		}
		if _, err := l.pool.Exec(t.Context(), `UPDATE ping_money SET first_seen = now() - interval '49 hours' WHERE id = $1`, m.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMoneyThatIsNoCredit(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 3)
	lost := l.wish(t, ws, 3)
	for name, c := range map[string]struct {
		of     TopUp
		change func(*Money)
		why    string
		book   bool
	}{
		"a unit less":             {top, units(2), WrongAmount, true},
		"a unit more":             {top, units(4), WrongAmount, true},
		"another price":           {top, func(m *Money) { m.UnitPrice, m.Amount = 9, "27" }, WrongPrice, false},
		"a lower price":           {top, func(m *Money) { m.UnitPrice, m.Amount = 1, "3" }, WrongPrice, false},
		"wrong money":             {top, wrong, WrongMoney, false},
		"wrong, for nobody":       {lost, loose("100000000000"), WrongMoney, false},
		"wrong and restricted":    {top, func(m *Money) { wrong(m); m.Check = Restricted }, Restricted, false},
		"played, and wrong":       {top, func(m *Money) { crumb(m); played(m) }, Played, false},
		"a top-up nobody knows":   {lost, func(*Money) {}, UnknownTopUp, true},
		"unknown, and restricted": {lost, check(Restricted), Restricted, false},
		"nobody knows, unchecked": {lost, check(Unchecked), UnknownTopUp, false},
		"played":                  {top, played, Played, false},
		"a part went back":        {top, back(1), SentBackAtPing, false},
		"a fault of the payment":  {top, func(m *Money) { m.Fault = OtherWallet }, OtherWallet, false},
		"a check nobody knows":    {top, check("maybe"), UnknownValue, false},
	} {
		m := receipt(c.of, c.change)
		p := copyAt(c.of, 1, m)
		if c.of.ID == lost.ID {
			p.ID = "pay_test_lost"
		}
		for range 2 {
			l.took(t, p)
		}
		a := l.waits(t, m)
		if a == nil || a.Why != c.why || a.MayBook() != c.book || a.Text() == "" {
			t.Errorf("%s: %+v, want %s, to book: %v", name, a, c.why, c.book)
			continue
		}
		alarm := m.ID + " " + c.why
		if m.Check == Unchecked {
			alarm += " " + Unchecked
		}
		if n := l.count(t, `alarm WHERE kind = 'ping_money' AND reference = $1`, alarm); n != 1 {
			t.Errorf("%s: %d alarms, want 1", name, n)
		}
		if !c.book {
			refused(t, l.BookFromPing(t.Context(), a.Number, ws, who, "x"), NotPossible, "")
		}
	}
	l.has(t, ws, 1, 0)
	l.is(t, top, "help", 0)

	// Ping has two payments for one top-up. We asked for one, and the other is not it.
	second := copyAt(top, 9, receipt(top))
	second.ID, second.PayAt = "pay_test_second", "https://pay.example.com/second"
	l.took(t, second)
	if a := l.waits(t, second.Money[0]); a == nil || a.Why != UnknownTopUp || l.count(t, `topup WHERE payment_id = $1`, second.ID) != 0 {
		t.Errorf("the money of a second payment: %+v", a)
	}

	// The reference names a top-up of ours, and beside it a workspace that did not order it.
	other := l.funded(t, 1)
	mixed := l.ordered(t, other, 3)
	p := copyAt(mixed, 1, receipt(mixed))
	p.Reference = reference(ws, mixed.ID)
	l.took(t, p)
	if a := l.waits(t, p.Money[0]); a == nil || a.Why != UnknownTopUp {
		t.Errorf("a reference with somebody else's workspace: %+v", a)
	}
	l.has(t, other, 1, 0)

	// The top-up was ordered at one shop of ours, and another shop says that it was paid there.
	elsewhere, err := l.ShopAt(t.Context(), "https://payments.example.com", "another-wallet")
	if err != nil {
		t.Fatal(err)
	}
	p = copyAt(mixed, 2, receipt(mixed))
	p.Shop = elsewhere.Number
	l.took(t, p)
	if a := l.waits(t, p.Money[0]); a == nil || a.Why != UnknownTopUp {
		t.Errorf("paid at another shop than the one of the order: %+v", a)
	}
	l.has(t, other, 1, 0)
	l.is(t, mixed, "waiting", 0)

	// The alarm of money says how much it is, in words for people.
	if n := l.count(t, `alarm WHERE text LIKE '15000.5 GRID arrived%'`); n < 1 {
		t.Error("no alarm names 15000.5 GRID")
	}

	// A payment names what belongs to another one. That one stays as it is.
	mine := receipt(top, units(1))
	l.took(t, copyAt(top, 10, mine))
	stranger := l.ordered(t, l.funded(t, 1), 3)
	stolen := mine
	units(3)(&stolen)
	l.took(t, copyAt(stranger, 11, stolen))
	l.is(t, stranger, "checking", 0)
	if a := l.waits(t, mine); a == nil || a.Quantity != 1 || a.PaymentID != copyAt(top, 0).ID ||
		l.count(t, `alarm WHERE reference = $1`, mine.ID+" in "+copyAt(stranger, 0).ID) != 1 {
		t.Errorf("a receipt in two payments: %+v", a)
	}

	// Under one id Ping suddenly says something else.
	m := receipt(top, check(Unchecked))
	l.took(t, copyAt(top, 12, m))
	m.Outside, m.Check = "tx_other", "clear"
	l.took(t, copyAt(top, 13, m))
	if a := l.waits(t, m); a == nil || a.Why != Changed || a.MayBook() {
		t.Errorf("a receipt that became another one: %+v", a)
	}
	l.has(t, ws, 1, 0)
}

func TestTwoOperatorsBookOneReceipt(t *testing.T) {
	l := fresh(t, wide)
	l.here(t)
	for i := range 20 {
		ws, other := l.funded(t, 1), l.funded(t, 1)
		m := receipt(TopUp{Units: 7, UnitAmount: UnitAmount})
		l.took(t, Payment{Shop: 1, ID: fmt.Sprint("pay_test_lost", i), Reference: strings.Repeat("ab", 32), Status: "paid", ChangedAt: someTime, ExpiresAt: someTime, Money: []Money{m}})
		a := l.waits(t, m)
		if a == nil || a.Why != UnknownTopUp || !a.MayBook() {
			t.Fatalf("a receipt nobody knows: %+v", a)
		}
		spaces := []uuid.UUID{ws, other}
		done := [2]int{}
		for i, err := range l.atOnce(t, 10, func(i int) error {
			return l.BookFromPing(context.Background(), a.Number, spaces[i%2], fmt.Sprint("operator ", i), "he sent us the receipt")
		}) {
			if err == nil {
				done[i%2]++
			} else if no := refused(t, err, AlreadyHandled, ""); !strings.Contains(no.Message, "already booked into workspace") {
				t.Errorf("the second one reads %q", no.Message)
			}
		}
		if done != [2]int{5, 0} && done != [2]int{0, 5} {
			t.Fatalf("booked %v", done)
		}
		if n := l.count(t, `credit_entry WHERE kind = 'topup' AND reference = $1 AND available = $2 AND who LIKE 'operator %' AND why LIKE '%he sent us the receipt'
			AND EXISTS (SELECT 1 FROM ping_money m WHERE m.id = credit_entry.reference AND m.done_by = credit_entry.who AND m.done_why = credit_entry.why)`, m.ID, 7*Grid); n != 1 {
			t.Fatalf("%d entries, want 1", n)
		}
		if l.waits(t, m) != nil {
			t.Error("it still waits")
		}
		refused(t, l.CloseFromPing(t.Context(), a.Number, true, 1, who, "x"), AlreadyHandled, "")
	}
	m := receipt(TopUp{Units: 1, UnitAmount: UnitAmount})
	l.took(t, Payment{Shop: 1, ID: "pay_test_lost", Reference: "order-1042", Status: "paid", ChangedAt: someTime, ExpiresAt: someTime, Money: []Money{m}})
	refused(t, l.BookFromPing(t.Context(), l.waits(t, m).Number, uuid.New(), who, "a typing error"), UnknownWorkspace, "")
	refused(t, l.BookFromPing(t.Context(), 999_999, l.funded(t, 1), who, "x"), UnknownMoney, "")
	refused(t, l.CloseFromPing(t.Context(), 999_999, false, 1, who, "x"), UnknownMoney, "")
}

// One transaction in two receipts, and we know the top-up of neither. A person books both, each
// once, but not one whose transaction somebody has sent back before.
func TestAPersonBooksReceiptsOfOneTransaction(t *testing.T) {
	l := fresh(t, wide)
	l.here(t)
	ws := l.funded(t, 1)
	unit := TopUp{Units: 1, UnitAmount: UnitAmount}
	of := func(payment string, moment int, m ...Money) Payment {
		return Payment{Shop: 1, ID: payment, Reference: "order-1", Status: "paid", ChangedAt: someTime.Add(time.Duration(moment) * time.Second), ExpiresAt: someTime, Money: m}
	}
	one := receipt(unit)
	two := receipt(unit, outside(one.Outside))
	l.took(t, of("pay_test_lost", 1, one, two))
	numbers := []int64{l.waits(t, one).Number, l.waits(t, two).Number}
	for _, err := range l.atOnce(t, 6, func(i int) error { return l.BookFromPing(context.Background(), numbers[i%2], ws, who, "x") }) {
		refused(t, err, "", "")
	}
	l.has(t, ws, 1+2*unitMinutes, 0)

	odd := receipt(unit, wrong)
	l.took(t, of("pay_test_odd", 1, odd))
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, odd).Number, true, 1, who, "sent back"), "", "")
	same := receipt(unit, outside(odd.Outside))
	l.took(t, of("pay_test_odd", 2, odd, same))
	if no := refused(t, l.BookFromPing(t.Context(), l.waits(t, same).Number, ws, who, "x"), NotPossible, ""); !strings.Contains(no.Message, "same transaction was sent back") {
		t.Errorf("the operator reads %q", no.Message)
	}
	l.has(t, ws, 1+2*unitMinutes, 0)
}

// Wrong money goes back once, and what went back is no credit under any other name.
func TestSendingBack(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 1)
	odd := receipt(top, wrong)
	l.took(t, copyAt(top, 1, odd))
	n := l.waits(t, odd).Number
	for i, err := range l.atOnce(t, 10, func(i int) error {
		return l.CloseFromPing(context.Background(), n, true, 1, fmt.Sprint("op", i), "sent back")
	}) {
		if err != nil {
			refused(t, err, AlreadyHandled, "")
		} else if by := l.count(t, `ping_money WHERE number = $1 AND state = 'sent_back' AND done_by = $2 AND done_why = 'sent back'`, n, fmt.Sprint("op", i)); by != 1 {
			t.Errorf("op%d was told yes and is not written down", i)
		}
	}
	if n := l.count(t, `ping_money WHERE state = 'sent_back'`); n != 1 {
		t.Errorf("%d went back", n)
	}
	l.is(t, top, "waiting", 0) // the payment itself is still open
	l.do(t, `UPDATE topup SET status = 'processing' WHERE id = $1`, top.ID)
	l.is(t, top, "checking", 0) // and now he has approved the right amount
	l.do(t, `UPDATE topup SET status = 'open' WHERE id = $1`, top.ID)

	// The same transaction shows up as a receipt.
	same := receipt(top, outside(odd.Outside))
	l.took(t, copyAt(top, 2, odd, same))
	if a := l.waits(t, same); a == nil || a.Why != SameTransaction {
		t.Errorf("a receipt for money that went back: %+v", a)
	}
	l.has(t, ws, 1, 0)

	// The other way round: a receipt of the same transaction was booked, or waits.
	for _, c := range []string{"clear", Unchecked} {
		top := l.ordered(t, l.funded(t, 1), 1)
		good := receipt(top, check(c))
		odd := receipt(top, wrong, outside(good.Outside))
		l.took(t, copyAt(top, 1, odd, good))
		if err := l.CloseFromPing(t.Context(), l.waits(t, odd).Number, true, 1, who, "x"); err == nil {
			t.Error("money went back although a receipt of the same transaction is there")
		} else {
			refused(t, err, NotPossible, "")
		}
		refused(t, l.CloseFromPing(t.Context(), l.waits(t, odd).Number, false, 1, who, "nothing to do"), "", "")
	}

	// Two entries of wrong money in one transaction may be the same money: one goes back.
	top = l.ordered(t, l.funded(t, 1), 1)
	odd = receipt(top, wrong)
	again := receipt(top, wrong, outside(odd.Outside))
	l.took(t, copyAt(top, 1, odd, again))
	if a, b := l.waits(t, odd), l.waits(t, again); a.Why != WrongMoney || b.Why != WrongMoney {
		t.Errorf("before anything is done: %+v and %+v", a, b)
	}
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, odd).Number, true, 1, who, "x"), "", "")
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, again).Number, true, 1, who, "x"), NotPossible, "")
	l.took(t, copyAt(top, 2, odd, again))
	if a := l.waits(t, again); a.Why != SameTransaction {
		t.Errorf("beside money that went back: %+v", a)
	}

	// Whoever has closed the first one may have given a grant for it.
	for _, m := range []func(*Money){wrong, units(3)} {
		top = l.ordered(t, l.funded(t, 1), 1)
		first := receipt(top, m)
		odd = receipt(top, wrong, outside(first.Outside))
		l.took(t, copyAt(top, 1, first, odd))
		refused(t, l.CloseFromPing(t.Context(), l.waits(t, first).Number, false, 1, who, "a grant"), "", "")
		refused(t, l.CloseFromPing(t.Context(), l.waits(t, odd).Number, true, 1, who, "x"), NotPossible, "")
	}

	// Two receipts are two: one goes back by hand, and the other one is credit all the same.
	top = l.ordered(t, l.funded(t, 1), 1)
	less := receipt(top, units(3))
	l.took(t, copyAt(top, 1, less))
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, less).Number, true, 1, who, "x"), "", "")
	l.took(t, copyAt(top, 2, less, receipt(top, outside(less.Outside))))
	l.is(t, top, "added", 1)

	// Nothing goes back before the check is over, and a played one is only closed.
	top = l.ordered(t, l.funded(t, 1), 1)
	early, test := receipt(top, wrong, check(Unchecked)), receipt(top, played)
	// What the check says is a word that we do not know, so nobody is sent anything.
	strange := receipt(top, check("missing"), func(m *Money) { m.Fault = UnknownValue })
	l.took(t, copyAt(top, 1, early, test, strange))
	for _, back := range []bool{true, false} {
		refused(t, l.CloseFromPing(t.Context(), l.waits(t, early).Number, back, 1, who, "x"), NotPossible, "")
	}
	for _, m := range []Money{test, strange} {
		if a := l.waits(t, m); !a.MayClose() || a.MaySendBack() || a.MayBook() {
			t.Errorf("what can be done with %+v", a)
		}
		refused(t, l.CloseFromPing(t.Context(), l.waits(t, m).Number, true, 1, who, "x"), NotPossible, "")
		refused(t, l.CloseFromPing(t.Context(), l.waits(t, m).Number, false, 1, who, "a test"), "", "")
	}

	// Ping gave back by itself what a person of ours has sent back as well.
	top = l.ordered(t, l.funded(t, 1), 1)
	twice := receipt(top, units(3))
	l.took(t, copyAt(top, 1, twice))
	refused(t, l.CloseFromPing(t.Context(), l.waits(t, twice).Number, true, 1, who, "x"), "", "")
	for i := range 2 {
		twice.GivenBack, twice.Fault = 3, SentBackAtPing
		l.took(t, copyAt(top, 2+i, twice))
	}
	if n := l.count(t, `alarm WHERE reference = $1`, twice.ID+" back twice"); n != 1 {
		t.Errorf("%d alarms about money that went back twice, want 1", n)
	}
}

func TestAPaymentToAnotherWallet(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 1)
	p := copyAt(top, 1)
	p.OtherWallet = true
	got, err := l.Take(t.Context(), p)
	if err != nil || got == nil || !got.OtherWallet {
		t.Fatalf("%+v, %v", got, err)
	}
	l.is(t, top, "help", 0)
	if n := l.count(t, `alarm WHERE kind = 'ping_other_wallet' AND reference = $1`, top.ID.String()); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}
	// Later Ping says that it is ours after all. Nobody pays before a person has asked Ping.
	l.took(t, copyAt(top, 2))
	l.is(t, top, "help", 0)
	// It has to be cancelled, so it is looked at although its time is not over.
	next, err := l.Unfinished(t.Context(), top.Shop.Number)
	if err != nil || next == nil || next.ID != top.ID {
		t.Errorf("to look at: %+v, %v", next, err)
	}
}

func TestWhatIsLookedAtAgain(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	open, over, paid := l.ordered(t, ws, 1), l.ordered(t, ws, 1), l.ordered(t, ws, 1)
	p := copyAt(over, 1)
	p.ExpiresAt = time.Now().Add(-time.Minute)
	l.took(t, p)
	l.do(t, `UPDATE topup SET read_at = now() - interval '2 minutes'`) // Ping said that before
	p = copyAt(paid, 1, receipt(paid))
	p.ExpiresAt = time.Now().Add(-time.Minute)
	l.took(t, p)
	var got atomic.Int32
	for _, err := range l.atOnce(t, 20, func(int) error {
		top, err := l.Unfinished(context.Background(), 1)
		if top != nil {
			got.Add(1)
			if top.ID != over.ID {
				return fmt.Errorf("%s is looked at, not %s", top.ID, over.ID)
			}
		}
		return err
	}) {
		refused(t, err, "", "")
	}
	if got.Load() != 1 {
		t.Errorf("%d replicas look at it, want 1", got.Load())
	}
	if _, err := l.pool.Exec(t.Context(), `UPDATE topup SET looked_at = now() - interval '6 minutes'`); err != nil {
		t.Fatal(err)
	}
	if top, err := l.Unfinished(t.Context(), 2); err != nil || top != nil {
		t.Errorf("a shop without payments has one: %+v, %v", top, err)
	}
	if top, err := l.Unfinished(t.Context(), 1); err != nil || top == nil || top.ID != over.ID {
		t.Errorf("without an answer, after six minutes: %+v, %v", top, err)
	}
	l.is(t, open, "waiting", 0)

	// Ping says that nobody has paid: once right after the time, and once a while later. Then
	// nobody asks any more, and nobody waits.
	for _, c := range []struct {
		expired, read string // so long ago
		due           bool
		state         string
	}{
		{"14 minutes", "15 minutes", true, "waiting"}, {"14 minutes", "13 minutes", false, "waiting"},
		{"16 minutes", "15 minutes", true, "waiting"}, {"17 minutes", "1 minute", false, "expired"}, {"9 days", "8 days", false, "expired"},
	} {
		l.do(t, `UPDATE topup SET expires_at = now() - $2::interval, read_at = now() - $3::interval, looked_at = NULL WHERE id = $1`, over.ID, c.expired, c.read)
		if top, err := l.Unfinished(t.Context(), 1); err != nil || (top != nil) != c.due {
			t.Errorf("its time was over %s ago, and Ping told us %s ago: %+v, %v, want one: %v", c.expired, c.read, top, err, c.due)
		}
		l.is(t, over, c.state, 0)
	}
	// Its buyer has approved it, and Ping does not know yet what became of it. He is not told to
	// order again, and we go on asking, less and less often.
	for looked, due := range map[string]bool{"2 days": false, "3 days": true} {
		l.do(t, `UPDATE topup SET status = 'processing', looked_at = now() - $2::interval WHERE id = $1`, over.ID, looked)
		if top, err := l.Unfinished(t.Context(), 1); err != nil || (top != nil) != due {
			t.Errorf("approved, and asked %s ago: %+v, %v, want one: %v", looked, top, err, due)
		}
		l.is(t, over, "checking", 0)
	}
	l.do(t, `UPDATE topup SET status = 'open' WHERE id = $1`, over.ID)
	if err := l.ShopChanged(t.Context(), over.Shop, Shop{}, ""); err != nil || l.count(t, `alarm WHERE kind = 'ping_shop_changed' AND text LIKE '%not finished: 1.%'`) != 1 {
		t.Errorf("what is over counts as not finished (%v)", err)
	}

	// The list of a day: one reader at a time, and from where the last one ended.
	if _, _, due, err := l.ListDue(t.Context(), 1); due || err != nil {
		t.Errorf("a list that is due on the first day: %v", err)
	}
	if _, err := l.pool.Exec(t.Context(), `UPDATE ping_shop SET list_until = now() - interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	got.Store(0)
	for _, err := range l.atOnce(t, 20, func(int) error {
		_, _, due, err := l.ListDue(context.Background(), 1)
		if due {
			got.Add(1)
		}
		return err
	}) {
		refused(t, err, "", "")
	}
	if got.Load() != 1 {
		t.Errorf("%d replicas read the list, want 1", got.Load())
	}
	if _, err := l.pool.Exec(t.Context(), `UPDATE ping_shop SET list_claimed = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	from, until, due, err := l.ListDue(t.Context(), 1)
	if err != nil || !due || until.Sub(from) < 24*time.Hour || time.Since(until) < 119*time.Second {
		t.Fatalf("from %s until %s, due %v, %v", from, until, due, err)
	}
	is := func(until time.Time, claimed bool) {
		t.Helper()
		if n := l.count(t, `ping_shop WHERE list_until = $1 AND (list_claimed IS NOT NULL) = $2`, until, claimed); n != 1 {
			t.Errorf("the list does not end at %s with somebody who reads it: %v", until, claimed)
		}
	}
	read := func(until time.Time, done bool) {
		t.Helper()
		if err := l.ListRead(t.Context(), 1, until, done); err != nil {
			t.Fatal(err)
		}
	}
	half := from.Add(12 * time.Hour)
	read(half, false) // one page of it
	is(half, true)
	read(until, true)
	is(until, false)
	read(from, true) // somebody slow
	is(until, false)
	if _, _, due, err := l.ListDue(t.Context(), 1); due || err != nil {
		t.Errorf("due again on the same day: %v", err)
	}
	if err := l.ListRest(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `ping_shop WHERE list_claimed > now() + interval '45 minutes'`); n != 1 {
		t.Error("a list that cannot be read is read again at once")
	}
	for _, c := range []struct {
		age, alarms int
		reads       string // since when somebody reads it
	}{{1, 0, "2 minutes"}, {3, 0, "5 seconds"}, {3, 1, "2 minutes"}, {3, 1, "2 minutes"}} {
		if _, err := l.pool.Exec(t.Context(), `
			UPDATE ping_shop SET list_until = date_trunc('day', now()) - $1 * interval '1 day', list_claimed = now() - $2::interval`, c.age, c.reads); err != nil {
			t.Fatal(err)
		}
		if err := l.ListIsLate(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if n := l.count(t, `alarm WHERE kind = 'ping_list_late'`); n != c.alarms {
			t.Errorf("%d alarms about a list of %d days ago, want %d", n, c.age, c.alarms)
		}
	}
}

func TestTheDatabaseGuardsTopUps(t *testing.T) {
	l := fresh(t, wide)
	top := l.ordered(t, l.funded(t, 1), 1)
	m := receipt(top)
	l.took(t, copyAt(top, 1, m))
	restricted, odd := receipt(top, check(Restricted)), receipt(top, wrong)
	l.took(t, copyAt(top, 2, m, restricted, odd, receipt(top, wrong, outside(odd.Outside))))
	const book = `UPDATE ping_money SET state = 'booked', done_at = now(), workspace_id = (SELECT workspace_id FROM topup LIMIT 1) WHERE id = `
	for _, sql := range []string{
		`UPDATE ping_money SET state = 'sent_back', done_at = now() WHERE outside = '` + odd.Outside + `'`, // one transaction goes back once
		book + `'` + restricted.ID + `'`, // its payer is not clear
		`UPDATE ping_money SET workspace_id = NULL WHERE id = '` + m.ID + `'`,
		`UPDATE ping_money SET done_at = NULL WHERE id = '` + m.ID + `'`,
		`UPDATE ping_money SET state = 'closed' WHERE id = '` + m.ID + `'`,
		`UPDATE ping_money SET receipt = false WHERE id = '` + m.ID + `'`, // only a receipt is credit
		`UPDATE ping_money SET quantity = 0 WHERE id = '` + m.ID + `'`,
		`UPDATE ping_money SET credit = 0 WHERE id = '` + m.ID + `'`,
		`UPDATE ping_money SET payer_check = 'missing' WHERE id = '` + m.ID + `'`,
		`UPDATE ping_money SET credit = 1 WHERE id = '` + restricted.ID + `'`,
		`UPDATE topup SET units = 0`,
		`UPDATE topup SET unit_price = 0`,                                         // nothing is for free
		`UPDATE ping_money SET taken_back = 1 WHERE id = '` + restricted.ID + `'`, // it never was credit
		`UPDATE ping_money SET taken_back = credit + 1 WHERE id = '` + m.ID + `'`, // more than there was
		`UPDATE ping_money SET outside = '' WHERE id = '` + m.ID + `'`,            // only a line has no transaction
		`UPDATE ping_money SET transfers = 2 WHERE id = '` + restricted.ID + `'`,  // only a line has several
		`UPDATE ping_money SET day = now() WHERE id = '` + m.ID + `'`,             // a line is never credit
		`UPDATE credit_account SET available = -1`,                                // nothing was taken back
		`UPDATE credit_account SET available = -2, taken_back = 1`,                // less was taken back
		`UPDATE credit_account SET taken_back = -1`,                               // nobody gets less than nothing back
		`INSERT INTO ping_shop (address, wallet) SELECT address, wallet FROM ping_shop`,
		`INSERT INTO ping_money (id, shop, receipt, payment_id, reference, buyer, day, token, decimals, amount, outside, payer_check, received_at, changed_at)
			SELECT 'line ' || n, 1, false, 'p', 'r', 'b', now(), 'GRID', 9, 1, 't' || n, 'clear', now(), now() FROM generate_series(1, 2) n`, // two lines for one day
	} {
		if _, err := l.pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("the database took %s", sql)
		}
	}
}

func TestATopUpKilledAroundTheCommit(t *testing.T) {
	l := fresh(t, wide)
	var where atomic.Int32
	dying := New(connect(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		return &cut{Conn: c, where: &where}, err
	}), wide)
	for name, at := range map[string]int32{"before": before, "after": after} {
		t.Run(name, func(t *testing.T) {
			ws := l.funded(t, 1)
			top := l.wish(t, ws, 1)
			m := receipt(top)
			lost := receipt(top)
			unknown := Payment{Shop: 1, ID: "pay_test_lost" + name, Reference: "x", Status: "paid", ChangedAt: someTime, ExpiresAt: someTime, Money: []Money{lost}}
			for _, step := range []struct {
				name  string
				has   int64 // minutes afterwards
				count string
				do    func() error
			}{
				{"order", 1, `topup WHERE id = '` + top.ID.String() + `'`, func() error { _, err := dying.OrderTopUp(t.Context(), top); return err }},
				{"credit", 1 + unitMinutes, `credit_entry WHERE reference = '` + m.ID + `'`, func() error {
					_, err := dying.Take(t.Context(), copyAt(top, 1, m))
					return err
				}},
				{"no credit", 1 + unitMinutes, `alarm WHERE reference = '` + lost.ID + ` unknown_topup'`, func() error { _, err := dying.Take(t.Context(), unknown); return err }},
				{"book", 1 + 2*unitMinutes, `credit_entry WHERE reference = '` + lost.ID + `'`, func() error {
					n := l.waits(t, lost)
					if n == nil { // booked, and nobody heard of it
						return nil
					}
					return dying.BookFromPing(t.Context(), n.Number, ws, who, "x")
				}},
				{"take back", 1 + unitMinutes, `credit_entry WHERE kind = 'takeback' AND reference LIKE '` + m.ID + ` %'`, func() error {
					n := m
					back(1)(&n)
					_, err := dying.Take(t.Context(), copyAt(top, 2, n))
					return err
				}},
			} {
				where.Store(at)
				var no *Refusal
				if err := step.do(); err == nil || errors.As(err, &no) {
					t.Fatalf("%s: the connection was cut and the answer is %v", step.name, err)
				}
				if n, want := l.count(t, step.count), int(at-before); n != want {
					t.Errorf("%s: %d rows after the cut, want %d", step.name, n, want)
				}
				if err := step.do(); err != nil {
					t.Errorf("%s, repeated: %v", step.name, err)
				}
				if n := l.count(t, step.count); n != 1 {
					t.Errorf("%s: %d rows, want 1", step.name, n)
				}
				l.has(t, ws, step.has, 0)
			}
		})
	}
}

// Every kind of money, in every order and many times, from two replicas, beside builds and
// operators, while the database cuts connections. Afterwards each message comes once more, as
// Ping does until it hears a yes. The credit is then what the receipts say, to the last one.
func TestTopUpsWithCutConnectionsKeepEverySum(t *testing.T) {
	limits := wide
	l := fresh(t, limits)
	replicas := []*Ledger{l, New(connect(t, nil), limits)}
	spaces := []uuid.UUID{l.funded(t, 5000), l.funded(t, 5000), l.funded(t, 5000)}

	type sent struct {
		copies []Payment // what Ping says, the oldest first
		ws     uuid.UUID
	}
	var all []sent
	type hand struct {
		a  Arrived
		ws uuid.UUID
	}
	var hands []hand
	want := map[uuid.UUID]int64{} // units, for what is credit without a person
	seed := rand.New(rand.NewPCG(868, 25))
	l.here(t)
	for i := range 72 {
		ws := spaces[i%3]
		top := TopUp{ID: uuid.New(), WorkspaceID: ws, Units: 1 + seed.IntN(4), UnitAmount: UnitAmount, Who: who, Request: "{}"}
		if _, err := l.pool.Exec(t.Context(), `INSERT INTO topup (id, workspace_id, shop, units, unit_amount, currency, unit_price, who, request) VALUES ($1, $2, 1, $3, $4, 'USD', 8, $5, '')`,
			top.ID, ws, top.Units, top.UnitAmount, who); err != nil {
			t.Fatal(err)
		}
		one, two := receipt(top), receipt(top)
		s := sent{ws: ws, copies: []Payment{copyAt(top, 0)}}
		add := func(m ...Money) { s.copies = append(s.copies, copyAt(top, len(s.copies), m...)) }
		first := func(c string) Money { m := one; m.Check = c; return m }
		switch i % 9 {
		case 0: // paid, then paid again
			add(one)
			add(one, two)
			want[ws] += int64(2 * top.Units)
		case 1: // checked first
			add(first(Unchecked))
			add(first("clear"))
			want[ws] += int64(top.Units)
		case 2: // restricted
			add(first(Unchecked))
			add(first(Restricted))
		case 3: // played, and wrong
			odd := []Money{receipt(top, played), receipt(top, wrong)}
			for range 1 + seed.IntN(3) {
				odd = append(odd, receipt(top, crumb), receipt(top, crumb))
				add(odd...)
			}
		case 4: // two receipts in one transaction
			two.Outside = one.Outside
			add(one)
			add(one, two)
			want[ws] += int64(2 * top.Units)
		case 5: // a part of it goes back
			add(one)
			back := one
			back.GivenBack, back.Fault = 1, SentBackAtPing
			add(back)
			l.took(t, s.copies[1]) // it was credit before that. If not, a person decides
			want[ws] += int64(top.Units) - 1
		case 6: // Ping does not name it any more
			add(one)
			add()
			want[ws] += int64(top.Units)
		case 7: // restricted, and clear after all
			add(first(Restricted))
			add(first("clear"))
			want[ws] += int64(top.Units)
		case 8: // checked a second time
			add(one)
			add(first(Unchecked))
			add(one)
			want[ws] += int64(top.Units)
		}
		all = append(all, s)
		// One transaction with one receipt that is credit in the end: a person may be faster, or beside it.
		if i%9 == 1 || i%9 > 5 {
			hands = append(hands, hand{byHand(one), ws})
			if n := l.written(t, byHand(one)); i%2 == 0 {
				refused(t, l.Book(t.Context(), n, ws, who, "x"), "", "")
			}
		}
	}

	ctx := context.Background()
	stop, cutter := make(chan struct{}), connect(t, nil)
	var beside sync.WaitGroup
	var cuts, worked, unknown atomic.Int64
	beside.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if tag, err := cutter.Exec(ctx, `
				SELECT pg_terminate_backend(pid) FROM pg_stat_activity
				 WHERE datname = current_database() AND pid <> pg_backend_pid() AND state <> 'idle' ORDER BY random() LIMIT 2`); err == nil {
				cuts.Add(tag.RowsAffected())
			}
		}
	})
	l.atOnce(t, 40, func(worker int) error {
		r := rand.New(rand.NewPCG(25, uint64(worker)))
		for range 120 {
			l, s := replicas[r.IntN(2)], all[r.IntN(len(all))]
			var err error
			switch r.IntN(9) {
			case 8:
				h := hands[r.IntN(len(hands))]
				var n int64
				if n, err = l.WriteDown(ctx, h.a); err == nil {
					err = l.Book(ctx, n, h.ws, who, "x")
				}
			case 0:
				b := build()
				if _, err = l.Reserve(ctx, Order{BuildID: b, WorkspaceID: s.ws, APIKey: "ci", Minutes: 3}); err == nil {
					_, err = l.Close(ctx, b, s.ws, ran(time.Minute, uuid.New()))
				}
			case 1: // an operator tries what he must not
				err = l.BookFromPing(ctx, 1+r.Int64N(200), spaces[r.IntN(3)], who, "x")
			case 2:
				err = l.CloseFromPing(ctx, 1+r.Int64N(200), r.IntN(2) == 0, 1+r.Int64N(4), who, "x")
			default:
				_, err = l.Take(ctx, s.copies[r.IntN(len(s.copies))])
			}
			var no *Refusal
			if err == nil {
				worked.Add(1)
			} else if !errors.As(err, &no) {
				unknown.Add(1)
			}
		}
		return nil
	})
	close(stop)
	beside.Wait()
	l.pool.Reset() // the last cut can have hit a connection that lies idle
	if cuts.Load() == 0 || worked.Load() == 0 || unknown.Load() == 0 {
		t.Errorf("%d connections were cut, %d calls worked, of %d nobody knows: that tried nothing", cuts.Load(), worked.Load(), unknown.Load())
	}
	for _, s := range all {
		for _, p := range s.copies {
			l.took(t, p) // Ping goes on until it hears a yes
		}
	}
	for ws, units := range want {
		var got int64
		if err := l.pool.QueryRow(ctx, `SELECT coalesce(sum(available), 0)::bigint FROM credit_entry WHERE workspace_id = $1 AND kind IN ('topup', 'takeback')`, ws).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != units*UnitAmount {
			t.Errorf("workspace %s got %d, its receipts say %d", ws, got, units*UnitAmount)
		}
	}
}

// Whoever has the lock of an account gets the one of a transaction as well: Take waits for the
// account first, like Book does. In the other order the two would wait for each other. Here
// Ping gives back what a person has booked, for we know no top-up of it.
func TestTheAccountIsLockedFirst(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	lost := l.wish(t, ws, 1)
	m := receipt(lost)
	l.took(t, copyAt(lost, 1, m))
	refused(t, l.BookFromPing(t.Context(), l.waits(t, m).Number, ws, who, "x"), "", "")
	back(1)(&m)
	tx, err := l.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM credit_account WHERE workspace_id = $1 FOR UPDATE`, ws); err != nil {
		t.Fatal(err)
	}
	took := make(chan error, 1)
	go func() { _, err := l.Take(context.Background(), copyAt(lost, 2, m)); took <- err }()
	for end := time.Now().Add(20 * time.Second); l.count(t, `pg_locks WHERE NOT granted`) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("Take does not wait for the account")
		}
	}
	var free bool
	if err := tx.QueryRow(t.Context(), `SELECT pg_try_advisory_xact_lock(hashtextextended('ping begins ' || left($1, 40), 868))`, m.Outside).Scan(&free); err != nil || !free {
		t.Errorf("Take has locked the transaction, and waits for the account (%v)", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	refused(t, <-took, "", "")
	l.has(t, ws, 1, 0)
}

// Several copies of one payment arrive at once, and no account of ours is behind it. Its small
// transfers are counted once.
func TestSmallTransfersOfNobodyAreCountedOnce(t *testing.T) {
	l := fresh(t, wide)
	for range 20 {
		lost := l.wish(t, l.funded(t, 1), 1)
		p := copyAt(lost, 1, receipt(lost, crumb), receipt(lost, crumb))
		for _, err := range l.atOnce(t, 8, func(int) error { _, err := l.Take(context.Background(), p); return err }) {
			refused(t, err, "", "")
		}
		if lines := l.line(t, lost.WorkspaceID); len(lines) != 1 || lines[0].Transfers != 2 {
			t.Fatalf("the lines: %+v", lines)
		}
	}
}
