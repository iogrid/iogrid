//go:build integration

package ping

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// around looks once at everything, as Run does each minute.
func (m *market) around(s *Shop) {
	m.Helper()
	if err := s.round(context.Background()); err != nil {
		m.Log(err)
	}
}

// run lets Run work until it was enough.
func (m *market) run(s *Shop, enough func() bool) {
	m.Helper()
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { s.Run(ctx); close(ended) }()
	for end := time.Now().Add(20 * time.Second); !enough() && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		m.Fatal("Run does not end")
	}
}

// noKeys makes the gateway one that has no public keys, as it was before there were any.
func noKeys(gateway *pingtest.Ping) {
	gateway.SignWith()
	gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == wire.EventKeys {
			w.WriteHeader(http.StatusNotFound)
		}
		return r.URL.Path == wire.EventKeys
	})
}

// Somebody has paid, and then a file of the connection is missing or wrong, and Ping has no public
// keys either. The shop sells nothing and says so. Without the secret of the messages we still read what became of the
// payment, and without the key an operator hears of it, every day until it is right.
func TestTheConnectionBreaksAfterAPayment(t *testing.T) {
	for name, c := range map[string]struct {
		file, words string
		credit      int64
	}{
		"no events": {"events", "", unit}, "wrong events": {"events", "whsec_c2hvcnQ=", unit},
		"no token": {"token", "", 0}, "two tokens": {"token", "one-token-of-ours another-token-of-ours", 0},
	} {
		t.Run(name, func(t *testing.T) {
			m := open(t)
			noKeys(m.gateway)
			path := filepath.Join(m.shop.settings.dir, c.file)
			good, err := os.ReadFile(path)
			m.must(err)
			m.must(os.WriteFile(path, []byte(c.words), 0o600))
			m.around(m.shop)
			if n := m.alarms("ping_not_connected"); n != 0 {
				t.Errorf("%d alarms where nobody has bought anything", n)
			}
			if n := m.alarms("ping_broken"); n != 1 {
				t.Errorf("%d alarms that nobody can buy, and the page says that we know", n)
			}
			if sells, broken, err := m.shop.Offer(t.Context(), m.ws); sells || !broken || err != nil {
				t.Errorf("sells %v, broken %v, %v", sells, broken, err)
			}
			if _, err := m.shop.Buy(t.Context(), uuid.New(), m.ws, 1, owner); err == nil {
				t.Error("it is sold")
			}

			m.must(os.WriteFile(path, good, 0o600))
			top, pay := m.buy(1)
			if !m.shop.Payable(top) {
				t.Error("nobody can pay with a good connection")
			}
			paid := m.gateway.Pay(pay)
			m.do(`UPDATE topup SET expires_at = now() - interval '2 hours', read_at = now() - interval '3 hours'`)
			m.must(os.WriteFile(path, []byte(c.words), 0o600))
			if m.shop.Payable(top) {
				t.Error("somebody is sent to pay what we cannot look after")
			}
			for range 2 {
				m.around(m.shop)
			}
			m.credit(c.credit)
			if n, want := m.alarms("ping_not_connected"), map[bool]int{true: 0, false: 1}[c.credit > 0]; n != want {
				t.Errorf("%d alarms, want %d", n, want)
			}
			if err := m.send(paid); err == nil {
				t.Error("a message was taken, and nobody could do anything with it")
			}

			// The file is right again. Nobody has to start anything.
			m.must(os.WriteFile(path, good, 0o600))
			m.must(m.send(paid))
			m.credit(unit)
			if sells, broken, err := m.shop.Offer(t.Context(), m.ws); !sells || broken || err != nil {
				t.Errorf("sells %v, broken %v, %v", sells, broken, err)
			}
		})
	}
}

// Ping says something else about a payment after it became credit. Only what it has given back
// to the buyer is taken back.
func TestPingChangesItsMindAfterTheCredit(t *testing.T) {
	m := open(t)
	bought := func() string {
		_, pay := m.buy(3)
		m.must(m.send(m.gateway.Pay(pay)))
		m.must(m.expireAll())
		return pay
	}
	m.must(m.send(m.gateway.Change(bought(), func(p *pingtest.Payment) { p.Receipts[0].RefundedQuantity = new(1) })))
	m.credit(2 * unit)
	if n := m.alarms("ping_taken_back"); n != 1 {
		t.Errorf("%d alarms about what went back, want 1", n)
	}
	m.must(m.send(m.gateway.Change(bought(), func(p *pingtest.Payment) {
		p.Receipts[0].Quantity, p.Receipts[0].PaidMinor = 1, p.Receipts[0].UnitMinor
	})))
	m.must(m.send(m.gateway.Change(bought(), func(p *pingtest.Payment) { p.Receipts, p.Status = []wire.Receipt{}, "open" })))
	m.must(m.send(m.gateway.Checked(bought(), "restricted")))
	m.credit(11 * unit)
	if n := m.alarms("ping_changed"); n != 3 {
		t.Errorf("%d alarms about what looks different, want 3", n)
	}

	// Its shop does not know the payment any more, nor the order.
	lost := bought()
	said := m.gateway.Change(lost, func(*pingtest.Payment) {})
	m.gateway.Forget(lost, true)
	for range 2 {
		m.must(m.send(said))
	}
	m.credit(14 * unit)
	if n := m.alarms("ping_lost_payment"); n != 1 {
		t.Errorf("%d alarms about a lost payment, want 1", n)
	}
}

// fromTheRunbook is the command that an operator gives after Ping has lost payments, with another
// time than the example's.
func fromTheRunbook(t *testing.T, since string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`-c "(UPDATE topup SET again[^"]*timestamptz ')[^']*('[^"]*)"`).FindSubmatch(raw)
	if found == nil {
		t.Fatal("the runbook has no command that repeats the orders")
	}
	return string(found[1]) + since + string(found[2])
}

// Ping does not know the payments of the last hour. One command repeats what we ordered since
// then, with the same key and the same words, and the same money is not credit a second time.
func TestPingHasLostPayments(t *testing.T) {
	m := open(t)
	_, before := m.buy(1)
	m.must(m.expireAll())
	m.do(`UPDATE topup SET asked_at = now() - interval '1 day'`)
	_, credited := m.buy(1)
	_, unheard := m.buy(2)
	m.must(m.send(m.gateway.Pay(credited)))
	receipts := m.gateway.Get(credited).Receipts
	m.credit(unit)
	for _, pay := range []string{credited, unheard} {
		m.gateway.Forget(pay, false)
	}

	calls := func(f func()) (orders []string) {
		m.gateway.Instead(func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost {
				orders = append(orders, r.Header.Get(wire.IdempotencyKey))
			}
			return false
		})
		defer m.gateway.Instead(nil)
		f()
		return orders
	}
	if n := calls(func() { m.must(m.finish()) }); len(n) != 0 {
		t.Errorf("orders were repeated, and nobody asked for it: %q", n)
	}
	m.do(fromTheRunbook(t, time.Now().Add(-time.Hour).Format(time.RFC3339)))
	orders := calls(func() {
		for range 3 {
			m.must(m.finish())
		}
	})
	if len(orders) != 2 || orders[0] == orders[1] {
		t.Errorf("the orders %q were repeated, want each of two once", orders)
	}
	if ids := m.gateway.IDs(); len(ids) != 3 || !slices.Contains(ids, before) || !slices.Contains(ids, credited) || !slices.Contains(ids, unheard) {
		t.Errorf("Ping has the payments %q, want the same as before", ids)
	}
	m.credit(unit)

	// The money comes again, first without the check of its payer.
	again := receipts[0]
	again.Kind, again.PayerCheck = "late", new("unchecked")
	m.must(m.send(m.gateway.Change(credited, func(p *pingtest.Payment) { p.Receipts, p.Status = []wire.Receipt{again}, "paid" })))
	m.must(m.send(m.gateway.Checked(credited, "clear")))
	m.credit(unit)
	m.must(m.send(m.gateway.Pay(unheard)))
	m.credit(3 * unit)
	if a, b, c := m.alarms("ping_lost_payment"), m.alarms("ping_answer"), m.alarms("ping_taken_back"); a+b+c != 0 {
		t.Errorf("%d, %d and %d alarms about a loss that we know of", a, b, c)
	}

	// Ping is away when the command is given: the mark stays until there is an answer.
	m.do(fromTheRunbook(t, time.Now().Add(-time.Hour).Format(time.RFC3339)))
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	if err := m.finish(); err == nil {
		t.Error("Ping is away, and nobody says so")
	}
	m.gateway.Instead(nil)
	m.do(`UPDATE topup SET looked_at = now() - interval '6 minutes'`)
	if n := calls(func() { m.must(m.finish()) }); len(n) != 2 {
		t.Errorf("%d orders after Ping is back, want 2", len(n))
	}
}

// Money that we have handled comes under another id, as money that pays for nothing or as a
// receipt, and in a payment that has nothing to do with it. Only the transaction is the same, so
// that is what we know it by, whoever handled it and however.
func TestHandledMoneyComesAgain(t *testing.T) {
	m := open(t)
	price := func(outside string) func(*wire.Unmatched) {
		return func(u *wire.Unmatched) {
			u.TokenAmount = "1000000000"
			if outside != "" {
				u.ExternalReference = outside
			}
		}
	}
	_, credited := m.buy(1)
	m.must(m.send(m.gateway.Pay(credited)))
	_, back := m.buy(1)
	_, closed := m.buy(1)
	for i, pay := range []string{back, closed} {
		m.must(m.send(m.gateway.PayWrong(pay, price(""))))
		m.must(m.ledger.CloseFromPing(t.Context(), m.waiting()[0].Number, i == 0, 1, owner, "x"))
	}
	byHand := func(outside string, end func(int64) error) string {
		n, err := m.ledger.WriteDown(t.Context(), ledger.Arrived{Transaction: outside, Amount: unit, Note: "x", NotedBy: owner})
		m.must(err)
		m.must(end(n))
		return outside
	}
	handled := map[string]string{
		"credit":         m.gateway.Get(credited).Receipts[0].ExternalReference,
		"sent back":      m.gateway.Get(back).Unmatched[0].ExternalReference,
		"closed":         m.gateway.Get(closed).Unmatched[0].ExternalReference,
		"credit by hand": byHand("hand-1", func(n int64) error { return m.ledger.Book(t.Context(), n, m.ws, owner, "x") }),
		"sent by hand":   byHand("hand-2", func(n int64) error { return m.ledger.CloseMoney(t.Context(), n, true, owner, "x") }),
		"closed by hand": byHand("hand-3", func(n int64) error { return m.ledger.CloseMoney(t.Context(), n, false, owner, "x") }),
	}
	m.credit(2 * unit)

	for _, pay := range []string{credited, back, closed} {
		m.gateway.Forget(pay, false)
	}
	m.do(fromTheRunbook(t, time.Now().Add(-time.Hour).Format(time.RFC3339)))
	m.must(m.finish())
	m.must(m.expireAll())
	_, other := m.buy(1)
	for what, outside := range handled {
		m.must(m.send(m.gateway.PayWrong(other, price(outside))))
		if what != "credit" { // one that was a receipt comes as the same receipt, or as wrong money
			m.must(m.send(m.gateway.Pay(other, func(r *wire.Receipt) { r.ExternalReference = outside })))
		}
	}
	m.credit(2 * unit)
	list := m.waiting()
	if len(list) != 2*len(handled)-1 {
		t.Errorf("%d entries wait, want %d", len(list), 2*len(handled)-1)
	}
	for _, a := range list {
		if a.Why != ledger.SameTransaction || a.MayBook() || a.MaySendBack() {
			t.Errorf("the operator may do more than close %+v", a)
		}
		for _, err := range []error{
			m.ledger.BookFromPing(t.Context(), a.Number, m.ws, owner, "x"),
			m.ledger.CloseFromPing(t.Context(), a.Number, true, 1, owner, "x"),
		} {
			if no := (*ledger.Refusal)(nil); !errors.As(err, &no) || no.Code != ledger.NotPossible {
				t.Errorf("%s: %v", a.Outside, err)
			}
		}
		m.must(m.ledger.CloseFromPing(t.Context(), a.Number, false, 1, owner, "the same money"))
	}
	m.credit(2 * unit)
}

// What Ping gave back to the buyer is taken back here once, also when its answer says less of it
// for a while and then the same again. Until then nobody gets the credit back.
func TestARefundIsMissingForAWhile(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.Pay(pay)))
	receipt := m.gateway.Get(pay).Receipts[0]
	with := func(units int) {
		r := receipt
		r.Kind, r.RefundedQuantity = "late", new(units)
		m.must(m.send(m.gateway.Change(pay, func(p *pingtest.Payment) { p.Status, p.Receipts = "expired", []wire.Receipt{r} })))
	}
	with(1)
	m.credit(0)
	m.gateway.Forget(pay, false)
	m.do(fromTheRunbook(t, time.Now().Add(-time.Hour).Format(time.RFC3339)))
	m.must(m.finish())
	m.credit(0)
	for _, units := range []int{0, 1, 1} {
		with(units)
		m.credit(0)
	}
	var texts int
	m.must(m.pool.QueryRow(t.Context(), `SELECT count(*) FROM alarm WHERE text LIKE '%give a grant only when the buyer did not get his money (8.2 of the runbook)%'`).Scan(&texts))
	if texts != 1 {
		t.Errorf("%d alarms say what a refund that is missing can mean, want 1", texts)
	}
}

// A payment to a wallet that is not ours was cancelled, and is open again: it is cancelled again.
func TestACancelledPaymentIsOpenAgain(t *testing.T) {
	m := open(t)
	m.gateway.PayTo = pingtest.OtherWallet
	if _, err := m.shop.Buy(t.Context(), uuid.New(), m.ws, 1, owner); err == nil {
		t.Fatal("a payment to another wallet was sold")
	}
	pay := m.gateway.IDs()[0]
	m.gateway.Forget(pay, false)
	m.do(fromTheRunbook(t, time.Now().Add(-time.Hour).Format(time.RFC3339)))
	m.must(m.finish())
	if got := m.gateway.Get(pay).Status; got != "canceled" {
		t.Errorf("the payment is %q, want canceled", got)
	}
}

// The settings name another shop: another wallet, so another key, another secret and here even
// another gateway. What was opened before is asked for at the old one, for as long as its files
// are there, and without them an alarm says so.
func TestTheShopChangesWhilePaymentsAreOpen(t *testing.T) {
	m := open(t)
	old, oldGateway := m.shop.settings, m.gateway
	oldGateway.Behind = 5 * time.Minute // so that its list names what happens here
	_, first := m.buy(1)
	_, second := m.buy(1)
	third, _ := m.buy(1)

	gateway, settings := pingtest.New(), old
	gateway.PayTo = pingtest.OtherWallet
	srv := httptest.NewServer(gateway)
	defer srv.Close()
	settings.address, settings.wallet, settings.dir = srv.URL, pingtest.OtherWallet, t.TempDir()
	write(t, settings.dir, "token", gateway.Tokens...)
	write(t, settings.dir, "events", gateway.Secrets...)
	m.shop = NewShop(settings, m.ledger, slog.New(slog.DiscardHandler))
	m.shop.caller.apart = 0

	// Without the old files the message is nobody's, and both alarms rise.
	paid := oldGateway.Pay(first)
	if err := m.send(paid); err == nil {
		t.Error("a message of the old shop was taken without its secret")
	}
	m.around(m.shop)
	if a, b := m.alarms("ping_not_connected"), m.alarms("ping_shop_changed"); a != 1 || b != 1 {
		t.Errorf("%d and %d alarms, want 1 and 1", a, b)
	}
	if m.shop.Payable(third) {
		t.Error("somebody is sent to pay at a shop that we cannot ask")
	}

	write(t, settings.dir, "token-"+old.wallet, oldGateway.Tokens...)
	write(t, settings.dir, "events-"+old.wallet, oldGateway.Secrets...)
	calls := len(gateway.Calls())
	m.must(m.send(paid))
	m.credit(unit)
	if n := len(gateway.Calls()); n != calls {
		t.Errorf("the new shop was asked %d times about a payment of the old one", n-calls)
	}
	if !m.shop.Payable(third) {
		t.Error("a payment of the old shop cannot be paid, though we can ask for it")
	}
	oldGateway.Pay(second) // and its message is lost
	m.do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes' WHERE payment_id = $1`, second)
	m.around(m.shop)
	m.credit(2 * unit)
	if n := len(oldGateway.IDs()); n != 3 {
		t.Errorf("the old shop has %d payments", n)
	}

	// New orders go to the new shop, each with its own secret.
	m.gateway = gateway
	_, pay := m.buy(1)
	if !slices.Contains(gateway.IDs(), pay) {
		t.Errorf("%s is no payment of the new shop", pay)
	}
	m.must(m.send(gateway.Pay(pay)))
	m.credit(3 * unit)

	// The list of the old shop is read, too: somebody pays twice, after everything has ended.
	oldGateway.Pay(second)
	m.do(`UPDATE ping_shop SET list_until = now() - interval '25 hours'`)
	m.around(m.shop)
	m.credit(4 * unit)
}

// Only the address changes, and one secret signs for both. So the secret does not say where to
// ask: each payment is asked for where it was opened.
func TestPingHasAnotherAddress(t *testing.T) {
	m := open(t)
	_, first := m.buy(1)
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		m.gateway.ServeHTTP(w, r)
	}))
	defer srv.Close()
	m.shop.settings.address = srv.URL
	write(t, m.shop.settings.dir, "token-"+m.shop.settings.wallet, m.gateway.Tokens...)
	write(t, m.shop.settings.dir, "events-"+m.shop.settings.wallet, m.gateway.Secrets...)
	_, second := m.buy(1)
	for _, one := range []struct {
		payment string
		there   int64
	}{{first, 0}, {second, 1}} {
		before := asked.Load()
		m.must(m.send(m.gateway.Pay(one.payment)))
		if n := asked.Load() - before; n != one.there {
			t.Errorf("%s: the new address was asked %d times, want %d", one.payment, n, one.there)
		}
	}
	m.credit(2 * unit)
}

// Ping itself has moved, and an operator has written the new address to the shop, as the runbook
// says: what is open goes on there, with the files that are there.
func TestPingHasMoved(t *testing.T) {
	m := open(t)
	_, one := m.buy(1)
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		m.gateway.ServeHTTP(w, r)
	}))
	defer srv.Close()
	m.do(`UPDATE ping_shop SET address = $1 WHERE address = $2 AND wallet = $3`, srv.URL, m.shop.settings.address, m.shop.settings.wallet)
	m.shop.settings.address = srv.URL
	m.must(m.send(m.gateway.Pay(one)))
	m.credit(unit)
	if asked.Load() != 1 {
		t.Errorf("the new address was asked %d times", asked.Load())
	}
	m.around(m.shop)
	if a, b := m.alarms("ping_not_connected"), m.alarms("ping_shop_changed"); a+b != 0 {
		t.Errorf("%d and %d alarms about the same shop", a, b)
	}
}

// The way back: who takes only the address out sells nothing any more and says nothing about
// it, and everything that is open goes on to its end.
func TestTheAddressIsTakenOut(t *testing.T) {
	m := open(t)
	_, one := m.buy(1)
	top, two := m.buy(1)
	m.shop.settings.address = ""
	if sells, broken, err := m.shop.Offer(t.Context(), m.ws); sells || broken || err != nil {
		t.Errorf("sells %v, broken %v, %v", sells, broken, err)
	}
	if !m.shop.Payable(top) {
		t.Error("an open payment cannot be paid any more")
	}
	m.must(m.send(m.gateway.Pay(one)))
	m.credit(unit)
	m.gateway.Pay(two)
	m.do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes'`)
	m.around(m.shop)
	m.credit(2 * unit)
	if a, b, c := m.alarms("ping_not_connected"), m.alarms("ping_shop_changed"), m.alarms("ping_broken"); a+b+c != 0 {
		t.Errorf("%d, %d and %d alarms about a shop that works", a, b, c)
	}
}

// An address that is none, or that a browser must not open, is not sold, and an operator hears of it.
func TestNobodyIsSentToABadAddress(t *testing.T) {
	m := open(t)
	for i, address := range []string{"javascript:alert(1)//", "http://pay.example.com/", "/"} {
		m.gateway.Checkout = address
		if top, err := m.shop.Buy(t.Context(), uuid.New(), m.ws, 1, owner); err == nil {
			t.Errorf("%q was sold: %s", address, top.PayAt)
		}
		if n := m.alarms("ping_answer"); n != i+1 {
			t.Errorf("%q: %d alarms, want %d", address, n, i+1)
		}
		m.must(m.expireAll())
	}
}

// What nobody calls raises no alarm: the loop itself looks at the list and at Ping's refusals.
func TestRunRaisesItsAlarms(t *testing.T) {
	m := open(t)
	m.buy(1)
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusForbidden)
		return true
	})
	m.do(`UPDATE ping_shop SET list_until = now() - interval '30 hours'`)
	if err := m.compare(); err == nil || m.alarms("ping_answer") != 1 {
		t.Errorf("the list is refused: %v, %d alarms, want 1", err, m.alarms("ping_answer"))
	}
	for _, c := range [][2]string{
		{"ping_list_late", `UPDATE ping_shop SET list_until = now() - interval '3 days', list_claimed = now() - interval '5 minutes'`},
		{"ping_not_connected", `UPDATE topup SET expires_at = now() - interval '2 hours', read_at = now() - interval '2 hours', looked_at = now() - interval '2 minutes'`},
	} {
		if n := m.alarms(c[0]); n != 0 {
			t.Errorf("%s: %d alarms too early", c[0], n)
		}
		m.do(c[1])
		m.run(m.shop, func() bool { return m.alarms(c[0]) > 0 })
		if n := m.alarms(c[0]); n != 1 {
			t.Errorf("%s: %d alarms, want 1", c[0], n)
		}
	}
}

// Our file with the secret of the messages has the right form and is the wrong one, and Ping has
// no public keys. The log says so, once a minute and not once a message.
func TestAWrongSecretIsHeardOf(t *testing.T) {
	m := open(t)
	noKeys(m.gateway)
	_, pay := m.buy(1)
	paid := m.gateway.Pay(pay)
	write(t, m.shop.settings.dir, "events", pingtest.Key())
	for range 7 {
		if err := m.send(paid); err == nil {
			t.Fatal("a message with another secret was taken")
		}
	}
	m.run(m.shop, func() bool { return strings.Contains(m.logged.String(), "were refused") })
	said := m.logged.String()
	if strings.Count(said, "were refused") != 1 || !strings.Contains(said, "messages=7") {
		t.Errorf("the log says %s", said)
	}
}

// Our file with the key has the right form and holds the key of somebody else. The log and an
// alarm say so at the start and not with the first buyer, once, and the log says when it is right.
func TestAWrongKeyIsHeardOf(t *testing.T) {
	m := open(t)
	good := m.gateway.Tokens
	m.gateway.Tokens = []string{"token-" + pingtest.Key()[6:]}
	said := m.shop.say(t.Context(), "nothing")
	said = m.shop.say(t.Context(), said)
	log := m.logged.String()
	if strings.Count(log, "connected to Ping") != 1 || !strings.Contains(log, "does not answer as it should") || m.alarms("ping_answer") != 1 {
		t.Errorf("a wrong key: %d alarms, and the log says %s", m.alarms("ping_answer"), log)
	}
	m.gateway.Tokens = good
	said = m.shop.say(t.Context(), said)
	calls := len(m.gateway.Calls())
	if said != "" || strings.Count(m.logged.String(), "tokens can be bought") != 1 {
		t.Errorf("the right key: %q, and the log says %s", said, m.logged.String())
	}
	if m.shop.say(t.Context(), said); len(m.gateway.Calls()) != calls {
		t.Error("Ping is asked again after it has answered")
	}
}

// An operator freezes a workspace between two tries of one order.
func TestFrozenBetweenTwoTries(t *testing.T) {
	m := open(t)
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusBadGateway)
		return true
	})
	id := uuid.New()
	if _, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner); err == nil {
		t.Fatal("sold without Ping")
	}
	m.gateway.Instead(nil)
	m.must(m.ledger.Freeze(t.Context(), m.ws, true, owner, "abuse"))
	if top, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner); err == nil {
		t.Errorf("a frozen workspace pays at %s", top.PayAt)
	}
	if n := len(m.gateway.IDs()); n != 0 {
		t.Errorf("%d payments for a frozen workspace", n)
	}
}

// Ping says no to an order, for good. That one is not open, however long it is ago.
func TestARefusedOrderTakesNoPlace(t *testing.T) {
	m := open(t)
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"refused"}}`)
		return true
	})
	id := uuid.New()
	for range 5 {
		id = uuid.New()
		_, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner)
		if err == nil || strings.Contains(err.Error(), "too many") {
			t.Fatalf("Ping refused it, and the buyer hears %v", err)
		}
	}
	if list, err := m.ledger.TopUps(t.Context(), m.ws); err != nil || len(list) != 0 {
		t.Errorf("the buyer sees %d orders that nobody can pay (%v)", len(list), err)
	}

	// Ping takes them now. The very same order goes again, and is one payment and one credit.
	m.gateway.Instead(nil)
	top, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner)
	m.must(err)
	twice, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner)
	m.must(err)
	if n := len(m.gateway.IDs()); n != 1 || twice.PaymentID != top.PaymentID {
		t.Errorf("%d payments for one order: %s and %s", n, top.PaymentID, twice.PaymentID)
	}
	m.must(m.send(m.gateway.Pay(top.PaymentID)))
	m.credit(unit)
}

// Thousands of small transfers reach one payment. Whoever pays its price gets his credit, and
// the operators see the money of the others.
func TestThousandsOfSmallTransfers(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.gateway.Change(pay, func(p *pingtest.Payment) {
		for i := range 5000 {
			p.Unmatched = append(p.Unmatched, wire.Unmatched{
				Money: wire.Money{ID: fmt.Sprint("unm_", i), ReceivedAt: new(time.Now()), ExternalReference: fmt.Sprint("tx_", i), Simulated: new(false), PayerCheck: new("clear")},
				Token: "GRID", TokenDecimals: new(9), TokenAmount: "10000000",
			})
		}
	})
	for range 3 {
		m.must(m.send(m.gateway.Pay(pay)))
	}
	m.credit(3 * unit)
	list := m.waiting()
	if len(list) != 1 || list[0].Transfers != 5000 || list[0].Amount != "50000000000" {
		t.Errorf("the operators see %d entries, the first is %+v", len(list), list[0])
	}

	other := uuid.New()
	m.must(m.ledger.Grant(t.Context(), uuid.New(), other, ledger.Grid, owner, "x"))
	top, err := m.shop.Buy(t.Context(), uuid.New(), other, 1, owner)
	m.must(err)
	m.must(m.send(m.gateway.PayWrong(top.PaymentID)))
	if !slices.ContainsFunc(m.waiting(), func(a ledger.FromPing) bool { return a.PaymentID == top.PaymentID && a.MaySendBack() }) {
		t.Error("the money of somebody else is not on the page")
	}
}
