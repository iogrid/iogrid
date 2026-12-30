package ping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

func write(t *testing.T, dir, name string, words ...string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Join(words, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// connected starts a stand-in for Ping and returns the settings of a merchant of it.
func connected(t *testing.T) (*pingtest.Ping, Settings) {
	t.Helper()
	gateway, dir := pingtest.New(), t.TempDir()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)
	write(t, dir, "token", gateway.Tokens...)
	write(t, dir, "events", gateway.Secrets...)
	s, err := NewSettings(srv.URL, pingtest.Wallet, dir, "https://shop.example.com/", false)
	if err != nil {
		t.Fatal(err)
	}
	return gateway, s
}

// anytime is a pace that holds up nobody, and remembers who was told to wait.
type anytime struct {
	mu    sync.Mutex
	rests []string
}

func (*anytime) Turn(context.Context, int64, bool, time.Duration, time.Duration) (time.Duration, bool, error) {
	return 0, true, nil
}

func (a *anytime) Rest(_ context.Context, shop int64, order bool, wait time.Duration) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rests = append(a.rests, fmt.Sprint(shop, order, wait))
	return nil
}

// clientOf is a client for the shop that the settings name.
func clientOf(s Settings) *client {
	shop := ledger.Shop{Number: 1, Address: s.address, Wallet: s.wallet}
	return &client{caller: newCaller(&anytime{}), files: s.filesOf(shop), shop: shop, simulated: s.simulated}
}

// shopOf is a shop that has asked nobody anything yet, and has no database.
func shopOf(s Settings) *Shop { return NewShop(s, nil, slog.New(slog.DiscardHandler)) }

// checks looks at a message with our file alone.
func (f files) checks(h http.Header, body []byte, now time.Time) error {
	m, err := opened(h, body, now)
	if err != nil {
		return err
	}
	return f.signed(m)
}

func topUp(t *testing.T, s Settings, units int) ledger.TopUp {
	t.Helper()
	top := ledger.TopUp{ID: uuid.New(), WorkspaceID: uuid.New(), Units: units, UnitAmount: ledger.UnitAmount, Currency: "USD", UnitPrice: 8, Who: "somebody@example.com"}
	var err error
	if top.Request, err = s.request(top); err != nil {
		t.Fatal(err)
	}
	return top
}

// The buyer compares the two places letter by letter, and whoever he sends the address to reads it too.
func TestTheNameOfABalance(t *testing.T) {
	if got := Label(uuid.MustParse("2ec226e6-0000-4000-8000-000000000000")); got != "ioGrid balance 2EC2-26E6" {
		t.Errorf("%q", got)
	}
}

func TestOurCalls(t *testing.T) {
	gateway, s := connected(t)
	c, top := clientOf(s), topUp(t, s, 100)
	made, err := c.create(t.Context(), top)
	if err != nil {
		t.Fatal(err)
	}
	if made.Reference != top.Reference() || made.OtherWallet || made.Status != "open" || made.PayAt == "" || len(made.Money) != 0 || made.Shop != 1 {
		t.Errorf("the new payment: %+v", made)
	}
	// One price, how much of it, and not a word about how it is paid or who buys.
	want := fmt.Sprintf(`{"merchantReference":%q,"description":"100 GRID for ioGrid","quantity":100,`+
		`"price":{"currency":"USD","listUnitMinor":8,"unitMinor":8},"expiresInSeconds":3600,`+
		`"returnUrl":"https://shop.example.com/customer/billing?workspace=%s\u0026topup=%s","buyerLabel":%q}`,
		top.Reference(), top.WorkspaceID, top.ID, Label(top.WorkspaceID))
	if top.Request != want || len(top.Reference()) != 64 || gateway.Asked(made.ID).Quantity != 100 {
		t.Errorf("we asked for\n%s, want\n%s", top.Request, want)
	}
	again, err := c.create(t.Context(), top)
	if err != nil || again.ID != made.ID {
		t.Errorf("the same order again: %q, %v, want %q", again.ID, err, made.ID)
	}

	gateway.Pay(made.ID)
	gateway.PayWrong(made.ID)
	read, err := c.read(t.Context(), made.ID)
	if err != nil || len(read.Money) != 2 || !read.Money[0].Receipt || read.Money[0].Fault != "" || read.Money[0].Quantity != 100 ||
		read.Money[0].UnitPrice != 8 || read.Money[0].Amount != "800" || read.Money[1].Receipt || read.Money[1].Quantity != 0 {
		t.Errorf("read: %+v, %v", read, err)
	}
	var no *refused
	if _, err := c.cancel(t.Context(), made.ID); !errors.As(err, &no) || no.status != http.StatusConflict {
		t.Errorf("cancel a paid one: %v", err)
	}
	if _, err := c.read(t.Context(), "pay_test_nobody"); !errors.As(err, &no) || no.status != http.StatusNotFound {
		t.Errorf("read one that is not there: %v", err)
	}
	if _, _, err := c.changed(t.Context(), time.Now().Add(-time.Hour), time.Now(), ""); !errors.As(err, &no) || no.status != http.StatusBadRequest || !no.final() {
		t.Errorf("a list until now: %v", err)
	}
	if _, _, err := c.changed(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(-2*time.Minute), ""); err != nil {
		t.Errorf("a list until two minutes ago: %v", err)
	}
}

// Ping answers an order with something else than what was asked for.
func TestAnotherPaymentThanTheOneOrdered(t *testing.T) {
	gateway, s := connected(t)
	c, top := clientOf(s), topUp(t, s, 3)
	made, err := c.create(t.Context(), top)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*pingtest.Payment){
		"more units":       func(p *pingtest.Payment) { p.Quantity = 4 },
		"no units":         func(p *pingtest.Payment) { p.Quantity = 0 },
		"another top-up's": func(p *pingtest.Payment) { p.MerchantReference = topUp(t, s, 3).Reference() },
	} {
		was := gateway.Get(made.ID)
		gateway.Change(made.ID, change)
		var odd *unreadable
		if p, err := c.create(t.Context(), top); !errors.As(err, &odd) {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
		gateway.Change(made.ID, func(p *pingtest.Payment) { *p = was })
	}

	// Nobody is sent to pay with real money, or to an address that is none.
	for name, c := range map[string]struct{ environment, at, want string }{
		"as it should be":        {"test", "https://pay.example.com/1", "https://pay.example.com/1"},
		"live":                   {"live", "https://pay.example.com/1", ""},
		"no environment":         {"", "https://pay.example.com/1", ""},
		"no address":             {"test", "", ""},
		"a script":               {"test", "javascript:alert(1)", ""},
		"an address without TLS": {"test", "http://pay.example.com/1", ""},
	} {
		raw, err := json.Marshal(wire.Payment{
			ID: "pay_1", Environment: c.environment, MerchantReference: "x", Status: "open", Quantity: 1, CheckoutURL: c.at, PayTo: new(pingtest.Wallet),
			ChangedAt: new(time.Now()), ExpiresAt: new(time.Now()), Receipts: &[]wire.Receipt{}, Unmatched: &[]wire.Unmatched{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if p, _, err := clientOf(s).payment(raw); err != nil || p.PayAt != c.want {
			t.Errorf("%s: to pay at %q, %v", name, p.PayAt, err)
		}
	}
}

// Ping may add fields, kinds and values. None of them is an error, and none is credit.
func TestWhatPingSaysInOurWords(t *testing.T) {
	gateway, s := connected(t)
	c := clientOf(s)
	made, err := c.create(t.Context(), topUp(t, s, 3))
	if err != nil {
		t.Fatal(err)
	}
	gateway.Pay(made.ID)
	paid, err := json.Marshal(gateway.Get(made.ID))
	if err != nil {
		t.Fatal(err)
	}
	// with sets fields of the payment, or of its receipt when the name begins with "r.".
	with := func(fields map[string]any) []byte {
		var p map[string]any
		dec := json.NewDecoder(bytes.NewReader(paid))
		dec.UseNumber()
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		r := p["receipts"].([]any)[0].(map[string]any)
		for name, v := range fields {
			in, name := p, name
			if rest, ok := strings.CutPrefix(name, "r."); ok {
				in, name = r, rest
			}
			if v == "gone" {
				delete(in, name)
			} else {
				in[name] = v
			}
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	type fields = map[string]any
	for name, want := range map[string]struct {
		with  fields
		fault string
	}{
		"as it should be":               {nil, ""},
		"new fields":                    {fields{"news": fields{"a": 1}, "r.news": []int{1}}, ""},
		"a new status":                  {fields{"status": "half_paid"}, ""},
		"late":                          {fields{"r.kind": "late"}, ""},
		"unchecked":                     {fields{"r.payerCheck": "unchecked"}, ""},
		"nobody can say who paid":       {fields{"r.payerAddress": nil}, ""},
		"not paid from a wallet":        {fields{"r.method": "card", "r.payerAddress": "gone", "r.payerCheck": "gone", "payTo": "gone"}, ""},
		"no payer, in so many words":    {fields{"r.method": "card", "r.payerAddress": nil, "r.payerCheck": nil}, ""},
		"a wallet that nobody checked":  {fields{"r.payerAddress": nil, "r.payerCheck": nil}, ledger.UnknownValue},
		"no check, and no way to pay":   {fields{"r.method": "gone", "r.payerAddress": nil, "r.payerCheck": nil}, ledger.UnknownValue},
		"live":                          {fields{"environment": "live"}, ledger.OtherEnvironment},
		"a new environment":             {fields{"environment": "staging"}, ledger.OtherEnvironment},
		"no environment":                {fields{"environment": "gone"}, ledger.OtherEnvironment},
		"test, at an address like live": {fields{"checkoutUrl": "https://pay.example.com/pay_1"}, ""},
		"live, at an address like test": {fields{"environment": "live", "checkoutUrl": "https://test.example.com/pay_test_1"}, ledger.OtherEnvironment},
		"played":                        {fields{"r.simulated": true}, ledger.Played},
		"another wallet":                {fields{"payTo": "SomebodyELsesWaLLet111111111111111111111111"}, ledger.OtherWallet},
		"a wallet of nobody":            {fields{"payTo": ""}, ledger.OtherWallet},
		"no wallet":                     {fields{"payTo": "gone"}, ""},
		"any way to pay":                {fields{"r.method": "whatever it is"}, ""},
		"another currency":              {fields{"r.currency": "GRID"}, ""},
		"a new kind":                    {fields{"r.kind": "gift"}, ledger.UnknownValue},
		"a new check":                   {fields{"r.payerCheck": "probably"}, ledger.UnknownValue},
		"our word for no check":         {fields{"r.payerCheck": "none", "r.payerAddress": nil}, ledger.UnknownValue},
		"a wallet without a check":      {fields{"r.payerCheck": "gone"}, ledger.UnknownValue},
		"paid is not units times price": {fields{"r.paidMinor": 1}, ledger.UnknownValue},
		"more than one order may have":  {fields{"r.quantity": 5000, "r.unitMinor": 8, "r.paidMinor": 40000}, ""},
		"units times price overflows":   {fields{"r.quantity": 1 << 12, "r.unitMinor": 1 << 52, "r.paidMinor": 0}, ledger.UnknownValue},
		"no units":                      {fields{"r.quantity": "gone"}, ledger.UnknownValue},
		"given back":                    {fields{"r.refundedQuantity": 1}, ledger.SentBackAtPing},
		"more is given back than paid":  {fields{"r.refundedQuantity": 4}, ledger.UnknownValue},
		"less than nothing given back":  {fields{"r.refundedQuantity": -1}, ledger.UnknownValue},
	} {
		raw := with(want.with)
		p, units, err := c.payment(raw)
		if err != nil || len(p.Money) != 1 || p.Money[0].Fault != want.fault || units != 3 {
			t.Errorf("%s: %+v, %v, want the fault %q", name, p, err, want.fault)
			continue
		}
		if back := p.Money[0].GivenBack; back != map[string]int{"given back": 1}[name] {
			t.Errorf("%s: %d were given back", name, back)
		}
		if none := p.Money[0].Check == ledger.NoPayer; none != (name == "not paid from a wallet" || name == "no payer, in so many words") {
			t.Errorf("%s: there was no payer to check: %v", name, none)
		}
	}
	// An installation that takes test payments takes those, and still nothing for real money.
	taking := clientOf(s)
	taking.simulated = true
	for environment, fault := range map[string]string{"test": "", "live": ledger.OtherEnvironment} {
		p, _, err := taking.payment(with(fields{"environment": environment, "r.simulated": true}))
		if err != nil || p.Money[0].Fault != fault || !p.Money[0].Simulated {
			t.Errorf("a test payment in %s: %+v, %v, want the fault %q", environment, p, err, fault)
		}
	}
	for name, change := range map[string]fields{
		"no id":                 {"id": "gone"},
		"an id like a path":     {"id": "pay_test_1/../2"},
		"no reference":          {"merchantReference": "gone"},
		"no list of receipts":   {"receipts": "gone"},
		"no list of the wrong":  {"unmatched": "gone"},
		"no time of the change": {"changedAt": "gone"},
		"no end":                {"expiresAt": "gone"},
		"no word about played":  {"r.simulated": "gone"},
		"no word about refunds": {"r.refundedQuantity": "gone"},
		"no transaction":        {"r.externalReference": "gone"},
		"an empty transaction":  {"r.externalReference": ""},
		"a transaction of 0":    {"r.externalReference": "a\x00b"},
		"no id of the receipt":  {"r.id": "gone"},
		"half a unit":           {"r.quantity": 1.5},
		"an amount of text":     {"r.paidMinor": "300"},
		"an amount too large":   {"r.paidMinor": json.Number("99999999999999999999")},
		"a negative amount":     {"r.paidMinor": -1},
		"no time of arrival":    {"r.receivedAt": "gone"},
	} {
		var odd *unreadable
		if p, _, err := c.payment(with(change)); !errors.As(err, &odd) {
			t.Errorf("%s was taken: %+v, %v", name, p, err)
		}
	}
	for _, raw := range []string{"", "null", "[]", "{}", `"x"`, "{", string(paid) + "x"} {
		if _, _, err := c.payment([]byte(raw)); err == nil {
			t.Errorf("%.20q was taken for a payment", raw)
		}
	}

	for name, want := range map[string]struct {
		change func(*wire.Unmatched)
		fault  string
		bad    bool
	}{
		"dollars":               {func(u *wire.Unmatched) { u.Token, u.TokenDecimals = "USDC", new(6) }, "", false},
		"a new token":           {func(u *wire.Unmatched) { u.Token = "PEPE" }, "", false},
		"no check":              {func(u *wire.Unmatched) { u.PayerCheck, u.PayerAddress = nil, nil }, ledger.UnknownValue, false},
		"more than 64 bits":     {func(u *wire.Unmatched) { u.TokenAmount = strings.Repeat("9", 38) }, "", false},
		"longer than any":       {func(u *wire.Unmatched) { u.TokenAmount = strings.Repeat("9", 39) }, "", true},
		"no whole number":       {func(u *wire.Unmatched) { u.TokenAmount = "1.5" }, "", true},
		"a thousand decimals":   {func(u *wire.Unmatched) { u.TokenDecimals = new(1000) }, "", true},
		"less than none":        {func(u *wire.Unmatched) { u.TokenDecimals = new(-1) }, "", true},
		"played, wrong as well": {func(u *wire.Unmatched) { u.Simulated = new(true) }, ledger.Played, false},
	} {
		wrong := gateway.PayWrong(made.ID).Payment
		wrong.Receipts, wrong.Unmatched = []wire.Receipt{}, wrong.Unmatched[len(wrong.Unmatched)-1:]
		want.change(&wrong.Unmatched[0])
		raw, err := json.Marshal(wrong)
		if err != nil {
			t.Fatal(err)
		}
		p, _, err := c.payment(raw)
		if (err != nil) != want.bad || err == nil && (len(p.Money) != 1 || p.Money[0].Fault != want.fault || p.Money[0].Receipt) {
			t.Errorf("wrong money, %s: %+v, %v", name, p, err)
		}
	}

	// Anybody can send many small transfers to a payment. Its receipts are read all the same.
	many := gateway.Get(made.ID)
	many.Unmatched = slices.Repeat(many.Unmatched[:1], 20_000)
	for i := range many.Unmatched {
		many.Unmatched[i].ID = fmt.Sprintf("%s%d", many.Unmatched[i].ID, i)
	}
	raw, err := json.Marshal(many)
	if err != nil || len(raw) > longestAnswer {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
	if p, _, err := c.payment(raw); err != nil || len(p.Money) != 20_001 || !p.Money[0].Receipt {
		t.Errorf("a payment with 20,000 transfers: %d entries, %v", len(p.Money), err)
	}
}

func TestAnswersThatAreNone(t *testing.T) {
	gateway, s := connected(t)
	c := clientOf(s)
	if c.http.Timeout <= 0 || c.http.Timeout > 9*time.Second { // a message of Ping waits for it
		t.Errorf("a call may take %s", c.http.Timeout)
	}
	c.http.Timeout = 300 * time.Millisecond
	secret := gateway.Tokens[0]
	stolen := make(chan string, 1)
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { stolen <- r.Header.Get("Authorization") }))
	defer elsewhere.Close()

	for name, a := range map[string]struct {
		answer http.HandlerFunc
		final  bool // a person has to look
	}{
		"a redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
		}, true},
		"an endless one": {func(w http.ResponseWriter, _ *http.Request) {
			for {
				if _, err := w.Write(make([]byte, 1<<16)); err != nil {
					return
				}
			}
		}, false},
		"a slow one": {func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "{")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}, false},
		"none":             {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, false},
		"ours is wrong":    {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, true},
		"Ping is broken":   {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, false},
		"Ping is busy":     {func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "7"); w.WriteHeader(429) }, false},
		"another good one": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(202) }, true},
		"it says our token": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			_, _ = fmt.Fprintf(w, `{"error":{"code":"%s","message":"%[1]s"}}`, r.Header.Get("Authorization"))
		}, true},
		"it says it in the end": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			_, _ = fmt.Fprintf(w, `{"error":{"code":"no","message":"%s%s"}}`, strings.Repeat("a ", 145), r.Header.Get("Authorization"))
		}, true},
	} {
		gateway.Instead(func(w http.ResponseWriter, r *http.Request) bool { a.answer(w, r); return true })
		start := time.Now()
		_, err := c.read(t.Context(), "pay_test_1")
		if err == nil || time.Since(start) > 3*time.Second {
			t.Errorf("%s: %v after %s", name, err, time.Since(start))
			continue
		}
		var no *refused
		if final := errors.As(err, &no) && no.final(); final != a.final {
			t.Errorf("%s: a person has to look: %v, want %v (%v)", name, final, a.final, err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error holds our token", name)
		}
		if want := map[bool]int{true: 7, false: 10}[name == "Ping is busy"]; RetryAfter(err) != want {
			t.Errorf("%s: again after %d seconds, want %d", name, RetryAfter(err), want)
		}
	}
	if len(stolen) != 0 {
		t.Error("our token went to the address of a redirect")
	}

	// A page that says it is a list and is none, and one that is another payment. A page without
	// a word about the next one may be half a list.
	for page, want := range map[string]string{
		`{"nextCursor":null}`:                      "unreadable",
		`{"payments":null,"nextCursor":null}`:      "unreadable",
		`{"payments":[]}`:                          "unreadable",
		`{"payments":[],"nextCursor":7}`:           "unreadable",
		`{"payments":[],"nextCursor":null}`:        "the end",
		`{"payments":[],"nextCursor":"further"}`:   "further",
		`{"payments":[{}],"nextCursor":"further"}`: "further",
	} {
		gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { _, _ = io.WriteString(w, page); return true })
		_, next, err := c.changed(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour), "")
		got := "the end"
		if odd := (*unreadable)(nil); errors.As(err, &odd) {
			got = "unreadable"
		} else if next != nil {
			got = *next
		}
		if got != want {
			t.Errorf("%s: %s, %v, want %s", page, got, err, want)
		}
	}
	gateway.Instead(nil)
	made, err := c.create(t.Context(), topUp(t, s, 1))
	if err != nil {
		t.Fatal(err)
	}
	other, _ := json.Marshal(gateway.Get(made.ID))
	gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { _, _ = w.Write(other); return true })
	if p, err := c.read(t.Context(), "pay_test_1"); err == nil {
		t.Errorf("asked for pay_test_1 and took %s", p.ID)
	}
	for n, want := range map[int]bool{mostReceipts: true, mostReceipts + 1: false} { // nobody pays that often
		many := gateway.Pay(made.ID).Payment
		one := many.Receipts[0]
		many.Receipts = many.Receipts[:0]
		for i := range n {
			one.ID = fmt.Sprintf("rcp_%d", i)
			many.Receipts = append(many.Receipts, one)
		}
		raw, _ := json.Marshal(many)
		if p, _, err := c.payment(raw); (err == nil) != want || want && len(p.Money) != n {
			t.Errorf("%d receipts: %d, %v", n, len(p.Money), err)
		}
	}
	c.http.Timeout = callTimeout
	for _, more := range []int{0, longestAnswer} { // right in itself, but how much more is to come?
		gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
			_, _ = w.Write(append(slices.Clone(other), bytes.Repeat([]byte(" "), more)...))
			return true
		})
		if _, err := c.read(t.Context(), made.ID); (err != nil) != (more > 0) || err != nil && !errors.Is(err, errTooLong) {
			t.Errorf("an answer with %d spaces behind it: %v", more, err)
		}
	}
}

// Ping says that there are too many calls, and for how long. We wait that long, orders by
// themselves, and when it does not say how long, ten seconds.
func TestPingHasEnoughOfUs(t *testing.T) {
	gateway, s := connected(t)
	c, order := clientOf(s), topUp(t, s, 1)
	after := ""
	gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Retry-After", after)
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	})
	for _, after = range []string{"7", "", "soon", "-1", "999999"} {
		if _, err := c.create(t.Context(), order); !tooMany(err) || !nothingMade(err) {
			t.Errorf("an order: %v", err)
		}
		if _, err := c.read(t.Context(), "pay_test_1"); !tooMany(err) {
			t.Errorf("a read: %v", err)
		}
	}
	var want []string
	for _, wait := range []string{"7s", "10s", "10s", "10s", "1h0m0s"} {
		want = append(want, "1 true "+wait, "1 false "+wait)
	}
	after = "60"
	if _, err := c.eventKeys(t.Context()); !tooMany(err) { // it comes once a minute, and nobody waits for that
		t.Errorf("the question for the keys: %v", err)
	}
	if got := c.pace.(*anytime).rests; !slices.Equal(got, want) {
		t.Errorf("who waits, and how long: %q, want %q", got, want)
	}

	// Whether an order can be a payment at Ping all the same.
	for name, c := range map[string]struct {
		err  error
		none bool
	}{
		"we did not ask":  {errNotNow, true},
		"too many":        {&refused{status: 429}, true},
		"a wrong order":   {&refused{status: 400}, true},
		"it is at it now": {&refused{status: 409, code: "request_in_progress"}, false},
		"it broke":        {&refused{status: 500}, false},
		"an odd yes":      {&refused{status: 202}, false},
		"no answer":       {io.ErrUnexpectedEOF, false},
	} {
		if nothingMade(c.err) != c.none {
			t.Errorf("%s: surely nothing was made: %v, want %v", name, !c.none, c.none)
		}
	}
}

// What Ping says to a person goes into an alarm, as one line.
func TestWhatPingSaysToAPerson(t *testing.T) {
	for said, want := range map[string]string{
		"":                                      "",
		"The wallet is frozen.":                 "The wallet is frozen.",
		" a\r\nb\tc\u200b\u202ed\x00e\x1b[31m ": "a b c d e [31m",
		"Schlüssel für 100 GRID":                "Schlüssel für 100 GRID",
		strings.Repeat("ü", 300):                strings.Repeat("ü", 300),
		strings.Repeat("ü", 301):                strings.Repeat("ü", 300) + "…",
		"your key is the-key, is it not?":       "",
	} {
		if got := sentence(said, "the-key"); got != want {
			t.Errorf("%q is %q, want %q", said, got, want)
		}
	}
}

// Long answers can fill our memory, so only a few are read at a time.
func TestAFewCallsAtOnce(t *testing.T) {
	gateway, s := connected(t)
	c := clientOf(s)
	var now, most atomic.Int32
	gateway.Instead(func(http.ResponseWriter, *http.Request) bool {
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		return false
	})
	var all sync.WaitGroup
	for range 5 * callsAtOnce {
		all.Go(func() {
			if _, _, err := c.changed(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour), ""); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if most.Load() != callsAtOnce {
		t.Errorf("%d calls at once, want %d", most.Load(), callsAtOnce)
	}
	for range callsAtOnce {
		c.slots <- struct{}{}
	}
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	if _, err := c.read(ctx, "pay_test_1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call without a place: %v", err)
	}
}

func TestTheFilesAreReadAtEachUse(t *testing.T) {
	gateway, s := connected(t)
	c := clientOf(s)
	ask := func() error {
		_, _, err := c.changed(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour), "")
		return err
	}
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	// Ping takes both tokens, then only the new one.
	fresh := "token-" + pingtest.Key()[6:]
	gateway.Tokens = append(gateway.Tokens, fresh)
	write(t, s.dir, "token", fresh)
	gateway.Tokens = gateway.Tokens[1:]
	if err := ask(); err != nil {
		t.Errorf("with the new token: %v", err)
	}
	// A file with something else in it is as good as none, and nobody writes down what it holds.
	secret := pingtest.Key()
	short := secretPrefix + "c2hvcnQgYW5kIHNlY3JldA=="
	shop := shopOf(s)
	const noKeys = "the keys that Ping signs its messages with, which it has not told us yet"
	for _, c := range []struct {
		file  string
		words []string
	}{
		{"token", nil}, {"token", []string{fresh, fresh}}, {"token", []string{"short"}}, {"token", []string{secret}}, {"token", []string{"token-with-an-ü-in-it"}},
		{"events", nil}, {"events", []string{secret, secret, secret}}, {"events", []string{short}}, {"events", []string{secret, short}},
		{"events", []string{fresh}}, {"events", []string{secret + "x"}},
	} {
		write(t, s.dir, "token", fresh)
		write(t, s.dir, "events", secret, gateway.Secrets[0])
		if missing := shop.missing(); len(missing) != 0 || !shop.connected() || shop.broken() {
			t.Fatalf("missing: %q", missing)
		}
		write(t, s.dir, c.file, c.words...)
		missing, want := strings.Join(shop.missing(), ", "), "a good file "+c.file+" in IOGRID_PING_DIR"
		if c.file == "events" { // the keys of Ping would do without it
			want += ", " + noKeys
		}
		if shop.connected() || !shop.broken() || missing != want {
			t.Errorf("%s with %d words: missing: %q", c.file, len(c.words), missing)
		}
		for _, err := range []error{ask(), s.filesOf(clientOf(s).shop).checks(gateway.Sign(nil, time.Now()), nil, time.Now())} {
			if err != nil && (strings.Contains(err.Error(), fresh) || strings.Contains(err.Error(), secret[6:]) || strings.Contains(err.Error(), short[6:])) {
				t.Errorf("%s: the error says what is in the file: %v", c.file, err)
			}
		}
		if err := ask(); (err != nil) != (c.file == "token") {
			t.Errorf("%s with %d words: a call: %v", c.file, len(c.words), err)
		}
		if err := os.Remove(filepath.Join(s.dir, c.file)); err != nil {
			t.Fatal(err)
		}
		if c.file == "events" { // nobody has to bring that one
			want = noKeys
		}
		if gone := strings.Join(shop.missing(), ", "); gone != want || shop.connected() || !shop.broken() {
			t.Errorf("without the file %s: %q", c.file, gone)
		}
	}
}

// Each shop has files of its own. Who takes the address out sells nothing, and goes on with
// what is open.
func TestTheFilesOfAShop(t *testing.T) {
	const at, other = "https://payments.example.com", "https://payments.example.org"
	for _, c := range []struct {
		address, wallet string // of the settings
		shop            ledger.Shop
		token           string
	}{
		{at, pingtest.Wallet, ledger.Shop{Address: at, Wallet: pingtest.Wallet}, "token"},
		{"", pingtest.Wallet, ledger.Shop{Address: at, Wallet: pingtest.Wallet}, "token"},
		{other, pingtest.Wallet, ledger.Shop{Address: at, Wallet: pingtest.Wallet}, "token-" + pingtest.Wallet},
		{at, pingtest.OtherWallet, ledger.Shop{Address: at, Wallet: pingtest.Wallet}, "token-" + pingtest.Wallet},
		{"", "", ledger.Shop{Address: at, Wallet: pingtest.Wallet}, "token-" + pingtest.Wallet},
	} {
		s, err := NewSettings(c.address, c.wallet, "/x", "", false)
		if err != nil {
			t.Fatal(err)
		}
		if f := s.filesOf(c.shop); f.token != c.token || f.events != strings.Replace(c.token, "token", "events", 1) || f.dir != "/x" {
			t.Errorf("%q and %q: %+v", c.address, c.wallet, f)
		}
	}
}

func TestSettings(t *testing.T) {
	for _, c := range []struct {
		address, wallet string
		good            bool
	}{
		{"", "", true}, {"https://payments.example.com", pingtest.Wallet, true}, {"https://payments.example.com/", pingtest.Wallet + "\n", true},
		{"http://127.0.0.1:9", pingtest.Wallet, true}, {"http://payments.example.com", "", false}, {"payments.example.com", "", false},
		{"https://a:b@payments.example.com", "", false}, {"https://payments.example.com/?x=1", "", false}, {"ftp://127.0.0.1", "", false},
		{"", "0x52908400098527886E0F7030069857D2E4169EE7", false}, {"", pingtest.Wallet + " " + pingtest.Wallet, false},
	} {
		s, err := NewSettings(c.address, c.wallet, t.TempDir(), "https://shop.example.com", false)
		if (err == nil) != c.good {
			t.Errorf("%q, %q: %v", c.address, c.wallet, err)
		}
		if shop := shopOf(s); shop.connected() || shop.broken() != (s.address != "" && s.wallet != "") {
			t.Errorf("%q, %q: connected without the files: %v, broken: %v", c.address, c.wallet, shop.connected(), shop.broken())
		}
	}

	// A buyer comes back to our website. Without its address, or with a wrong one, nothing is sold.
	_, good := connected(t)
	for website, missing := range map[string]string{
		"https://shop.example.com": "", "http://localhost:3000": "", "": "WEB_BASE_URL", "shop.example.com": "WEB_BASE_URL", "http://shop.example.com": "WEB_BASE_URL",
	} {
		s, err := NewSettings(good.address, good.wallet, good.dir, website, false)
		if shop := shopOf(s); err != nil || strings.Join(shop.missing(), ", ") != missing || shop.broken() != (missing != "") {
			t.Errorf("%q: missing %q, %v", website, shop.missing(), err)
		}
	}
}

// The signature v1, with the secret in our file.
func TestOnlyPingsOwnMessagesCount(t *testing.T) {
	gateway, s := connected(t)
	gateway.SignWith()
	body := []byte(`{"type":"payment.paid","payment":{"id":"pay_test_1"}}`)
	now := time.Now()
	good := gateway.Sign(body, now)
	with := func(name, value string) http.Header { h := good.Clone(); h.Set(name, value); return h }
	stranger, ours := pingtest.New(), clientOf(s).files
	oneByte := bytes.Clone(body)
	oneByte[len(oneByte)-4]++
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(gateway.Secrets[0], "whsec_"))
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, raw)
	_, _ = fmt.Fprintf(mac, ".%d.%s", now.Unix(), body)
	nameless := with("webhook-id", "")
	nameless.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	for name, c := range map[string]struct {
		header http.Header
		body   []byte
		ok     bool
	}{
		"as it was sent":        {good, body, true},
		"one byte is changed":   {good, oneByte, false},
		"one byte more":         {good, append(bytes.Clone(body), '\n'), false},
		"another id":            {with("webhook-id", "msg_other"), body, false},
		"no id":                 {with("webhook-id", ""), body, false},
		"no id, and signed so":  {nameless, body, false},
		"another time":          {with("webhook-timestamp", fmt.Sprint(now.Unix()+1)), body, false},
		"no time":               {with("webhook-timestamp", ""), body, false},
		"no signature":          {with("webhook-signature", ""), body, false},
		"another version":       {with("webhook-signature", strings.Replace(good.Get("webhook-signature"), "v1,", "v2,", 1)), body, false},
		"one of three":          {with("webhook-signature", "v1,AAAA v1a,BBBB "+good.Get("webhook-signature")), body, true},
		"another secret":        {stranger.Sign(body, now), body, false},
		"five minutes old":      {gateway.Sign(body, now.Add(-5*time.Minute+5*time.Second)), body, true},
		"too old":               {gateway.Sign(body, now.Add(-5*time.Minute-5*time.Second)), body, false},
		"from the future":       {gateway.Sign(body, now.Add(5*time.Minute+5*time.Second)), body, false},
		"an absurd time":        {gateway.Sign(body, time.Unix(1<<62, 0)), body, false},
		"no headers whatsoever": {http.Header{}, body, false},
	} {
		if err := ours.checks(c.header, c.body, now); (err == nil) != c.ok || err != nil && !errors.Is(err, ErrNotFromPing) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// While the secret is replaced Ping signs with both, and our file may hold both.
	old := gateway.Secrets[0]
	fresh := pingtest.Key()
	gateway.Secrets = []string{fresh, old}
	both := gateway.Sign(body, now)
	for name, words := range map[string][]string{"the old one": {old}, "the new one": {fresh}, "both": {old, fresh}, "without whsec_": {strings.TrimPrefix(fresh, "whsec_")}} {
		write(t, s.dir, "events", words...)
		if err := ours.checks(both, body, now); err != nil {
			t.Errorf("our file holds %s: %v", name, err)
		}
	}
	write(t, s.dir, "events", old, fresh)
	if err := ours.checks(good, body, now); err != nil {
		t.Errorf("a message from before: %v", err)
	}
	for _, words := range [][]string{{}, {secretPrefix + "c2hvcnQ="}, {"not base64 at all!"}} {
		write(t, s.dir, "events", words...)
		if err := ours.checks(both, body, now); err == nil || errors.Is(err, ErrNotFromPing) {
			t.Errorf("a file that holds no secret: %v", err)
		}
	}
}

// The example of the Standard Webhooks specification, which nobody here made up. In two pieces, so that no scanner takes it for a secret of ours.
func TestTheSignatureOfTheSpecification(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "events", secretPrefix+"MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
	h := http.Header{}
	h.Set("webhook-id", "msg_p5jXN8AQM9LWM0D4loKWxJek")
	h.Set("webhook-timestamp", "1614265330")
	h.Set("webhook-signature", "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=")
	if err := (files{dir: dir, events: "events"}).checks(h, []byte(`{"test": 2432232314}`), time.Unix(1614265330, 0)); err != nil {
		t.Error(err)
	}
}

func TestReferences(t *testing.T) {
	top := ledger.TopUp{ID: uuid.New(), WorkspaceID: uuid.New()}
	if ws, id, ok := ledger.ParseReference(top.Reference()); !ok || ws != top.WorkspaceID || id != top.ID {
		t.Errorf("%q became %s and %s", top.Reference(), ws, id)
	}
	for _, s := range []string{"", "order-1042", top.Reference()[1:], top.Reference() + "00", strings.ToUpper("a" + top.Reference()[1:]), strings.Repeat("g", 64)} {
		if _, _, ok := ledger.ParseReference(s); ok {
			t.Errorf("%q was taken for ours", s)
		}
	}
}
