//go:build integration

// Buying credit from end to end but for the browser: a stand-in for Ping, the routes' shop, and
// a real PostgreSQL.
//
// DATABASE_URL must name a throwaway database: every test drops what is in it.
package ping

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // the driver of db.MigrateUpFS

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

const (
	owner = "11111111-1111-4111-8111-111111111111"
	unit  = ledger.Grid
)

type market struct {
	*testing.T
	gateway *pingtest.Ping
	shop    *Shop
	ledger  *ledger.Ledger
	pool    *pgxpool.Pool
	ws      uuid.UUID
	logged  *syncWriter
}

// open returns a shop on an empty database, with a workspace that was given 1 GRID.
func open(t *testing.T) *market {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	gateway, settings := connected(t)
	m := &market{T: t, gateway: gateway, pool: pool, ws: uuid.New(), logged: &syncWriter{}}
	m.ledger = ledger.New(pool, ledger.Limits{GrantMax: 1000 * ledger.Grid, GrantsPerDay: 1000 * ledger.Grid, BookedPerDay: 1000 * ledger.Grid})
	m.shop = NewShop(settings, m.ledger, slog.New(slog.NewTextHandler(m.logged, nil)))
	m.shop.caller.apart = 0 // but in the tests about that
	if err := m.ledger.Grant(t.Context(), uuid.New(), m.ws, ledger.Grid, owner, "a gift"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, secret := range append(slices.Clone(gateway.Tokens), gateway.Secrets...) {
			if strings.Contains(m.logged.String(), strings.TrimPrefix(secret, "whsec_")) {
				t.Error("the log holds a secret")
			}
		}
	})
	return m
}

func (m *market) do(sql string, args ...any) {
	m.Helper()
	if _, err := m.pool.Exec(context.Background(), sql, args...); err != nil {
		m.Fatal(err)
	}
}

// client talks to the shop that the settings name.
func (m *market) client() *client {
	m.Helper()
	shop, err := m.ledger.ShopAt(context.Background(), m.shop.settings.address, m.shop.settings.wallet)
	m.must(err)
	return m.shop.at(shop)
}

func (m *market) finish() error  { return m.shop.finish(context.Background(), m.client()) }
func (m *market) compare() error { return m.shop.compare(context.Background(), m.client()) }

// waiting is the first page of the operator's list.
func (m *market) waiting() []ledger.FromPing {
	m.Helper()
	list, _, _, err := m.ledger.WaitingFromPing(context.Background(), "")
	m.must(err)
	return list
}

func (m *market) buy(units int) (ledger.TopUp, string) {
	m.Helper()
	top, err := m.shop.Buy(m.Context(), uuid.New(), m.ws, units, owner)
	if err != nil {
		m.Fatal(err)
	}
	if top.PayAt == "" || top.State() != "waiting" {
		m.Fatalf("the new top-up: %+v", top)
	}
	return top, top.PaymentID
}

// send delivers a message as Ping does.
func (m *market) send(e pingtest.Event) error {
	header, body := m.gateway.Message(e)
	return m.shop.Event(context.Background(), header, body)
}

func (m *market) must(err error) {
	m.Helper()
	if err != nil {
		m.Fatal(err)
	}
}

// credit checks what the workspace has bought so far.
func (m *market) credit(want int64) {
	m.Helper()
	var available, entries int64
	m.must(m.pool.QueryRow(context.Background(), `
		SELECT available, (SELECT sum(available) FROM credit_entry e WHERE e.workspace_id = a.workspace_id)::bigint
		  FROM credit_account a WHERE workspace_id = $1`, m.ws).Scan(&available, &entries))
	if available != entries || available != ledger.Grid+want {
		m.Errorf("the workspace has %d, its entries say %d, want %d", available, entries, ledger.Grid+want)
	}
}

func (m *market) alarms(kind string) int {
	m.Helper()
	var n int
	m.must(m.pool.QueryRow(context.Background(), `SELECT count(*) FROM alarm WHERE kind = $1`, kind).Scan(&n))
	return n
}

func (m *market) state(want string) {
	m.Helper()
	list, err := m.ledger.TopUps(context.Background(), m.ws)
	if err != nil || len(list) == 0 || list[0].State() != want {
		m.Errorf("the newest top-up: %+v, %v, want %q", list, err, want)
	}
}

func TestBuyAndPay(t *testing.T) {
	m := open(t)
	top, pay := m.buy(3)
	if key := m.gateway.Asked(pay).MerchantReference; key != top.Reference() {
		t.Errorf("the payment is for %q", key)
	}
	paid := m.gateway.Pay(pay)
	m.credit(0) // money at Ping is nothing here until we have read it
	m.must(m.send(paid))
	m.credit(3 * unit)
	m.state("added")

	// A thousand times the same message, many at once.
	header, body := m.gateway.Message(paid)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 50 {
				if err := m.shop.Event(context.Background(), header, body); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	m.credit(3 * unit)

	// Late and double money is money, once each, whatever the order of the messages.
	_, pay = m.buy(1)
	expired := m.gateway.Expire(pay)
	late := m.gateway.Pay(pay)
	double := m.gateway.Pay(pay)
	for _, e := range []pingtest.Event{double, late, expired, late, double} {
		m.must(m.send(e))
	}
	m.credit(5 * unit)
	if n := m.alarms("ping_money"); n != 0 {
		t.Errorf("%d alarms about good money", n)
	}

	// Nobody pays.
	_, pay = m.buy(1)
	m.must(m.send(m.gateway.Expire(pay)))
	m.state("expired")
	m.credit(5 * unit)
}

// A try to pay fails, and the buyer pays afterwards: one payment, one credit, and in between
// nobody calls it finished. He comes back to our page each time, and no message tells us more
// than his page finds out by asking.
func TestAPaymentFailsAndIsPaidAfterwards(t *testing.T) {
	m := open(t)
	top, pay := m.buy(10)
	back := func() {
		m.do(`UPDATE topup SET looked_at = NULL`)
		m.shop.Returned(t.Context(), m.ws, top.ID)
	}
	for range 3 {
		m.gateway.Change(pay, func(p *pingtest.Payment) { p.Status = "processing" })
		back()
		m.state("checking")
		m.gateway.Fail(pay)
		back()
		m.state("waiting")
	}
	m.credit(0)

	// The buyer presses "Buy" once more: that is the same order, with the same address to pay at.
	again, err := m.shop.Buy(t.Context(), top.ID, m.ws, 10, owner)
	if err != nil || again.PaymentID != pay || again.PayAt != top.PayAt {
		t.Errorf("the same order again: %+v, %v", again, err)
	}

	paid := m.gateway.Pay(pay)
	back()
	m.state("added")
	m.credit(10 * unit)
	for range 3 {
		m.must(m.send(paid))
		back()
	}
	m.credit(10 * unit)
	if n := len(m.gateway.IDs()); n != 1 {
		t.Errorf("%d payments, want one", n)
	}
}

// A buyer who is back makes us ask about his own payment, now and then, while it can change.
func TestABuyerIsBack(t *testing.T) {
	m := open(t)
	top, pay := m.buy(10)
	asked := func(workspace, id uuid.UUID) int {
		before := len(m.gateway.Calls())
		m.shop.Returned(t.Context(), workspace, id)
		return len(m.gateway.Calls()) - before
	}
	for name, c := range map[string]struct{ workspace, id uuid.UUID }{
		"another workspace": {uuid.New(), top.ID}, "an order that nobody made": {m.ws, uuid.New()}, "nothing": {},
	} {
		if n := asked(c.workspace, c.id); n != 0 {
			t.Errorf("%s: Ping was asked %d times", name, n)
		}
	}
	if a, b := asked(m.ws, top.ID), asked(m.ws, top.ID); a != 1 || b != 0 {
		t.Errorf("Ping was asked %d times and at once %d times more, want 1 and 0", a, b)
	}
	m.do(`UPDATE topup SET looked_at = now() - interval '5 seconds'`)
	if n := asked(m.ws, top.ID); n != 1 {
		t.Errorf("five seconds later Ping was asked %d times, want 1", n)
	}

	// Ping has no answer: the page shows what we knew.
	m.gateway.Pay(pay)
	m.do(`UPDATE topup SET looked_at = NULL`)
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	m.shop.Returned(t.Context(), m.ws, top.ID)
	m.gateway.Instead(nil)
	m.state("waiting")
	m.credit(0)
	m.do(`UPDATE topup SET looked_at = NULL`)
	m.shop.Returned(t.Context(), m.ws, top.ID)
	m.state("added")
	m.credit(10 * unit)
	m.do(`UPDATE topup SET looked_at = NULL`)
	if n := asked(m.ws, top.ID); n != 0 {
		t.Errorf("a paid one: Ping was asked %d times", n)
	}
}

// A buyer gives up an order: nobody can pay it any more by mistake, and money that comes in all
// the same is his.
func TestABuyerGivesUp(t *testing.T) {
	m := open(t)
	cancel := func(workspace, id uuid.UUID, want bool) {
		t.Helper()
		if got, err := m.shop.Cancel(t.Context(), workspace, id); got != want || err != nil {
			t.Errorf("canceled: %v, %v, want %v", got, err, want)
		}
	}
	top, pay := m.buy(10)
	cancel(uuid.New(), top.ID, false)
	cancel(m.ws, uuid.New(), false)
	if m.gateway.Get(pay).Status != "open" {
		t.Error("somebody else has given up the order")
	}

	// Ping is away: the order stays what it is, and he can try again.
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	if got, err := m.shop.Cancel(t.Context(), m.ws, top.ID); got || err == nil {
		t.Errorf("without Ping: %v, %v", got, err)
	}
	m.gateway.Instead(nil)
	m.state("waiting")

	cancel(m.ws, top.ID, true)
	cancel(m.ws, top.ID, true) // the button pressed twice
	if m.gateway.Get(pay).Status != "canceled" {
		t.Error("the order is still open at Ping")
	}
	m.state("given_up")
	m.credit(0)
	m.must(m.send(m.gateway.Pay(pay)))
	m.state("added")
	m.credit(10 * unit)
	cancel(m.ws, top.ID, false)

	// Somebody is just paying: the order goes on.
	top, pay = m.buy(20)
	m.gateway.Change(pay, func(p *pingtest.Payment) { p.Status = "processing" })
	cancel(m.ws, top.ID, false)
	m.state("checking")
	top, pay = m.buy(30)
	m.gateway.Pay(pay)
	cancel(m.ws, top.ID, false)
	m.state("added")
	m.credit(40 * unit)
	if n := m.alarms("ping_answer"); n != 0 {
		t.Errorf("%d alarms about orders that went well", n)
	}
}

// What stands in a message is no money. Only what Ping says when we ask counts.
func TestAMessageAloneIsNoCredit(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	said := m.gateway.Pay(pay)
	m.gateway.Change(pay, func(p *pingtest.Payment) { p.Receipts, p.Status = []wire.Receipt{}, "open" })
	m.must(m.send(said))
	m.credit(0)
	m.state("waiting")

	paid := m.gateway.Pay(pay)
	header, body := m.gateway.Message(paid)
	calls := len(m.gateway.Calls())
	for name, h := range map[string]func() (http.Header, []byte){
		"one byte is changed": func() (http.Header, []byte) {
			b := []byte(strings.Replace(string(body), `"quantity":1`, `"quantity":2`, 1))
			return header, b
		},
		"an old message":      func() (http.Header, []byte) { return m.gateway.Sign(body, time.Now().Add(-6*time.Minute)), body },
		"somebody else's":     func() (http.Header, []byte) { return pingtest.New().Sign(body, time.Now()), body },
		"somebody else's too": func() (http.Header, []byte) { return pingtest.New().Sign(body, time.Now()), body },
		"without signatures":  func() (http.Header, []byte) { return http.Header{}, body },
	} {
		h, b := h()
		if err := m.shop.Event(t.Context(), h, b); !errors.Is(err, ErrNotFromPing) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if asked := m.gateway.Calls()[calls:]; len(asked) != 1 || asked[0] != "GET "+wire.EventKeys { // it could have a new key
		t.Errorf("messages that are not from Ping made us call Ping: %q, want one question for its keys", asked)
	}
	m.credit(0)

	// A kind of message that is not there today.
	for _, text := range []string{`{"type":"shop.closed"}`, `[]`, `{"type":"x","payment":{"id":"../../v1/payments"}}`} {
		if err := m.shop.Event(t.Context(), m.gateway.Sign([]byte(text), time.Now()), []byte(text)); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	news := []byte(`{"type":"sparkles","news":{"a":[1]},"payment":{"id":"` + pay + `","news":true}}`)
	m.must(m.shop.Event(t.Context(), m.gateway.Sign(news, time.Now()), news))
	m.credit(unit) // whatever it is called, we looked, and it is paid
}

func TestAPaymentOfAnotherMerchant(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	other := m.gateway.Pay(pay)
	other.Payment.ID = "pay_test_of_somebody_else"
	for range 3 {
		m.must(m.send(other))
	}
	m.credit(0)
	if n := m.alarms("ping_unknown_payment"); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}

	// One that Ping shows us, and that we never asked for: the top-up was lost in a restore.
	if _, err := m.pool.Exec(t.Context(), `DELETE FROM topup`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		m.must(m.send(m.gateway.Change(pay, func(*pingtest.Payment) {})))
	}
	m.credit(0)
	list := m.waiting()
	if len(list) != 1 || list[0].Why != ledger.UnknownTopUp || !list[0].MayBook() || m.alarms("ping_money") != 1 {
		t.Fatalf("waiting: %+v", list)
	}
	if ws, _, ok := ledger.ParseReference(list[0].Reference); !ok || ws != m.ws {
		t.Errorf("the reference names %s", ws)
	}
	m.must(m.ledger.BookFromPing(t.Context(), list[0].Number, m.ws, owner, "lost in the restore"))
	m.credit(unit)
	m.must(m.send(m.gateway.Change(pay, func(*pingtest.Payment) {})))
	m.credit(unit)
}

func TestThePayerIsChecked(t *testing.T) {
	m := open(t)
	unchecked := func(r *wire.Receipt) { r.PayerCheck = new("unchecked") }
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.Pay(pay, unchecked)))
	m.credit(0)
	m.state("checking")
	for range 2 {
		m.must(m.send(m.gateway.Checked(pay, "clear")))
	}
	m.credit(unit)

	_, pay = m.buy(1)
	m.must(m.send(m.gateway.Pay(pay, unchecked)))
	m.must(m.send(m.gateway.Checked(pay, "restricted")))
	m.credit(unit)
	m.state("help")
	if n := m.alarms("ping_money"); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}

	// Ping says clear after all.
	m.must(m.send(m.gateway.Checked(pay, "clear")))
	m.credit(2 * unit)
	m.state("added")
}

func TestMoneyThatPingSaysIsWrong(t *testing.T) {
	m := open(t)
	for name, pay := range map[string]func(id string) pingtest.Event{
		"played": func(id string) pingtest.Event { return m.gateway.Pay(id, pingtest.Played) },
		"another amount": func(id string) pingtest.Event {
			return m.gateway.PayWrong(id, func(u *wire.Unmatched) { u.TokenAmount = "2000000001" })
		},
		"not enough": func(id string) pingtest.Event { return m.gateway.PayWrong(id) },
		"another token": func(id string) pingtest.Event {
			return m.gateway.PayWrong(id, func(u *wire.Unmatched) { u.Token, u.TokenDecimals = "XYZ", new(6) })
		},
		"fewer units": func(id string) pingtest.Event {
			return m.gateway.Pay(id, func(r *wire.Receipt) { r.Quantity, r.PaidMinor = 1, r.UnitMinor })
		},
		"another price": func(id string) pingtest.Event {
			return m.gateway.Pay(id, func(r *wire.Receipt) { r.UnitMinor, r.PaidMinor = 1, 2 })
		},
		"given back": func(id string) pingtest.Event {
			return m.gateway.Pay(id, func(r *wire.Receipt) { r.RefundedQuantity = new(1) })
		},
	} {
		m.do(`DELETE FROM alarm`)
		_, id := m.buy(2)
		for range 2 {
			m.must(m.send(pay(id)))
		}
		if n, small := m.alarms("ping_money"), m.alarms("ping_small"); n+small < 1 || (small > 0) != (name == "not enough" || name == "another token") {
			t.Errorf("%s: %d alarms about money, %d about less than the price", name, n, small)
		}
		m.state("help")
		m.must(m.expireAll()) // only so many may be open at once
	}
	m.credit(0)
}

func (m *market) expireAll() error {
	_, err := m.pool.Exec(context.Background(), `UPDATE topup SET expires_at = now() - interval '1 minute', status = 'expired'`)
	return err
}

// A payment that names no wallet at all is paid in another way. That is Ping's affair.
func TestAPaymentWithoutAWallet(t *testing.T) {
	m := open(t)
	m.gateway.PayTo = ""
	top, pay := m.buy(2)
	if !topUpIsPayable(top) {
		t.Errorf("nobody can pay it: %+v", top)
	}
	m.must(m.send(m.gateway.Pay(pay, pingtest.NoWallet)))
	m.credit(2 * unit)
	m.state("added")
	if n := m.alarms("ping_other_wallet") + m.alarms("ping_money"); n != 0 {
		t.Errorf("%d alarms, want none", n)
	}
}

// Ping names a wallet that is not ours. Nobody can pay that, and it is cancelled.
func TestAnotherWalletIsNeverPaid(t *testing.T) {
	m := open(t)
	m.gateway.PayTo = pingtest.OtherWallet
	id := uuid.New()
	for range 2 {
		top, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner)
		var no *ledger.Refusal
		if errors.As(err, &no) && no.Code != ledger.NotPossible || err == nil && (top.State() != "help" || topUpIsPayable(top)) {
			t.Errorf("the buyer got %+v, %v", top, err)
		}
	}
	pay := m.gateway.IDs()[0]
	if got := m.gateway.Get(pay).Status; got != "canceled" || !slices.Contains(m.gateway.Calls(), "POST /v1/payments/"+pay+"/cancel") {
		t.Errorf("the payment is %q, want canceled", got)
	}
	m.state("help")
	if n := m.alarms("ping_other_wallet"); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}
	// Somebody paid it all the same.
	m.must(m.send(m.gateway.Pay(pay)))
	m.credit(0)

	// The cancel gets no answer the first time: it is repeated later.
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
		return false
	})
	if _, err := m.shop.Buy(t.Context(), uuid.New(), m.ws, 1, owner); err == nil {
		t.Error("a payment to another wallet was sold")
	}
	m.gateway.Instead(nil)
	pay = m.gateway.IDs()[1]
	m.must(m.finish())
	if got := m.gateway.Get(pay).Status; got != "canceled" {
		t.Errorf("the payment is %q after the second look, want canceled", got)
	}
}

func topUpIsPayable(t ledger.TopUp) bool { return t.State() == "waiting" && t.PayAt != "" }

// Ping made the payment, and its answer never arrived.
func TestACreateWithoutAnAnswerIsRepeated(t *testing.T) {
	m := open(t)
	m.shop.caller.http.Timeout = 200 * time.Millisecond
	id := uuid.New()
	var lost atomic.Bool
	lose := func(r *http.Request) bool {
		if r.Method == http.MethodPost && lost.CompareAndSwap(false, true) {
			// Everything happens as always, but the answer goes nowhere.
			go m.gateway.ServeHTTP(&nowhere{}, r.Clone(context.Background()))
			time.Sleep(400 * time.Millisecond)
			return true
		}
		return false
	}
	// The body of a request is gone once its handler returns, so read it first.
	m.gateway.Instead(func(_ http.ResponseWriter, r *http.Request) bool {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		return lose(r)
	})
	var no *ledger.Refusal
	if _, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner); err == nil || errors.As(err, &no) {
		t.Fatalf("a call without an answer: %v", err)
	}
	top, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner)
	if err != nil || !topUpIsPayable(top) {
		t.Fatalf("the same call again: %+v, %v", top, err)
	}
	if ids := m.gateway.IDs(); len(ids) != 1 || ids[0] != top.PaymentID {
		t.Errorf("Ping has the payments %q, we have %q", ids, top.PaymentID)
	}
	if n := m.alarms("ping_answer"); n != 0 {
		t.Errorf("%d alarms about a lost connection", n)
	}
	m.must(m.send(m.gateway.Pay(top.PaymentID)))
	m.credit(unit)
}

type nowhere struct{}

func (*nowhere) Header() http.Header         { return http.Header{} }
func (*nowhere) Write(b []byte) (int, error) { return len(b), nil }
func (*nowhere) WriteHeader(int)             {}

func TestPingSaysNo(t *testing.T) {
	m := open(t)
	for _, c := range []struct {
		status int
		code   string
		final  bool
	}{
		{400, "not_for_you", true}, {401, "who_are_you", true}, {307, "", true}, {409, "not_again", true}, {422, "", true},
		{409, "request_in_progress", false}, {429, "not_now", false}, {500, "it_broke", false}, {503, "", false},
	} {
		m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, `{"error":{"code":"`+c.code+`","message":"Your wallet\nis asleep, because of `+c.code+`."}}`)
			return true
		})
		before := m.alarms("ping_answer")
		id := uuid.New()
		for range 2 {
			m.do(`UPDATE ping_shop SET next_order = now()`) // the time that Ping told us to wait is over
			_, err := m.shop.Buy(t.Context(), id, m.ws, 1, owner)
			var no *ledger.Refusal
			if final := errors.As(err, &no); err == nil || final != c.final || !final && RetryAfter(err) != 30 {
				t.Errorf("%d %s: %v, final %v, want %v", c.status, c.code, err, final, c.final)
			}
		}
		if n := m.alarms("ping_answer") - before; n != map[bool]int{true: 1, false: 0}[c.final] {
			t.Errorf("%d %s: %d alarms", c.status, c.code, n)
		}
		// Nobody asks again by himself: only the two presses reached Ping. The alarm has its words.
		calls := len(m.gateway.Calls())
		m.must(m.finish())
		if len(m.gateway.Calls()) != calls {
			t.Errorf("%d %s: the order was repeated", c.status, c.code)
		}
		if c.final {
			var text string
			m.must(m.pool.QueryRow(t.Context(), `SELECT text FROM alarm WHERE kind = 'ping_answer' ORDER BY id DESC LIMIT 1`).Scan(&text))
			if !strings.Contains(text, "nobody can buy tokens") || !strings.Contains(text, `"Your wallet is asleep, because of `+c.code+`."`) {
				t.Errorf("%d %s: the alarm says %s", c.status, c.code, text)
			}
		}
		if _, err := m.pool.Exec(t.Context(), `DELETE FROM topup`); err != nil {
			t.Fatal(err)
		}
	}
	m.credit(0)

	// It answers with the payment of somebody else.
	m.gateway.Instead(nil)
	m.do(`UPDATE ping_shop SET next_order = now()`)
	_, pay := m.buy(1)
	other, _ := json.Marshal(m.gateway.Get(pay))
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(other)
		return true
	})
	var no *ledger.Refusal
	if top, err := m.shop.Buy(t.Context(), uuid.New(), m.ws, 1, owner); !errors.As(err, &no) || no.Code != ledger.NotPossible {
		t.Errorf("the buyer was sent to another payment: %+v, %v", top, err)
	}
}

// While Ping or our database is away a message is not taken. Whoever sends it is told so.
func TestSomethingIsAway(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	paid := m.gateway.Pay(pay)
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	if err := m.send(paid); err == nil || errors.Is(err, ErrNotFromPing) {
		t.Errorf("Ping is away: %v", err)
	}
	m.gateway.Instead(nil)
	nobody, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	defer nobody.Close()
	header, body := m.gateway.Message(paid)
	away := NewShop(m.shop.settings, ledger.New(nobody, ledger.Limits{}), slog.New(slog.DiscardHandler))
	if err := away.Event(t.Context(), header, body); err == nil || errors.Is(err, ErrNotFromPing) {
		t.Errorf("the database is away: %v", err)
	}
	m.credit(0)
	m.must(m.send(paid))
	m.credit(unit)

	// Ping does not know the payment any more. The same order brings it back.
	_, pay = m.buy(2)
	expired := m.gateway.Expire(pay)
	m.gateway.Forget(pay, false)
	m.must(m.send(expired))
	if got := m.gateway.Get(pay); got.Status != "open" || got.Quantity != 2 {
		t.Errorf("the payment after the same order: %+v", got)
	}
	m.must(m.send(m.gateway.Pay(pay)))
	m.credit(3 * unit)
	if n := m.alarms("ping_lost_payment"); n != 0 {
		t.Errorf("%d alarms about a payment that is there again", n)
	}

	// It does not know the order either, so there is a second payment. Whoever paid the first
	// one waits, and a person hears of both.
	_, pay = m.buy(1)
	expired = m.gateway.Expire(pay)
	m.gateway.Forget(pay, true)
	before := len(m.gateway.IDs())
	for range 3 {
		m.must(m.send(expired))
	}
	m.state("help")
	ids := m.gateway.IDs()
	if n := m.alarms("ping_lost_payment"); n != 1 || len(ids) != before+1 {
		t.Fatalf("%d alarms and %d new payments, want one of each", n, len(ids)-before)
	}
	var text string
	m.must(m.pool.QueryRow(t.Context(), `SELECT text FROM alarm WHERE kind = 'ping_lost_payment'`).Scan(&text))
	if !strings.Contains(text, pay) || !strings.Contains(text, ids[len(ids)-1]) {
		t.Errorf("the alarm names not both payments: %s", text)
	}
}

func TestTheDailyComparison(t *testing.T) {
	m := open(t)
	m.gateway.Behind = 3 * time.Hour
	var pays []string
	for range 5 {
		_, pay := m.buy(1)
		pays = append(pays, pay)
		m.must(m.expireAll())
	}
	m.gateway.Behind = time.Hour
	for _, pay := range pays { // and no message ever arrives
		m.gateway.Pay(pay)
	}
	m.gateway.Behind = 0
	_, now := m.buy(1)
	m.gateway.Pay(now) // too young for this list: the next one has it

	m.must(m.compare())
	m.credit(0) // not due yet
	yesterday := func() {
		m.do(`UPDATE ping_shop SET list_until = now() - interval '25 hours', list_claimed = NULL`)
	}
	yesterday()

	// The second page does not come. What was read stays, and the list is read again.
	pages := 0
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Has("cursor") {
			pages++
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
		return false
	})
	if err := m.compare(); err == nil || pages != 1 {
		t.Errorf("half a list was enough: %v, %d pages", err, pages)
	}
	m.credit(2 * unit)
	var from []string
	m.gateway.Instead(func(_ http.ResponseWriter, r *http.Request) bool {
		from = append(from, r.URL.Query().Get("changedFrom"))
		return false
	})
	m.must(m.compare())
	m.credit(2 * unit) // somebody has it for ten minutes
	m.do(`UPDATE ping_shop SET list_claimed = now() - interval '11 minutes'`)
	m.must(m.compare())
	m.credit(5 * unit)
	if at := m.gateway.Get(pays[1]).ChangedAt.Format(time.RFC3339Nano); len(from) == 0 || from[0] != at {
		t.Errorf("it goes on at %q, and the first page ended at %s", from, at)
	}
	m.gateway.Instead(nil)
	calls := len(m.gateway.Calls())
	m.must(m.compare())
	if len(m.gateway.Calls()) != calls {
		t.Error("the list was read twice on one day")
	}

	// One payment that we cannot read hides no other, and keeps the list where it is.
	m.gateway.Behind = 30 * time.Minute
	_, good := m.buy(1)
	m.must(m.expireAll())
	m.gateway.Pay(good)
	m.gateway.Behind = 0
	yesterday()
	broken := true
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if !broken || r.URL.Query().Has("cursor") || r.URL.Path != "/v1/payments" {
			return false
		}
		raw, _ := json.Marshal(m.gateway.Get(good))
		_, _ = io.WriteString(w, `{"payments":[{"id":"pay_test_odd"},`+string(raw)+`],"nextCursor":null}`)
		return true
	})
	if err := m.compare(); err == nil || m.alarms("ping_answer") != 1 {
		t.Errorf("an odd payment: %v, %d alarms", err, m.alarms("ping_answer"))
	}
	m.credit(6 * unit)
	if _, _, due, err := m.ledger.ListDue(t.Context(), 1); due || err != nil {
		t.Errorf("due again at once: %v", err)
	}
	var until time.Time
	m.must(m.pool.QueryRow(t.Context(), `SELECT list_until FROM ping_shop`).Scan(&until))
	if time.Since(until) < 24*time.Hour {
		t.Error("the end of the list moved on past a payment that nobody could read")
	}

	// A list that never ends.
	broken = false
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		_, _ = io.WriteString(w, `{"payments":[],"nextCursor":"again"}`)
		return true
	})
	yesterday()
	if err := m.compare(); err == nil {
		t.Error("a list without an end was read")
	}
}

// Somebody has sent so many transfers to one payment that its list is too long for us. All
// the others are found, and a person hears of the one.
func TestAListThatIsTooLong(t *testing.T) {
	m := open(t)
	m.gateway.Behind = 3 * time.Hour
	var pays []string
	for range 7 {
		_, pay := m.buy(1)
		pays = append(pays, pay)
		m.must(m.expireAll())
	}
	for _, pay := range pays {
		m.gateway.Behind -= 10 * time.Minute
		m.gateway.Pay(pay)
	}
	loud := *m.gateway.Get(pays[3]).ChangedAt
	m.do(`UPDATE ping_shop SET list_until = now() - interval '25 hours'`)
	lists := 0
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		from, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("changedFrom"))
		until, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("changedBefore"))
		if lists++; lists == 1 || loud.Before(from) || !loud.Before(until) {
			return false // the first page has only what came before
		}
		_, _ = w.Write(make([]byte, longestAnswer+1))
		return true
	})
	if err := m.compare(); err == nil {
		t.Error("a list that nobody can read is no mistake")
	}
	m.credit(6 * unit)
	if n := m.alarms("ping_answer"); n != 1 || lists > 200 {
		t.Errorf("%d alarms, want 1, after %d calls", n, lists)
	}
	var until time.Time
	m.must(m.pool.QueryRow(t.Context(), `SELECT list_until FROM ping_shop`).Scan(&until))
	if until.After(loud) {
		t.Error("the list is remembered as read past what nobody could read")
	}
}

// A list goes on until it says that it ends, also after a page that is short or has nothing.
func TestAListWithGaps(t *testing.T) {
	m := open(t)
	m.gateway.Behind, m.gateway.Gaps = 3*time.Hour, true
	for range 5 {
		_, pay := m.buy(1)
		m.gateway.Pay(pay)
		m.must(m.expireAll())
	}
	m.do(`UPDATE ping_shop SET list_until = now() - interval '25 hours'`)
	var ends []time.Time
	m.gateway.Instead(func(_ http.ResponseWriter, r *http.Request) bool {
		end, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("changedBefore"))
		ends = append(ends, end)
		return false
	})
	m.must(m.compare())
	m.credit(5 * unit)
	if len(ends) != 6 {
		t.Fatalf("%d pages were read, want 6", len(ends))
	}
	// It ends where nothing can change any more, and the next one begins right there.
	if young := time.Since(ends[0]); young < 2*time.Minute || young > 3*time.Minute || !ends[5].Equal(ends[0]) {
		t.Errorf("the list ends %s ago, want two minutes", young)
	}
	var until time.Time
	m.must(m.pool.QueryRow(t.Context(), `SELECT list_until FROM ping_shop`).Scan(&until))
	if !until.Equal(ends[0].Truncate(time.Microsecond)) {
		t.Errorf("the next list begins at %s, and this one ended at %s", until, ends[0])
	}
}

// Two replicas get a lot of messages at once, and Ping is called at our pace all the same.
func TestOnePaceForAllReplicas(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	said := m.gateway.Pay(pay)
	other := NewShop(m.shop.settings, m.ledger, slog.New(slog.DiscardHandler))
	const apart = 30 * time.Millisecond
	m.shop.caller.apart, other.caller.apart = apart, apart
	calls := len(m.gateway.Calls())
	start := time.Now()
	var all sync.WaitGroup
	for i := range 20 {
		shop := []*Shop{m.shop, other}[i%2]
		all.Go(func() {
			header, body := m.gateway.Message(said)
			if err := shop.Event(context.Background(), header, body); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if n, took := len(m.gateway.Calls())-calls, time.Since(start); n != 20 || took < 19*apart {
		t.Errorf("%d calls in %s, want 20 in %s at least", n, took, 19*apart)
	}
	m.credit(unit)
	if other := NewShop(m.shop.settings, m.ledger, nil); other.caller.apart != callsApart || callsApart < 50*time.Millisecond {
		t.Errorf("by itself a shop is called every %s", other.caller.apart)
	}
}

// Ping has too many open payments of ours, or gets too many calls.
func TestTooManyForPing(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.must(m.expireAll())
	asked, busy := 0, func(r *http.Request) bool { return r.Method == http.MethodPost }
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if !busy(r) {
			return false
		}
		asked++
		w.Header().Set("Retry-After", "40")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	})
	for range 12 { // more than may be open: none of them is
		if _, err := m.shop.Buy(t.Context(), uuid.New(), m.ws, 1, owner); !tooMany(err) {
			t.Errorf("an order that Ping takes later: %v", err)
		}
	}
	if asked != 1 {
		t.Errorf("Ping got %d orders within the time that it told us to wait, want 1", asked)
	}
	m.must(m.send(m.gateway.Pay(pay))) // it still tells us who has paid
	m.credit(unit)
	m.do(`UPDATE ping_shop SET next_order = now()`)
	m.gateway.Instead(nil)
	var pays []string
	for range 3 {
		_, pay := m.buy(1)
		pays = append(pays, pay)
	}

	// Now it takes no call at all. The first one that hears it is the last.
	m.do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes'`)
	asked, busy = 0, func(*http.Request) bool { return true }
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		asked++
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	})
	if err := m.finish(); !tooMany(err) {
		t.Errorf("Ping takes no call: %v", err)
	}
	if err := m.send(m.gateway.Pay(pays[0])); !tooMany(err) {
		t.Errorf("a message in that time: %v", err)
	}
	if asked != 1 {
		t.Errorf("Ping was called %d times, want once", asked)
	}
	if n := m.alarms("ping_answer"); n != 0 {
		t.Errorf("%d alarms, and there is nothing to do for a person", n)
	}
	m.gateway.Instead(nil)
	m.do(`UPDATE ping_shop SET next_call = now()`)
	m.must(m.send(m.gateway.Change(pays[0], func(*pingtest.Payment) {})))
	m.credit(2 * unit)
}

func TestPaymentsWhoseTimeIsOverAreRead(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.gateway.Expire(pay) // the message is lost
	m.must(m.finish())
	m.state("waiting")
	m.do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes'`)
	m.must(m.finish())
	m.state("expired")
	if n := m.alarms("ping_no_message"); n != 0 {
		t.Errorf("%d alarms about a payment that nobody paid", n)
	}

	// He paid, and no message told us. That is no accident of one minute, but of the connection.
	m.gateway.Behind = 11 * time.Minute
	for range 2 {
		_, pay = m.buy(1)
		m.gateway.Pay(pay)
		m.do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes'`)
		m.must(m.finish())
	}
	m.credit(2 * unit)
	if n := m.alarms("ping_no_message"); n != 1 {
		t.Errorf("%d alarms about messages that do not arrive, want 1 a day", n)
	}
}

// Ping is away, and many payments have to be read. A few calls show that. The others are read
// as soon as it is back, and do not wait five minutes for that.
func TestPingIsAwayInARound(t *testing.T) {
	m := open(t)
	for range 7 {
		m.buy(1)
		m.must(m.expireAll())
	}
	m.do(`UPDATE topup SET status = 'open', read_at = now() - interval '2 minutes'`)
	round := func() int {
		before := len(m.gateway.Calls())
		_ = m.finish()
		return len(m.gateway.Calls()) - before
	}
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	if n := round(); n != 3 {
		t.Errorf("%d calls while Ping is away, want 3", n)
	}
	m.gateway.Instead(nil)
	if n := round(); n != 4 {
		t.Errorf("%d payments were read when it was back, want the 4 others", n)
	}
}

// Thousands of payments can be open at once, and each is read twice within a quarter of an
// hour. A round has room for that, and still ends when there is always one more.
func TestARoundHasRoomForThousandsOfPayments(t *testing.T) {
	m := open(t)
	looked := 0
	next := func(context.Context, int64) (*ledger.TopUp, error) { return &ledger.TopUp{}, nil }
	m.must(m.shop.each(t.Context(), m.shop.at(ledger.Shop{}), next, func(ledger.TopUp) error { looked++; return nil }))
	if looked < 400 || looked > 1000 {
		t.Errorf("a round looks at %d payments, want at least 400 a minute, and an end", looked)
	}
}

// Nobody pays, and Ping goes on saying that the payment is open. We ask twice after its time
// and then no more. Somebody pays after all that, and no message comes: the list has it.
func TestNobodyIsAskedForEver(t *testing.T) {
	m := open(t)
	m.gateway.Behind = 3 * time.Hour
	_, pay := m.buy(1)
	reads := 0
	for range 100 { // four minutes go by between two rounds
		m.do(`UPDATE topup SET expires_at = expires_at - interval '4 minutes', read_at = read_at - interval '4 minutes', looked_at = looked_at - interval '4 minutes'`)
		m.gateway.Change(pay, func(p *pingtest.Payment) { p.ExpiresAt = new(p.ExpiresAt.Add(-4 * time.Minute)) })
		before := len(m.gateway.Calls())
		m.must(m.finish())
		reads += len(m.gateway.Calls()) - before
	}
	if reads != 2 {
		t.Errorf("Ping was asked %d times about a payment that nobody paid, want 2", reads)
	}
	m.state("expired")

	m.gateway.Behind = time.Hour
	m.gateway.Expire(pay)
	m.gateway.Pay(pay)
	m.do(`UPDATE ping_shop SET list_until = now() - interval '25 hours'`)
	m.must(m.compare())
	m.credit(unit)
	m.state("added")
}

// Run is what does both without being asked.
func TestRunLooksAfterEverything(t *testing.T) {
	m := open(t)
	m.gateway.Behind = time.Hour
	_, twice := m.buy(1)
	m.must(m.send(m.gateway.Pay(twice)))
	m.gateway.Pay(twice) // no message comes, and we think that it is finished: only the list has it
	_, over := m.buy(1)
	m.gateway.Expire(over)
	m.do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes'`)
	m.gateway.Behind = 0
	m.do(`UPDATE ping_shop SET list_until = now() - interval '25 hours'`)

	calls := len(m.gateway.Calls())
	var said syncWriter
	m.run(NewShop(Settings{dir: t.TempDir()}, m.ledger, slog.New(slog.NewTextHandler(&said, nil))), func() bool { return strings.Contains(said.String(), "IOGRID_PING_URL") })
	if len(m.gateway.Calls()) != calls || !strings.Contains(said.String(), "not connected to Ping") {
		t.Errorf("without a connection: %d calls, and the log says %q", len(m.gateway.Calls())-calls, said.String())
	}

	open := func() (n int) {
		m.must(m.pool.QueryRow(context.Background(), `SELECT count(*) FROM topup WHERE status = 'open'`).Scan(&n))
		return n
	}
	entries := func() (n int) {
		m.must(m.pool.QueryRow(context.Background(), `SELECT count(*) FROM credit_entry WHERE kind = 'topup'`).Scan(&n))
		return n
	}
	m.run(m.shop, func() bool { return open() == 0 && entries() == 2 })
	m.credit(2 * unit)
	m.state("expired")
}

// syncWriter can be read while somebody writes.
type syncWriter struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func TestWithoutAConnection(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	header, body := m.gateway.Message(m.gateway.Pay(pay))
	calls := len(m.gateway.Calls())
	good := m.shop.settings
	none := t.TempDir()
	for name, c := range map[string]struct {
		Settings
		broken, again bool // the page says so; a message is not taken
	}{
		"no address and no files": {Settings{wallet: good.wallet, website: good.website, dir: none}, false, false},
		"no wallet":               {Settings{address: good.address, website: good.website, dir: good.dir}, false, false},
		"nothing":                 {Settings{dir: none}, false, false},
		"no files":                {Settings{address: good.address, wallet: good.wallet, website: good.website, dir: none}, true, true},
	} {
		shop := NewShop(c.Settings, m.ledger, slog.New(slog.DiscardHandler))
		if sells, broken, err := shop.Offer(t.Context(), m.ws); sells || broken != c.broken || err != nil {
			t.Errorf("%s: sells %v, broken %v, %v", name, sells, broken, err)
		}
		var no *ledger.Refusal
		if _, err := shop.Buy(t.Context(), uuid.New(), m.ws, 1, owner); !errors.As(err, &no) || no.Code != NotConnected {
			t.Errorf("%s: buy: %v", name, err)
		}
		if err := shop.Event(t.Context(), header, body); err == nil || errors.Is(err, ErrNotFromPing) || errors.As(err, &no) == c.again {
			t.Errorf("%s: a message: %v", name, err)
		}
	}
	if len(m.gateway.Calls()) != calls {
		t.Error("Ping was called without a connection")
	}
	// The rest goes on: an operator gives credit.
	m.must(m.ledger.Grant(t.Context(), uuid.New(), m.ws, unit, owner, "x"))
	m.credit(unit)

	stranger := uuid.New()
	broken := NewShop(Settings{address: good.address, wallet: good.wallet, dir: none}, m.ledger, slog.New(slog.DiscardHandler))
	offer := func(to string, ws uuid.UUID, want bool) {
		t.Helper()
		if sells, bad, err := m.shop.Offer(t.Context(), ws); sells != want || bad || err != nil {
			t.Errorf("to %s: sells %v, broken %v, %v", to, sells, bad, err)
		}
		if sells, bad, err := broken.Offer(t.Context(), ws); sells || bad != want || err != nil {
			t.Errorf("without the files, to %s: sells %v, broken %v, %v", to, sells, bad, err)
		}
	}
	offer("a workspace that never had anything", stranger, true)
	offer("one with credit", m.ws, true)
	m.must(m.ledger.Freeze(t.Context(), m.ws, true, owner, "abuse"))
	offer("a frozen one", m.ws, false)
}
