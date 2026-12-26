//go:build integration

package ping

import (
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// bought is what top-ups have added, whatever was taken back since.
func (m *market) bought() (sum int64) {
	m.Helper()
	m.must(m.pool.QueryRow(m.Context(), `SELECT coalesce(sum(available), 0)::bigint FROM credit_entry WHERE kind = 'topup'`).Scan(&sum))
	return sum
}

// Several receipts of one transaction, all of them named: each is credit, once.
func TestSeveralReceiptsOfOneTransaction(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	one := func(r *wire.Receipt) { r.ExternalReference = "tx_one" }
	for range 3 {
		e := m.gateway.Pay(pay, one)
		m.must(m.send(e))
		m.must(m.send(e))
	}
	m.credit(3 * unit)
	if n := m.bought(); n != 3*unit {
		t.Errorf("%d was added", n)
	}
}

// Money of a transaction of which something was sent back is never credit by itself.
func TestAReceiptAfterItsMoneyWentBack(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.PayWrong(pay, func(u *wire.Unmatched) { u.TokenAmount = "1000000000" })))
	m.must(m.ledger.CloseFromPing(t.Context(), m.waiting()[0].Number, true, 1, owner, "sent back"))
	outside := m.gateway.Get(pay).Unmatched[0].ExternalReference
	m.must(m.send(m.gateway.Pay(pay, func(r *wire.Receipt) { r.ExternalReference = outside })))
	m.credit(0)
}

// Ping says restricted, and clear after all.
func TestARestrictedPayerIsClearAfterAll(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.Pay(pay, func(r *wire.Receipt) { r.PayerCheck = new("restricted") })))
	m.credit(0)
	m.must(m.send(m.gateway.Checked(pay, "clear")))
	m.credit(unit)
}

// The exact price comes as money that pays for nothing. Nothing is credited and nothing goes
// back by itself. A person sends it back once its payer is clear, with his name and a reason,
// also when nobody can say who has paid.
func TestTheExactPriceThatIsNoReceipt(t *testing.T) {
	for what, payer := range map[string]*string{"from a wallet": new("wallet"), "nobody can say who paid": nil} {
		t.Run(what, func(t *testing.T) {
			m := open(t)
			_, pay := m.buy(1)
			m.must(m.send(m.gateway.PayWrong(pay, func(u *wire.Unmatched) {
				u.TokenAmount, u.PayerAddress, u.PayerCheck = "1000000000", payer, new("unchecked")
			})))
			entry := func() ledger.FromPing {
				t.Helper()
				m.around(m.shop)
				m.credit(0)
				list := m.waiting()
				if len(list) != 1 || list[0].Why != ledger.WrongMoney || list[0].MayBook() {
					t.Fatalf("the operators see %+v", list)
				}
				return list[0]
			}
			sendBack := func(e ledger.FromPing) error {
				return m.ledger.CloseFromPing(t.Context(), e.Number, true, 1, owner, "sent back to the buyer")
			}
			if e := entry(); e.MaySendBack() || sendBack(e) == nil {
				t.Error("it goes back before its payer is clear")
			}
			m.must(m.send(m.gateway.Change(pay, func(p *pingtest.Payment) { p.Unmatched[0].PayerCheck = new("clear") })))
			e := entry()
			if !e.MaySendBack() {
				t.Error("nobody can send it back")
			}
			m.must(sendBack(e))
			var by int
			m.must(m.pool.QueryRow(t.Context(), `SELECT count(*) FROM ping_money WHERE state = 'sent_back' AND done_by = $1 AND done_why = 'sent back to the buyer'`, owner).Scan(&by))
			if n := len(m.waiting()); n != 0 || by != 1 {
				t.Errorf("%d entries wait, and %d went back with a name and a reason", n, by)
			}
			m.around(m.shop)
			m.credit(0)
		})
	}
}

// Pages without a payment name a next one: the list goes on.
func TestPagesWithoutAPayment(t *testing.T) {
	m := open(t)
	m.gateway.Behind = 5 * time.Minute
	_, pay := m.buy(1)
	m.gateway.Pay(pay)
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		q := r.URL.Query()
		next := map[string]string{"": "a", "a": "b"}[q.Get(wire.Cursor)]
		if r.Method != http.MethodGet || r.URL.Path != wire.Payments || next == "" {
			q.Del(wire.Cursor)
			r.URL.RawQuery = q.Encode()
			return false
		}
		_, _ = io.WriteString(w, `{"payments":[],"nextCursor":"`+next+`"}`)
		return true
	})
	m.do(`UPDATE ping_shop SET list_until = now() - interval '25 hours'`)
	m.must(m.compare())
	m.credit(unit)
}

// Ping does not know payments of the last hours. The one line of the runbook brings each of them
// back, also one that had expired: money can still arrive for it.
func TestTheLineForLostPayments(t *testing.T) {
	m := open(t)
	_, expired := m.buy(1)
	m.must(m.send(m.gateway.Expire(expired)))
	_, credited := m.buy(2)
	m.must(m.send(m.gateway.Pay(credited)))
	paid := m.gateway.Get(credited)
	m.gateway.Forget(expired, false)
	m.do(`UPDATE topup SET expires_at = now() - interval '1 hour'`)
	m.do(`UPDATE topup SET again = true, lost_at = NULL, looked_at = NULL WHERE payment_id <> '' AND asked_at > now() - interval '1 day'`)
	m.around(m.shop)
	if ids := m.gateway.IDs(); !slices.Contains(ids, expired) {
		t.Fatal("Ping does not know the one that had expired")
	}
	m.credit(2 * unit)
	if got := m.gateway.Get(credited); len(got.Receipts) != len(paid.Receipts) {
		t.Error("the one that was paid is another now")
	}
	m.must(m.send(m.gateway.Pay(expired)))
	m.credit(3 * unit)
}

// The buyer has approved, and Ping does not know the result yet, long after the time of the
// payment. He is not told that nothing arrived and to order again: he would pay twice.
func TestAPaymentOnItsWayIsNotExpired(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.gateway.Change(pay, func(p *pingtest.Payment) {
		p.Status, p.ExpiresAt = "processing", new(time.Now().UTC().Add(-time.Hour))
	})
	m.do(`UPDATE topup SET expires_at = now() - interval '1 hour', read_at = now() - interval '2 hours'`)
	m.around(m.shop)
	m.around(m.shop)
	m.state("checking")
	m.gateway.Pay(pay) // and no message tells us
	m.do(`UPDATE topup SET looked_at = now() - interval '20 minutes'`)
	m.around(m.shop)
	m.credit(unit)
	m.state("added")
}

// One of two parts of a refund: Ping gives one unit back, that fails, and the second try works.
// Whoever gave a grant after the first alarm has to hear of the second try.
func TestARefundThatFailsAndIsRepeated(t *testing.T) {
	m := open(t)
	_, pay := m.buy(3)
	m.must(m.send(m.gateway.Pay(pay)))
	for i, units := range []int{1, 0, 1} {
		m.must(m.send(m.gateway.Change(pay, func(p *pingtest.Payment) { p.Receipts[0].RefundedQuantity = new(units) })))
		if n := m.alarms("ping_taken_back"); n != i+1 {
			t.Errorf("step %d: %d alarms, want %d", i+1, n, i+1)
		}
	}
}
