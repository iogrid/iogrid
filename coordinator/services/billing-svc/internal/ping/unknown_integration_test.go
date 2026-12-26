//go:build integration

package ping

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// lost says how many top-ups count as not known at Ping.
func (m *market) lost() (n int) {
	m.Helper()
	m.must(m.pool.QueryRow(m.Context(), `SELECT count(*) FROM topup WHERE lost_at IS NOT NULL`).Scan(&n))
	return n
}

// What stands in front of Ping has no way to it, and answers 404 by itself. That says nothing
// about a payment: the message comes again, and nothing counts as lost.
func TestA404ThatIsNotPings(t *testing.T) {
	m := open(t)
	_, credited := m.buy(2)
	m.must(m.send(m.gateway.Pay(credited)))
	_, waits := m.buy(1)
	paid := m.gateway.Pay(waits)
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "404 page not found\n")
		return true
	})
	m.do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes'`)
	for range 2 {
		if err := m.send(paid); err == nil {
			t.Error("a message was taken though nobody could ask Ping")
		}
		m.around(m.shop)
	}
	if n := m.lost(); n != 0 || m.alarms("ping_answer") != 1 || m.alarms("ping_lost_payment") != 0 {
		t.Errorf("%d top-ups are lost, alarms %s", n, m.allAlarmKinds())
	}
	m.gateway.Instead(nil)
	m.must(m.send(paid))
	m.credit(3 * unit)
}

func (m *market) allAlarmKinds() (kinds string) {
	m.Helper()
	m.must(m.pool.QueryRow(m.Context(), `SELECT coalesce(string_agg(kind, ' '), '') FROM alarm`).Scan(&kinds))
	return kinds
}

// The file holds the key of another shop of ours at the same address, one with another wallet or
// one for real money. That one knows none of our payments, and makes a new one when the order
// is repeated there.
func TestTheKeyOfAnotherShop(t *testing.T) {
	for name, change := range map[string]func(*pingtest.Ping){
		"another wallet": func(p *pingtest.Ping) { p.PayTo = pingtest.OtherWallet },
		"real money":     func(p *pingtest.Ping) { p.Live = true },
	} {
		t.Run(name, func(t *testing.T) { otherKey(t, change) })
	}
}

func otherKey(t *testing.T, change func(*pingtest.Ping)) {
	m := open(t)
	other := pingtest.New()
	change(other)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(other.Tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
			other.ServeHTTP(w, r)
			return
		}
		m.gateway.ServeHTTP(w, r)
	}))
	defer srv.Close()
	m.shop.settings.address = srv.URL
	_, pay := m.buy(1)
	paid := m.gateway.Pay(pay)
	write(t, m.shop.settings.dir, "token", other.Tokens...)
	if err := m.send(paid); err == nil {
		t.Error("a message was taken though another shop was asked")
	}
	if n := len(other.IDs()); n != 1 {
		t.Errorf("%d payments at the other shop, want 1", n)
	}
	for _, id := range other.IDs() {
		if got := other.Get(id).Status; got != "canceled" {
			t.Errorf("a payment that nobody ordered is %s at the other shop", got)
		}
	}
	m.do(fromTheRunbook(t, time.Now().Add(-time.Hour).Format(time.RFC3339))) // and the command does no harm then
	if err := m.finish(); err == nil {
		t.Error("the orders were repeated at another shop, and nobody says so")
	}
	if n := m.lost(); n != 0 || m.alarms("ping_answer") != 1 {
		t.Errorf("%d top-ups are lost, alarms %s", n, m.allAlarmKinds())
	}
	write(t, m.shop.settings.dir, "token", m.gateway.Tokens...)
	m.must(m.send(paid))
	m.credit(unit)
}

// Ping does not know a payment, and is busy when the order is repeated. That is no answer yet.
// Then it refuses to make it once more. That is one, and a person hears of it.
func TestBusyWhenTheOrderIsRepeated(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	expired := m.gateway.Expire(pay)
	m.gateway.Forget(pay, false)
	status, orders := http.StatusServiceUnavailable, 0
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost {
			orders++
			w.WriteHeader(status)
		}
		return r.Method == http.MethodPost
	})
	if err := m.send(expired); err == nil {
		t.Error("a message was taken before Ping had answered")
	}
	if n := m.lost(); n != 0 {
		t.Errorf("%d top-ups are lost", n)
	}
	status = http.StatusBadRequest
	for range 3 {
		m.must(m.send(expired)) // to send it again would help nobody
	}
	m.state("help")
	if n := m.lost(); n != 1 || orders != 2 || m.alarms("ping_lost_payment") != 1 || m.alarms("ping_answer") != 1 {
		t.Errorf("%d top-ups are lost after %d orders, alarms %s, want one of each kind and two orders", n, orders, m.allAlarmKinds())
	}
}

// One of our shops is away. The other one is looked after all the same, whichever it is.
func TestAShopThatIsAwayHoldsUpNoOther(t *testing.T) {
	for _, away := range []string{"the old one", "the new one"} {
		t.Run(away, func(t *testing.T) {
			m := open(t)
			old, gateways := m.shop.settings, map[string]*pingtest.Ping{"the old one": m.gateway, "the new one": pingtest.New()}
			_, first := m.buy(1)
			gateways["the new one"].PayTo = pingtest.OtherWallet
			srv := httptest.NewServer(gateways["the new one"])
			defer srv.Close()
			settings := old
			settings.address, settings.wallet = srv.URL, pingtest.OtherWallet
			write(t, old.dir, "token-"+old.wallet, m.gateway.Tokens...)
			write(t, old.dir, "events-"+old.wallet, m.gateway.Secrets...)
			write(t, old.dir, "token", gateways["the new one"].Tokens...)
			write(t, old.dir, "events", gateways["the new one"].Secrets...)
			m.shop = NewShop(settings, m.ledger, slog.New(slog.DiscardHandler))
			_, second := m.buy(1)
			gateways["the old one"].Pay(first)
			gateways["the new one"].Pay(second)
			gateways[away].Instead(func(w http.ResponseWriter, _ *http.Request) bool {
				w.WriteHeader(http.StatusBadGateway)
				return true
			})
			m.do(`UPDATE topup SET expires_at = now() - interval '1 hour', read_at = now() - interval '2 hours'`)
			m.around(m.shop)
			m.credit(unit)
		})
	}
}

// A person has closed money that paid for nothing, and may have given something for it. Then the
// same transaction comes as a receipt: a person decides again.
func TestAReceiptOfMoneyThatWasClosed(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.PayWrong(pay, func(u *wire.Unmatched) { u.TokenAmount = "1000000000" })))
	list := m.waiting()
	m.must(m.ledger.CloseFromPing(t.Context(), list[0].Number, false, 1, owner, "given as a grant"))
	outside := m.gateway.Get(pay).Unmatched[0].ExternalReference
	m.gateway.Change(pay, func(p *pingtest.Payment) { p.Unmatched = p.Unmatched[:0] })
	m.must(m.send(m.gateway.Pay(pay, func(r *wire.Receipt) { r.ExternalReference = outside })))
	m.credit(0)
	if list := m.waiting(); len(list) != 1 || list[0].Why != ledger.SameTransaction || !list[0].Receipt {
		t.Errorf("the operators see %+v", list)
	}
}

// A transaction that is credit comes as money that pays for nothing, under another number and
// with the exact price. The credit stays, nothing goes back for it, and when it comes as the
// receipt again, that is no news.
func TestCreditThatPaysForNothingLater(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.Pay(pay)))
	receipts := m.gateway.Get(pay).Receipts
	m.gateway.Change(pay, func(p *pingtest.Payment) { p.Receipts = []wire.Receipt{} })
	m.must(m.send(m.gateway.PayWrong(pay, func(u *wire.Unmatched) {
		u.TokenAmount, u.ExternalReference = "1000000000", receipts[0].ExternalReference
	})))
	m.credit(unit)
	list := m.waiting()
	if len(list) != 1 || list[0].Why != ledger.SameTransaction || list[0].Receipt {
		t.Fatalf("the operators see %+v", list)
	}
	if err := m.ledger.CloseFromPing(t.Context(), list[0].Number, true, 1, owner, "sent back"); err == nil {
		t.Error("money goes back that is credit")
	}
	m.must(m.ledger.CloseFromPing(t.Context(), list[0].Number, false, 1, owner, "it is credit"))
	m.state("added")
	m.must(m.send(m.gateway.Change(pay, func(p *pingtest.Payment) { p.Receipts, p.Unmatched = receipts, p.Unmatched[:0] })))
	m.credit(unit)
	if n := len(m.waiting()); n != 0 {
		t.Errorf("%d entries wait", n)
	}
}

// Somebody has sent so much to one payment that nobody can read it, and an operator hears of it.
func TestAPaymentThatIsTooLongIsHeardOf(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	paid := m.gateway.Pay(pay)
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		_, _ = w.Write(make([]byte, longestAnswer+1))
		return true
	})
	if err := m.send(paid); err == nil || m.alarms("ping_answer") != 1 {
		t.Errorf("%v, alarms %q", err, m.allAlarmKinds())
	}
}

// A receipt waits with a wrong amount, and then Ping says that it is the right one. What we wrote
// down and what Ping says are two amounts now, so it is no credit, and a person asks Ping.
func TestAnAmountThatChangesWhileItWaits(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.Pay(pay, func(r *wire.Receipt) { r.Quantity, r.PaidMinor = 2, 2*r.UnitMinor })))
	m.must(m.send(m.gateway.Change(pay, func(p *pingtest.Payment) {
		r := &p.Receipts[0]
		r.Quantity, r.PaidMinor = 1, r.UnitMinor
	})))
	m.credit(0)
	if list := m.waiting(); len(list) != 1 || list[0].Why != ledger.Changed || list[0].MayBook() {
		t.Errorf("the operators see %+v", list)
	}
}

// The secret of the messages is there, and no shop yet. A good message is not taken.
func TestAMessageBeforeThereIsAShop(t *testing.T) {
	m := open(t)
	m.shop.settings.address = ""
	err := m.send(pingtest.Event{Payment: pingtest.Payment{Payment: wire.Payment{ID: "pay_test_1"}}})
	var no *ledger.Refusal
	if !errors.As(err, &no) || no.Code != NotConnected {
		t.Errorf("the message: %v", err)
	}
	if n := len(m.gateway.Calls()); n != 0 {
		t.Errorf("%d calls to Ping", n)
	}
}

// The alarm about money that has to go back tells nobody to send it while its payer is still
// checked, and there is a second one when it can go.
func TestTheAlarmWaitsForTheCheckOfThePayer(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	newest := func() (text string) {
		t.Helper()
		m.must(m.pool.QueryRow(t.Context(), `SELECT text FROM alarm WHERE kind = 'ping_money' ORDER BY created_at DESC LIMIT 1`).Scan(&text))
		return text
	}
	m.must(m.send(m.gateway.PayWrong(pay, func(u *wire.Unmatched) { u.TokenAmount, u.PayerCheck = "1000000000", new("unchecked") })))
	if text := newest(); m.alarms("ping_money") != 1 || !strings.Contains(text, "send nothing back yet") {
		t.Errorf("%d alarms, while the payer is checked: %s", m.alarms("ping_money"), text)
	}
	for range 2 {
		m.must(m.send(m.gateway.Checked(pay, "clear")))
	}
	if text := newest(); m.alarms("ping_money") != 2 || strings.Contains(text, "send nothing back yet") {
		t.Errorf("%d alarms, and he is clear: %s", m.alarms("ping_money"), text)
	}
}

// Ping's newest answer names a receipt no more, and an older copy that still has it comes after
// that. A new receipt of the same transaction, here in another payment, waits all the same.
func TestAnOlderCopyDoesNotNameItAgain(t *testing.T) {
	m := open(t)
	_, one := m.buy(1)
	_, two := m.buy(1)
	paid := m.gateway.Pay(one)
	m.must(m.send(paid))
	older, err := json.Marshal(paid.Payment)
	m.must(err)
	m.must(m.send(m.gateway.Change(one, func(p *pingtest.Payment) { p.Receipts = p.Receipts[:0] })))
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		_, _ = w.Write(older)
		return true
	})
	m.must(m.send(paid))
	m.gateway.Instead(nil)
	m.must(m.send(m.gateway.Pay(two, func(r *wire.Receipt) { r.ExternalReference = paid.Payment.Receipts[0].ExternalReference })))
	m.credit(unit)
	if list := m.waiting(); len(list) != 1 || list[0].Why != ledger.SameTransaction {
		t.Errorf("the operators see %+v", list)
	}
}

// Ping names a receipt of a transaction that is credit, and no longer the one that it was
// credit for. That can be one amount of money under two numbers: a person looks, unless the
// first one comes back beside it. Then each is money of its own.
func TestAReceiptUnderAnotherNumber(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.Pay(pay)))
	first := m.gateway.Get(pay).Receipts[0]
	second := first
	second.ID, second.Kind = "rcp_second", "double"
	for _, c := range []struct {
		named []wire.Receipt
		units int64
		waits int
	}{{[]wire.Receipt{second}, 1, 1}, {[]wire.Receipt{second}, 1, 1}, {[]wire.Receipt{second, first}, 2, 0}, {[]wire.Receipt{first}, 2, 0}} {
		m.must(m.send(m.gateway.Change(pay, func(p *pingtest.Payment) { p.Receipts = c.named })))
		m.credit(c.units * unit)
		if list := m.waiting(); len(list) != c.waits || c.waits > 0 && list[0].Why != ledger.SameTransaction {
			t.Errorf("the operators see %+v", list)
		}
	}
}
