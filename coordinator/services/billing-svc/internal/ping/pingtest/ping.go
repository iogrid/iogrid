// Package pingtest is a stand-in for Ping. It has the calls and the fields of package wire,
// which are those that we use, and nothing else of Ping. Every value in it is made up, and like
// package wire it follows a draft that may change.
package pingtest

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// Payment is one at Ping, with lists that a test can change.
type Payment struct {
	wire.Payment
	Receipts  []wire.Receipt
	Unmatched []wire.Unmatched
	made      int
}

// MarshalJSON writes it as Ping does.
func (p Payment) MarshalJSON() ([]byte, error) {
	p.Payment.Receipts, p.Payment.Unmatched = &p.Receipts, &p.Unmatched
	return json.Marshal(p.Payment)
}

// Event is a message to the merchant. It holds the whole payment, of which we read the id.
type Event struct {
	Payment Payment `json:"payment"`
}

// Two wallets: the merchant's, which every payment names, and somebody else's.
const (
	Wallet      = "TheWaLLetofThisShop111111111111111111111111"
	OtherWallet = "SomebodyELsesWaLLet111111111111111111111111"
)

// Seen, when it is set, is told every call with its answer, and every message, where r is nil.
// It is for a test outside of this repository that holds them against more than we know here.
var Seen func(r *http.Request, sent []byte, status int, answer []byte)

func seen(r *http.Request, sent []byte, status int, answer []byte) {
	if Seen != nil {
		Seen(r, sent, status, answer)
	}
}

// Ping is the gateway with one merchant.
type Ping struct {
	// Tokens and Secrets are those of the merchant: two of them while one is replaced. Without
	// Secrets there is no signature v1, as for a merchant who made his token himself.
	Tokens, Secrets []string
	// Endpoint is the name of the merchant, a part of what is signed with v2a.
	Endpoint string
	PayTo    string // empty when no wallet can pay here
	Page     int    // payments on one page of the list
	Gaps     bool   // an empty page before each other one
	Checkout string // the address before the id of a payment
	Live     bool   // its payments are for real money
	// Behind is how long ago everything here happens: the list names nothing from right now.
	// The buyer of a new payment has his time all the same.
	Behind time.Duration

	mu       sync.Mutex
	pairs    []ed25519.PrivateKey // the newest first
	instead  func(w http.ResponseWriter, r *http.Request) bool
	payments map[string]*Payment
	asked    map[string]wire.Order // by the id of the payment
	byKey    map[string]struct{ body, id string }
	last     time.Time // of a change: no two have the same
	number   int
	calls    []string // method and path of each request, in order
}

// Key makes a token or a secret, a new one each time.
func Key() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	return "whsec_" + base64.StdEncoding.EncodeToString(raw)
}

// Pair makes a pair of keys for the signature v2a, a new one each time.
func Pair() ed25519.PrivateKey {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return private
}

func New() *Ping {
	return &Ping{
		Tokens: []string{"token-" + Key()[6:]}, Secrets: []string{Key()}, Endpoint: "shop-" + strings.ToLower(rand.Text()[:8]),
		PayTo: Wallet, Page: 2, Checkout: "https://pay.example.com/", pairs: []ed25519.PrivateKey{Pair()},
		payments: map[string]*Payment{}, asked: map[string]wire.Order{}, byKey: map[string]struct{ body, id string }{},
	}
}

// SignWith replaces the pairs of keys: two of them while one is replaced, the newest first.
// From then on every message has a signature of each, and no other key is told to anybody.
func (p *Ping) SignWith(pairs ...ed25519.PrivateKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pairs = slices.Clone(pairs)
}

// Pairs returns them. All merchants of one gateway can have the same.
func (p *Ping) Pairs() []ed25519.PrivateKey {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.pairs)
}

func (p *Ping) now() time.Time { return time.Now().Add(-p.Behind).UTC().Truncate(time.Microsecond) }

// change marks a payment as changed now. The gateway's clock never stands still between two changes.
func (p *Ping) change(pay *Payment) {
	now := p.now()
	if !now.After(p.last) {
		now = p.last.Add(time.Microsecond)
	}
	p.last, pay.ChangedAt = now, &now
}

func (p *Ping) next(kind string) string {
	p.number++
	return fmt.Sprintf("%s%06d%s", kind, p.number, strings.ToLower(rand.Text()[:8]))
}

func (p *Ping) must(id string) *Payment {
	pay, ok := p.payments[id]
	if !ok {
		panic("no payment " + id)
	}
	return pay
}

// Get returns a payment as it is now.
func (p *Ping) Get(id string) Payment {
	p.mu.Lock()
	defer p.mu.Unlock()
	return copyOf(p.must(id))
}

func copyOf(pay *Payment) Payment {
	out := *pay
	out.Receipts, out.Unmatched = slices.Clone(pay.Receipts), slices.Clone(pay.Unmatched)
	return out
}

// Asked returns what the merchant sent for a payment.
func (p *Ping) Asked(id string) wire.Order {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked[id]
}

// Calls returns method and path of each call so far.
func (p *Ping) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// IDs returns the ids of all payments, in the order of their creation.
func (p *Ping) IDs() (ids []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id := range p.payments {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return p.payments[a].made - p.payments[b].made })
	return ids
}

// NoWallet makes a receipt one that was not paid from a wallet: it names no payer.
func NoWallet(r *wire.Receipt) { r.Method, r.PayerAddress, r.PayerCheck = "card", nil, nil }

// Played makes a receipt one of a test payment, for which nobody paid.
func Played(r *wire.Receipt) {
	NoWallet(r)
	r.Simulated = new(true)
}

// Pay makes the buyer pay what was asked, from a wallet that is clear, unless a change says
// otherwise. It returns the message about it.
func (p *Ping) Pay(id string, change ...func(*wire.Receipt)) Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	pay := p.must(id)
	price, kind := p.asked[id].Price, "expected"
	switch {
	case len(pay.Receipts) > 0:
		kind = "double"
	case pay.Status == "expired" || pay.Status == "canceled":
		kind = "late"
	default:
		pay.Status = "paid"
	}
	r := wire.Receipt{
		Money: p.money("rcp_"), Kind: kind, Method: "ping", Currency: price.Currency, Quantity: pay.Quantity,
		UnitMinor: price.UnitMinor, PaidMinor: int64(pay.Quantity) * price.UnitMinor, RefundedQuantity: new(0),
	}
	for _, f := range change {
		f(&r)
	}
	pay.Receipts = append(pay.Receipts, r)
	p.change(pay)
	return Event{copyOf(pay)}
}

// PayWrong makes 1.5 GRID arrive, or something else that does not pay for the payment.
func (p *Ping) PayWrong(id string, change ...func(*wire.Unmatched)) Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	pay := p.must(id)
	u := wire.Unmatched{Money: p.money("unm_"), Token: "GRID", TokenDecimals: new(9), TokenAmount: "1500000000"}
	for _, f := range change {
		f(&u)
	}
	pay.Unmatched = append(pay.Unmatched, u)
	p.change(pay)
	return Event{copyOf(pay)}
}

func (p *Ping) money(kind string) wire.Money {
	return wire.Money{
		ID: p.next(kind), ReceivedAt: new(p.now()), ExternalReference: p.next("tx"), Simulated: new(false),
		PayerAddress: new(OtherWallet), PayerCheck: new("clear"),
	}
}

// Checked ends the check of the payer of all money of a payment.
func (p *Ping) Checked(id, result string) Event {
	return p.Change(id, func(pay *Payment) {
		for i := range pay.Receipts {
			pay.Receipts[i].PayerCheck = &result
		}
		for i := range pay.Unmatched {
			pay.Unmatched[i].PayerCheck = &result
		}
	})
}

// Fail is a try to pay that comes to nothing. The payment is open as before, and nobody hears
// of it.
func (p *Ping) Fail(id string) {
	p.Change(id, func(pay *Payment) { pay.Status = "processing" })
	p.Change(id, func(pay *Payment) { pay.Status = "open" })
}

// Expire ends the time of a payment that nobody has paid.
func (p *Ping) Expire(id string) Event {
	return p.Change(id, func(pay *Payment) {
		pay.ExpiresAt = new(p.now().Add(-time.Minute))
		if pay.Status == "open" || pay.Status == "processing" {
			pay.Status = "expired"
		}
	})
}

// Change does anything else to a payment.
func (p *Ping) Change(id string, f func(*Payment)) Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	pay := p.must(id)
	f(pay)
	p.change(pay)
	return Event{copyOf(pay)}
}

// Forget is a gateway that does not know a payment any more. The order that made it makes it
// again, unless entirely says that the order is forgotten too.
func (p *Ping) Forget(id string, entirely bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.payments, id)
	for key, made := range p.byKey {
		if entirely && made.id == id {
			delete(p.byKey, key)
		}
	}
}

// Message writes an event and signs it with every secret and every key, as of now.
func (p *Ping) Message(e Event) (http.Header, []byte) {
	body, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	seen(nil, body, 0, nil)
	return p.Sign(body, time.Now()), body
}

// Sign makes the headers of a message.
func (p *Ping) Sign(body []byte, when time.Time) http.Header {
	id, at := "msg_"+rand.Text(), strconv.FormatInt(when.Unix(), 10)
	var signatures []string
	for _, secret := range p.Secrets {
		key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
		if err != nil {
			panic(err)
		}
		mac := hmac.New(sha256.New, key)
		_, _ = fmt.Fprintf(mac, "%s.%s.%s", id, at, body)
		signatures = append(signatures, "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "%s.%s.%s.%s", p.Endpoint, id, at, body)
	for _, pair := range p.Pairs() {
		signatures = append(signatures, "v2a,"+base64.StdEncoding.EncodeToString(ed25519.Sign(pair, hash.Sum(nil))))
	}
	h := http.Header{}
	h.Set(wire.MessageID, id)
	h.Set(wire.MessageTime, at)
	h.Set(wire.Signature, strings.Join(signatures, " "))
	return h
}

// Instead lets f answer every request from now on, in place of the gateway, when it returns
// true. Nil ends that.
func (p *Ping) Instead(f func(w http.ResponseWriter, r *http.Request) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.instead = f
}

// ServeHTTP is the gateway.
func (p *Ping) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.calls = append(p.calls, r.Method+" "+r.URL.Path)
	instead := p.instead
	p.mu.Unlock()
	if instead != nil && instead(w, r) {
		return
	}
	calls := http.NewServeMux()
	for pattern, f := range map[string]func(r *http.Request, body []byte) (int, any){
		"POST " + wire.Payments: p.create,
		"GET " + wire.Payments:  p.list,
		"GET " + wire.Payment1:  p.read,
		"POST " + wire.Cancel:   p.cancel,
		"GET " + wire.EventKeys: p.eventKeys,
	} {
		calls.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			status, answer := no(http.StatusUnauthorized)
			if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && slices.Contains(p.Tokens, bearer) {
				p.mu.Lock()
				status, answer = f(r, body)
				p.mu.Unlock()
			}
			raw, err := json.Marshal(answer)
			if err != nil {
				panic(err)
			}
			seen(r, body, status, raw)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_, _ = w.Write(raw)
		})
	}
	calls.ServeHTTP(w, r)
}

func no(status int) (int, any) {
	var f wire.Failure
	f.Error.Code, f.Error.Message = "refused", "The stand-in does not do that."
	if status == http.StatusNotFound {
		f.Error.Code = "not_found"
	}
	return status, f
}

func (p *Ping) eventKeys(*http.Request, []byte) (int, any) {
	said := wire.KeySet{EndpointID: p.Endpoint, Keys: []string{}}
	for _, pair := range p.pairs {
		said.Keys = append(said.Keys, "whpk_"+base64.StdEncoding.EncodeToString(pair.Public().(ed25519.PublicKey)))
	}
	return http.StatusOK, said
}

func (p *Ping) create(r *http.Request, body []byte) (int, any) {
	key := r.Header.Get(wire.IdempotencyKey)
	old, known := p.byKey[key]
	if known && old.body != string(body) {
		return no(http.StatusConflict)
	}
	if pay, ok := p.payments[old.id]; ok {
		return http.StatusCreated, copyOf(pay)
	}
	var in wire.Order
	if json.Unmarshal(body, &in) != nil || key == "" || in.Price.Currency != "USD" || in.Price.UnitMinor < 1 ||
		in.Price.UnitMinor > in.Price.ListUnitMinor || in.Quantity < 1 || in.Quantity > 1000 || in.BuyerLabel == "" ||
		!strings.HasPrefix(in.ReturnURL, "https://") && !strings.HasPrefix(in.ReturnURL, "http://localhost:") {
		return no(http.StatusBadRequest)
	}
	id, environment := old.id, "test" // the id of a payment that was forgotten in between
	if !known {
		id = p.next("pay_test_")
	}
	if p.Live {
		id, environment = strings.Replace(id, "_test_", "_", 1), "live"
	}
	pay := &Payment{made: p.number, Receipts: []wire.Receipt{}, Unmatched: []wire.Unmatched{}, Payment: wire.Payment{
		ID: id, Environment: environment, MerchantReference: in.MerchantReference, Status: "open", Quantity: in.Quantity,
		CheckoutURL: p.Checkout + id, ExpiresAt: new(time.Now().UTC().Add(time.Duration(in.ExpiresInSeconds) * time.Second)),
	}}
	if p.PayTo != "" {
		pay.PayTo = new(p.PayTo)
	}
	p.change(pay)
	p.payments[id], p.asked[id], p.byKey[key] = pay, in, struct{ body, id string }{string(body), id}
	return http.StatusCreated, copyOf(pay)
}

func (p *Ping) read(r *http.Request, _ []byte) (int, any) {
	pay, ok := p.payments[r.PathValue("id")]
	if !ok {
		return no(http.StatusNotFound)
	}
	return http.StatusOK, copyOf(pay)
}

func (p *Ping) cancel(r *http.Request, _ []byte) (int, any) {
	pay, ok := p.payments[r.PathValue("id")]
	switch {
	case !ok:
		return no(http.StatusNotFound)
	case pay.Status == "processing" || pay.Status == "paid":
		return no(http.StatusConflict)
	case pay.Status == "open":
		pay.Status = "canceled"
		p.change(pay)
	}
	return http.StatusOK, copyOf(pay)
}

func (p *Ping) list(r *http.Request, _ []byte) (int, any) {
	q := r.URL.Query()
	from, err1 := time.Parse(time.RFC3339Nano, q.Get(wire.ChangedFrom))
	before, err2 := time.Parse(time.RFC3339Nano, q.Get(wire.ChangedBefore))
	if err1 != nil || err2 != nil || time.Since(before) < time.Minute {
		return no(http.StatusBadRequest)
	}
	var found []*Payment
	for _, pay := range p.payments {
		if len(pay.Receipts)+len(pay.Unmatched) > 0 && !pay.ChangedAt.Before(from) && pay.ChangedAt.Before(before) {
			found = append(found, pay)
		}
	}
	slices.SortFunc(found, func(a, b *Payment) int { return a.ChangedAt.Compare(*b.ChangedAt) })
	cursor, page, next := q.Get(wire.Cursor), []json.RawMessage{}, "null"
	if p.Gaps && !strings.HasSuffix(cursor, "+") {
		return http.StatusOK, wire.Page{Payments: &page, NextCursor: json.RawMessage(strconv.Quote(cursor + "+"))}
	}
	skip, _ := strconv.Atoi(strings.TrimSuffix(cursor, "+"))
	found = found[min(skip, len(found)):]
	if len(found) > p.Page {
		found, next = found[:p.Page], strconv.Quote(strconv.Itoa(skip+p.Page))
	}
	for _, pay := range found {
		raw, err := json.Marshal(copyOf(pay))
		if err != nil {
			panic(err)
		}
		page = append(page, raw)
	}
	return http.StatusOK, wire.Page{Payments: &page, NextCursor: json.RawMessage(next)}
}
