//go:build integration

package ping

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// withoutSecret takes the secret away on both sides, as for a merchant who made his token himself.
func (m *market) withoutSecret() {
	m.Helper()
	m.must(os.Remove(filepath.Join(m.shop.settings.dir, "events")))
	m.gateway.Secrets = nil
}

// minute is what Run does each minute.
func (m *market) minute(said string) string {
	m.Helper()
	m.shop.hear(m.Context())
	said = m.shop.say(m.Context(), said)
	m.around(m.shop)
	return said
}

// sells checks that tokens can be bought here, or that they cannot and the page says so.
func (m *market) sells(want bool) {
	m.Helper()
	if sells, broken, err := m.shop.Offer(m.Context(), m.ws); sells != want || broken == want || err != nil {
		m.Errorf("sells %v, broken %v, %v, want %v", sells, broken, err, want)
	}
	var no *ledger.Refusal
	if want {
		return
	}
	if _, err := m.shop.Buy(m.Context(), uuid.New(), m.ws, 1, owner); !errors.As(err, &no) || no.Code != NotConnected {
		m.Errorf("an order: %v", err)
	}
	if m.shop.Payable(ledger.TopUp{Shop: m.shop.here()}) {
		m.Error("somebody is sent to pay, and we could not check any message about it")
	}
}

// Nobody ever gave us a secret. The shop asks for the keys, sells and hears.
func TestWithoutASecretFromTheStart(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	m.sells(false)
	said := m.minute("nothing")
	m.sells(true)
	top, pay := m.buy(3)
	if !m.shop.Payable(top) {
		t.Error("nobody can pay what we have just sold")
	}
	m.must(m.send(m.gateway.Pay(pay)))
	m.credit(3 * unit)
	if kinds := m.allAlarmKinds(); said != "" || kinds != "" {
		t.Errorf("wrong is %q, and there are the alarms %q", said, kinds)
	}
	if n := questions(m.gateway); n != 1 {
		t.Errorf("Ping was asked %d times for its keys, want once", n)
	}
	if log := m.logged.String(); strings.Contains(log, "whpk_") || strings.Contains(log, m.gateway.Endpoint) || strings.Contains(log, "not connected") {
		t.Errorf("the log says %s", log)
	}
}

// Ping is away when we start, and we have no secret. Nothing is sold, no message is taken, and
// each sender hears that it has to come again. As soon as Ping is back all of it works.
func TestPingIsAwayAtTheStart(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1) // from before the start
	m.withoutSecret()
	now := time.Now().Add(-2 * time.Hour) // Ping lists nothing that is yet to come
	m.shop.now = func() time.Time { return now }
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	said := "nothing"
	for range 3 {
		said = m.minute(said)
		m.sells(false)
		now = now.Add(time.Minute)
	}
	if n := questions(m.gateway); n != 3 {
		t.Errorf("%d questions in three minutes, want 3", n)
	}
	paid := m.gateway.Pay(pay)
	body := func() (http.Header, []byte) { _, b := m.gateway.Message(paid); return m.gateway.Sign(b, now), b }
	h, b := body()
	if err := m.shop.Event(t.Context(), h, b); err == nil || errors.Is(err, ErrNotFromPing) {
		t.Errorf("a message that nobody can check: %v", err)
	}
	m.credit(0)
	if kinds := m.allAlarmKinds(); kinds != "" || !strings.Contains(said, "has not told us yet") {
		t.Errorf("missing is %q, and there are the alarms %q about what no person can bring", said, kinds)
	}
	now = now.Add(56 * time.Minute)
	if said = m.minute(said); m.alarms("ping_broken") != 0 {
		t.Error("an alarm after 59 minutes")
	}
	now = now.Add(time.Minute)
	for range 2 {
		said = m.minute(said)
	}
	var text string
	m.must(m.pool.QueryRow(t.Context(), `SELECT text FROM alarm`).Scan(&text))
	if kinds := m.allAlarmKinds(); kinds != "ping_broken" || m.alarms(kinds) != 1 || !strings.Contains(text, "Nobody can buy") || !strings.Contains(text, "has not told us yet") {
		t.Errorf("after an hour there are the alarms %q, and one says %s", kinds, text)
	}

	m.gateway.Instead(nil)
	now = now.Add(time.Minute)
	said = m.minute(said)
	m.sells(true)
	h, b = body()
	m.must(m.shop.Event(t.Context(), h, b))
	m.credit(unit)
	log := m.logged.String()
	if said != "" || strings.Count(log, "were not read") != 1 || strings.Count(log, "not connected to Ping") != 1 || strings.Count(log, "tokens can be bought\"") != 1 {
		t.Errorf("wrong is %q, and the log says %s", said, log)
	}
}

// An answer that is not what we agreed on, and one that says no for good, are alarms, one a day.
// The keys from before go on.
func TestABadAnswerWithKeysIsHeardOf(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	now := time.Now()
	m.shop.now = func() time.Time { return now }
	m.minute("nothing")
	_, pay := m.buy(1)
	noon := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC)
	for i, c := range []struct {
		status int
		text   string
	}{{http.StatusOK, `{"endpointId":"","keys":["whpk_` + strings.Repeat("A", 43) + `="]}`}, {http.StatusForbidden, ""}} {
		says(m.gateway, c.status, c.text)
		for range 3 {
			now = noon.Add(time.Duration(24*(i+1)) * time.Hour)
			m.shop.keep(t.Context(), m.shop.keys.of(m.shop.here()))
			noon = noon.Add(time.Minute)
		}
		if n := m.alarms("ping_answer"); n != i+1 {
			t.Errorf("%d alarms, want %d", n, i+1)
		}
	}
	m.sells(true)
	paid := m.gateway.Pay(pay)
	_, body := m.gateway.Message(paid)
	m.must(m.shop.Event(t.Context(), m.gateway.Sign(body, now), body))
	m.credit(unit)
}

// All merchants of a gateway can have the same key. A good message to another one, even about
// a payment with a name of ours, is none to us: we do not even read the payment.
func TestAMessageToAnotherMerchantWithTheSameKey(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	m.minute("nothing")
	_, pay := m.buy(1)
	another := pingtest.New()
	another.Secrets = nil
	another.SignWith(m.gateway.Pairs()...)
	header, body := another.Message(m.gateway.Pay(pay))
	calls := len(m.gateway.Calls())
	if err := m.shop.Event(t.Context(), header, body); !errors.Is(err, ErrNotFromPing) {
		t.Errorf("a message to another merchant: %v", err)
	}
	if n := len(m.gateway.Calls()); n != calls {
		t.Errorf("Ping was asked: %q", m.gateway.Calls()[calls:])
	}
	m.credit(0)
}

// Our file with the secret is wrong. The keys do without it: tokens are sold, and an operator
// hears of the file all the same, once a day, and not that somebody waits for his credit.
func TestAWrongFileIsHeardOfWhileTheKeysWork(t *testing.T) {
	m := open(t)
	write(t, m.shop.settings.dir, "events", "whsec_c2hvcnQ=")
	m.sells(false)
	said := m.minute("nothing")
	m.sells(true)
	_, pay := m.buy(1)
	said = m.minute(said)
	m.must(m.send(m.gateway.Pay(pay)))
	m.credit(unit)
	var text string
	m.must(m.pool.QueryRow(t.Context(), `SELECT text FROM alarm`).Scan(&text))
	if kinds := m.allAlarmKinds(); kinds != "ping_broken" || !strings.Contains(text, "a good file events") || strings.Contains(text, "Nobody can buy") || strings.Contains(text, "c2hvcnQ") {
		t.Errorf("the alarms %q, one says %s", kinds, text)
	}
	if log := m.logged.String(); said != "a good file events in IOGRID_PING_DIR" || strings.Count(log, "something of it is wrong") != 1 {
		t.Errorf("wrong is %q, and the log says %s", said, log)
	}
}

// moves makes the settings name another shop, that of a gateway at another address. There is no
// token of the older one yet.
func (m *market) moves(gateway *pingtest.Ping, address string) {
	m.Helper()
	gateway.PayTo, gateway.Secrets = pingtest.OtherWallet, nil
	settings := m.shop.settings
	settings.address, settings.wallet, settings.dir = address, pingtest.OtherWallet, m.TempDir()
	write(m.T, settings.dir, "token", gateway.Tokens...)
	m.shop = NewShop(settings, m.ledger, slog.New(slog.NewTextHandler(m.logged, nil)))
	m.shop.caller.apart = 0
}

// The settings name another shop, and nobody ever had a secret. The older one tells its own keys
// for its own token, and no token goes to the other address.
func TestAnOlderShopHasItsOwnKeys(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	old, oldGateway, gateway := m.shop.settings, m.gateway, pingtest.New()
	m.minute("nothing")
	_, one := m.buy(1)

	var mu sync.Mutex
	got := map[string][]string{}
	hears := func(name string, by *pingtest.Ping) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if token := r.Header.Get("Authorization"); !slices.Contains(got[name], token) {
				got[name] = append(got[name], token)
			}
			mu.Unlock()
			by.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	oldAddress := hears("old", oldGateway).URL
	m.do(`UPDATE ping_shop SET address = $1`, oldAddress)
	m.moves(gateway, hears("new", gateway).URL)
	now := time.Now()
	m.shop.now = func() time.Time { return now }
	send := func(by *pingtest.Ping, e pingtest.Event) error {
		_, body := by.Message(e)
		return m.shop.Event(t.Context(), by.Sign(body, now), body)
	}

	// Without the token of the older shop nobody can ask it, and its message is nobody's.
	m.minute("nothing")
	paid := oldGateway.Pay(one)
	if err := send(oldGateway, paid); err == nil {
		t.Error("a message of the old shop was taken without its keys")
	}
	first := ledger.TopUp{Shop: ledger.Shop{Address: oldAddress, Wallet: old.wallet}}
	if m.shop.Payable(first) {
		t.Error("somebody is sent to pay at a shop that we cannot ask")
	}

	write(t, m.shop.settings.dir, "token-"+old.wallet, oldGateway.Tokens...)
	now = now.Add(time.Minute)
	m.must(send(oldGateway, paid))
	m.credit(unit)
	if !m.shop.Payable(first) {
		t.Error("a payment of the old shop cannot be paid, though we can ask for it and check its messages")
	}

	m.gateway = gateway
	_, two := m.buy(1)
	paid = gateway.Pay(two)
	m.must(send(oldGateway, paid)) // it speaks for its own payments alone, and does not know this one
	m.credit(unit)
	m.must(send(gateway, paid))
	m.credit(2 * unit)
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"Bearer " + oldGateway.Tokens[0]}; !slices.Equal(got["old"], want) {
		t.Error("the old address got another token than its own")
	}
	if want := []string{"Bearer " + gateway.Tokens[0]}; !slices.Equal(got["new"], want) {
		t.Error("the new address got another token than its own")
	}
}

// The keys of an older shop are read once an hour too, whether it sends messages or not. One that
// Ping has dropped does not count any more then, and without the token of that shop none does.
func TestAnOlderShopForgetsAKey(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	m.minute("nothing")
	wallet, old, gateway := m.shop.settings.wallet, m.gateway, pingtest.New()
	srv := httptest.NewServer(gateway)
	defer srv.Close()
	m.moves(gateway, srv.URL)
	write(t, m.shop.settings.dir, "token-"+wallet, old.Tokens...)
	now := time.Now()
	m.shop.now = func() time.Time { return now }
	tell := func(by *pingtest.Ping) error { return m.shop.Event(t.Context(), by.Sign(greeting, now), greeting) }

	m.minute("nothing")
	m.must(tell(old))
	dropped := pingtest.New() // whoever has the key that Ping has dropped
	dropped.Endpoint, dropped.Secrets = old.Endpoint, nil
	dropped.SignWith(old.Pairs()...)
	old.SignWith(pingtest.Pair())
	now = now.Add(time.Hour)
	m.minute("nothing")
	if err := tell(dropped); !errors.Is(err, ErrNotFromPing) {
		t.Errorf("signed with a key that Ping has dropped: %v", err)
	}
	m.must(tell(old))

	m.must(os.Remove(filepath.Join(m.shop.settings.dir, "token-"+wallet)))
	if err := tell(old); !errors.Is(err, ErrNotFromPing) {
		t.Errorf("a message of a shop that we have no token of: %v", err)
	}
}

// Only the address changes: both shops have one name and one key. Each payment is asked for where
// it was opened.
func TestTwoShopsWithTheSameKeys(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	m.minute("nothing")
	_, first := m.buy(1)
	asked := map[string][]string{}
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked["new"] = append(asked["new"], r.URL.Path)
		mu.Unlock()
		m.gateway.ServeHTTP(w, r)
	}))
	defer srv.Close()
	m.shop.settings.address = srv.URL
	write(t, m.shop.settings.dir, "token-"+m.shop.settings.wallet, m.gateway.Tokens...)
	m.minute("nothing")
	_, second := m.buy(1)
	for _, one := range []struct {
		payment string
		there   bool
	}{{first, false}, {second, true}} {
		m.must(m.send(m.gateway.Pay(one.payment)))
		mu.Lock()
		if there := slices.Contains(asked["new"], "/v1/payments/"+one.payment); there != one.there {
			t.Errorf("%s: asked for at the new address: %v", one.payment, there)
		}
		mu.Unlock()
	}
	m.credit(2 * unit)
}

// A shop has moved to another address. What the old address said about its keys does not count
// there any more.
func TestTheKeysOfAnAddressStayThere(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	m.minute("nothing")
	_, pay := m.buy(1)
	old := pingtest.New()
	old.Endpoint, old.Secrets = m.gateway.Endpoint, nil
	old.SignWith(m.gateway.Pairs()...)
	m.gateway.SignWith(pingtest.Pair())
	srv := httptest.NewServer(m.gateway)
	defer srv.Close()
	m.do(`UPDATE ping_shop SET address = $1`, srv.URL)
	m.shop.settings.address = srv.URL
	m.minute("nothing")
	paid := m.gateway.Pay(pay)
	header, body := old.Message(paid)
	if err := m.shop.Event(t.Context(), header, body); !errors.Is(err, ErrNotFromPing) {
		t.Errorf("signed with the key of the old address: %v", err)
	}
	m.credit(0)
	m.must(m.send(paid))
	m.credit(unit)
}

// Run does it by itself, from the start and without a secret.
func TestRunReadsTheKeys(t *testing.T) {
	m := open(t)
	m.withoutSecret()
	m.run(m.shop, func() bool { return strings.Contains(m.logged.String(), "tokens can be bought") })
	m.sells(true)
	if log := m.logged.String(); strings.Contains(log, "not connected") || strings.Contains(log, "level=WARN") {
		t.Errorf("the log says %s", log)
	}
	_, pay := m.buy(1)
	m.must(m.send(m.gateway.Pay(pay)))
	m.credit(unit)
}

// Ping has enough of our questions for its keys, and somebody else's message made us ask. Orders,
// payments and good messages go on.
func TestTooManyQuestionsForTheKeys(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != wire.EventKeys {
			return false
		}
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	})
	header, body := pingtest.New().Message(m.gateway.Pay(pay))
	if err := m.shop.Event(t.Context(), header, body); err == nil || questions(m.gateway) != 1 {
		t.Fatalf("a stranger's message: %v after %d questions", err, questions(m.gateway))
	}
	m.must(m.send(m.gateway.Checked(pay, "clear")))
	m.credit(unit)
	m.buy(1)
}

// breaks is a way to Ping on which each connection breaks, each at another port.
type breaks struct{ port int }

func (b *breaks) RoundTrip(*http.Request) (*http.Response, error) {
	b.port++
	return nil, &net.OpError{Op: "read", Net: "tcp", Source: &net.TCPAddr{Port: b.port}, Err: io.ErrUnexpectedEOF}
}

// The log says one trouble once, whatever is another one in its text each time.
func TestTheLogSaysOneTroubleOnce(t *testing.T) {
	m := open(t)
	now := time.Now()
	m.shop.now = func() time.Time { return now }
	way := m.shop.caller.http.Transport
	said := "nothing"
	minutes := func(want int) {
		t.Helper()
		for range 4 {
			said = m.minute(said)
			now = now.Add(time.Minute)
		}
		for _, line := range []string{"does not answer as it should", "were not read"} {
			if n := strings.Count(m.logged.String(), line); n != want {
				t.Errorf("%d lines that say %q, want %d: %s", n, line, want, m.logged.String())
			}
		}
	}
	m.shop.caller.http.Transport = &breaks{port: 40000}
	minutes(1)
	m.shop.caller.http.Transport = way
	times := 0
	m.gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { // another trouble, and its words change as well
		times++
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, `{"error":{"code":"away","message":"try again, number %d"}}`, times)
		return true
	})
	minutes(2)
}

// Whoever sent a message has hung up. The question of this minute is asked all the same, and the
// same message is good when it comes again.
func TestWhoHangsUpTakesNoKeysAway(t *testing.T) {
	m := open(t)
	_, pay := m.buy(1)
	m.withoutSecret()
	paid := m.gateway.Pay(pay)
	gone, hangUp := context.WithCancel(t.Context())
	m.gateway.Instead(func(http.ResponseWriter, *http.Request) bool { hangUp(); return false })
	header, body := m.gateway.Message(paid)
	if err := m.shop.Event(gone, header, body); err == nil {
		t.Error("a message was taken whose sender had gone")
	}
	m.gateway.Instead(nil)
	m.must(m.send(paid))
	m.credit(unit)
	if n := questions(m.gateway); n != 1 {
		t.Errorf("%d questions, want 1", n)
	}
}
