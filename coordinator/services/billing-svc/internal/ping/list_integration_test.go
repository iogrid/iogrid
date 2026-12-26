//go:build integration

package ping

import (
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// The database takes one payment of the daily list not, and the ones behind it. The list is not
// remembered as read past that, so nobody's money is lost when no message ever comes.
func TestTheListWaitsForWhatWasNotStored(t *testing.T) {
	m := open(t)
	m.gateway.Behind, m.gateway.Page = 3*time.Hour, 1
	var pays []string
	for range 3 {
		_, pay := m.buy(10)
		pays = append(pays, pay)
	}
	for _, pay := range pays {
		m.gateway.Pay(pay)
	}
	m.do(`CREATE FUNCTION no() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'not now'; END $$`)
	m.do(`CREATE TRIGGER no BEFORE INSERT ON ping_money FOR EACH ROW WHEN (NEW.payment_id = '` + pays[1] + `') EXECUTE FUNCTION no()`)
	m.do(`UPDATE ping_shop SET list_until = now() - interval '26 hours', list_claimed = NULL`)
	if err := m.compare(); err == nil {
		t.Error("the list was read, and one payment on it was not stored")
	}
	m.credit(10 * unit)
	m.do(`DROP TRIGGER no ON ping_money`)
	m.do(`UPDATE ping_shop SET list_claimed = now() - interval '11 minutes'`)
	m.must(m.compare())
	m.credit(30 * unit)
}

// An answer with one id twice is not what we agreed on: an alarm, and the next payment on the
// list is read all the same.
func TestOneIDTwiceStopsNobodyElse(t *testing.T) {
	m := open(t)
	m.gateway.Behind = 3 * time.Hour
	_, odd := m.buy(10)
	m.gateway.Pay(odd)
	twice := m.gateway.Change(odd, func(p *pingtest.Payment) { p.Receipts = append(p.Receipts, p.Receipts[0]) })
	_, mixed := m.buy(10)
	m.gateway.Pay(mixed)
	id := m.gateway.Get(mixed).Receipts[0].ID
	m.gateway.PayWrong(mixed, func(u *wire.Unmatched) { u.ID = id })
	_, good := m.buy(20)
	m.gateway.Pay(good)
	if err := m.send(twice); err == nil {
		t.Error("the message is done")
	}
	m.do(`UPDATE ping_shop SET list_until = now() - interval '26 hours', list_claimed = NULL`)
	if err := m.compare(); err == nil {
		t.Error("the list is done")
	}
	m.credit(20 * unit)
	if n := m.alarms("ping_answer"); n != 2 {
		t.Errorf("%d alarms, want one for each", n)
	}
}

// Test payments are switched off after one was credit. When it goes back, so does its credit.
func TestATestPaymentGoesBackAfterTheyAreSwitchedOff(t *testing.T) {
	m := open(t)
	m.shop.settings.simulated = true
	_, pay := m.buy(10)
	m.must(m.send(m.gateway.Pay(pay, pingtest.Played)))
	m.credit(10 * unit)
	m.shop.settings.simulated = false
	m.must(m.send(m.gateway.Change(pay, func(p *pingtest.Payment) { p.Receipts[0].RefundedQuantity = new(4) })))
	m.credit(6 * unit)
}
