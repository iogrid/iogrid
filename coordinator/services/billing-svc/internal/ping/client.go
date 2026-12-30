package ping

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

const (
	callTimeout = 5 * time.Second
	// longestAnswer leaves room for more than 20,000 transfers to one payment: anybody who
	// knows it on the chain can send some.
	longestAnswer = 8 << 20
	// callsAtOnce keeps many long answers at the same moment out of our memory.
	callsAtOnce = 4
	// callsApart is how far two calls to one shop lie apart, whichever replica makes them. It
	// is well below what Ping takes.
	callsApart = 100 * time.Millisecond
	// longestTurn is how long a call waits for its turn. Whoever asked us does not wait for ever.
	longestTurn = 2 * time.Second
	// rest is how long we wait when Ping says that there were too many calls, and not how long.
	rest = 10 * time.Second
)

// pace gives each call to a shop its turn, for all replicas together. The ledger has it.
type pace interface {
	Turn(ctx context.Context, shop int64, order bool, apart, most time.Duration) (wait time.Duration, ok bool, err error)
	Rest(ctx context.Context, shop int64, order bool, wait time.Duration) error
}

// caller makes calls, to whichever shop.
type caller struct {
	http  *http.Client
	slots chan struct{}
	pace  pace
	apart time.Duration
}

func newCaller(p pace) *caller {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxResponseHeaderBytes = 64 << 10
	return &caller{slots: make(chan struct{}, callsAtOnce), pace: p, apart: callsApart, http: &http.Client{
		Transport: t, Timeout: callTimeout,
		// Our key goes to the address of its shop and to no other.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// client calls Ping for one shop and translates the answers.
type client struct {
	*caller
	files
	shop      ledger.Shop
	simulated bool // this installation takes test payments, for which nobody pays
}

// refused is an answer of Ping other than the one that was asked for.
type refused struct {
	status  int
	code    string // Ping's word for it
	message string // and what it says to a person
	order   bool   // it was an order that Ping refused
	after   time.Duration
}

func (r *refused) Error() string {
	text := fmt.Sprintf("ping: answered %d %s", r.status, r.code)
	if r.message != "" {
		text += fmt.Sprintf(" (%q)", r.message)
	}
	return text
}

// final reports whether the same call will not work a little later either, so that a
// person has to look: not when Ping is away or busy.
func (r *refused) final() bool {
	return r.status < 500 && r.status != http.StatusTooManyRequests && r.code != "request_in_progress"
}

// unknown reports whether Ping says that it does not know the payment. A 404 without its word
// for that comes from something in front of Ping, and says nothing about a payment.
func (r *refused) unknown() bool { return r.status == http.StatusNotFound && r.code == "not_found" }

// errNotNow is a call that we did not make, for there are too many already.
var errNotNow = errors.New("ping: too many calls, so this one was not made")

// errNoAnswer is a call that got no answer, or not all of it.
var errNoAnswer = errors.New("ping: no answer")

// kindOf is an error without what can be another one each time, as the port of a connection that
// broke or Ping's words for a person: so that the log can say one trouble once.
func kindOf(err error) string {
	no := (*refused)(nil)
	switch {
	case errors.As(err, &no):
		return fmt.Sprintf("%d %s", no.status, no.code)
	case errors.Is(err, errNoAnswer):
		return errNoAnswer.Error()
	}
	return err.Error()
}

// tooMany reports whether a call failed because there are too many. The next one would, too.
func tooMany(err error) bool {
	no := (*refused)(nil)
	return errors.Is(err, errNotNow) || errors.As(err, &no) && no.status == http.StatusTooManyRequests
}

// nothingMade reports whether an order that failed has surely made no payment.
func nothingMade(err error) bool {
	no := (*refused)(nil)
	return tooMany(err) || errors.As(err, &no) && no.final() && no.status >= 400
}

var (
	codeForm    = regexp.MustCompile(`^[a-z_]{1,40}$`)
	paymentForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)
)

// errTooLong is an answer that nobody reads to its end.
var errTooLong = errors.New("ping: the answer is too long")

// call makes one request with our key, as it stands in the file right now.
func (c *client) call(ctx context.Context, want int, method, path, idempotencyKey, body string) ([]byte, error) {
	key, err := c.key()
	if err != nil {
		return nil, err
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return nil, fmt.Errorf("ping: too many calls at once: %w", ctx.Err())
	}
	order := method == http.MethodPost && path == wire.Payments
	switch wait, ok, err := c.pace.Turn(ctx, c.shop.Number, order, c.apart, longestTurn); {
	case err != nil:
		return nil, err
	case !ok:
		return nil, errNotNow
	case wait > 0:
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, fmt.Errorf("ping: no turn: %w", ctx.Err())
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.shop.Address+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(wire.IdempotencyKey, idempotencyKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoAnswer, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, longestAnswer+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: it stopped: %w", errNoAnswer, err)
	case len(raw) > longestAnswer:
		return nil, errTooLong
	case resp.StatusCode == want:
		return raw, nil
	}
	no := &refused{status: resp.StatusCode, code: "without a code", order: order}
	var said wire.Failure
	if json.Unmarshal(raw, &said) == nil {
		if codeForm.MatchString(said.Error.Code) {
			no.code = said.Error.Code
		}
		no.message = sentence(said.Error.Message, key)
	}
	if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs > 0 {
		no.after = min(time.Duration(secs)*time.Second, time.Hour)
	}
	// A stranger can make us ask for the keys. That is once a minute at most, whatever Ping says to
	// it, and must not stop the orders and the payments of everybody else.
	if tooMany(no) && path != wire.EventKeys {
		if err := c.pace.Rest(ctx, c.shop.Number, order, cmp.Or(no.after, rest)); err != nil {
			return nil, err
		}
	}
	return nil, no
}

// sentence makes a text of Ping fit for our alarms and our log: one line, not long, and never
// one that holds our key.
func sentence(s, key string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsGraphic(r) }), " ")
	if strings.Contains(s, key) {
		return ""
	}
	if r := []rune(s); len(r) > longestSentence {
		s = string(r[:longestSentence]) + "…"
	}
	return s
}

const longestSentence = 300

// payWithin is how long a buyer has to pay, and it is the longest that Ping gives. Who buys with a
// card for the first time types in who he is, and his money takes some minutes more to arrive.
const payWithin = time.Hour

// request writes the body for a top-up: what is bought, how much of it and at which price, and
// not how it is to be paid. The workspace's name stands nowhere in it: Ping takes no personal
// data, and a name often is an e-mail address. The way back says which top-up it was, and
// nothing about how it ended.
func (s Settings) request(t ledger.TopUp) (string, error) {
	raw, err := json.Marshal(wire.Order{
		MerchantReference: t.Reference(),
		Description:       fmt.Sprintf("%d GRID for ioGrid", t.Amount()/ledger.Grid),
		Quantity:          t.Units,
		Price:             wire.Price{Currency: t.Currency, ListUnitMinor: t.UnitPrice, UnitMinor: t.UnitPrice},
		ExpiresInSeconds:  int(payWithin.Seconds()),
		ReturnURL:         s.website + "/customer/billing?workspace=" + t.WorkspaceID.String() + "&topup=" + t.ID.String(),
		BuyerLabel:        Label(t.WorkspaceID),
	})
	return string(raw), err
}

// Label says on Ping's page and on our Billing page which balance a payment is for, in the same
// words, so that a buyer can compare. Never "your": he may send the address to somebody else.
// And never the workspace's name: its owner writes that himself.
func Label(workspace uuid.UUID) string {
	id := strings.ToUpper(workspace.String())
	return "ioGrid balance " + id[:4] + "-" + id[4:8]
}

// create asks for the payment of a top-up. Ping answers the same id with the same payment.
func (c *client) create(ctx context.Context, t ledger.TopUp) (ledger.Payment, error) {
	raw, err := c.call(ctx, http.StatusCreated, http.MethodPost, wire.Payments, t.ID.String(), t.Request)
	if err != nil {
		return ledger.Payment{}, err
	}
	p, units, err := c.payment(raw)
	switch {
	case err != nil:
		return p, err
	case p.Reference != t.Reference():
		return p, &unreadable{p.ID, "it names another top-up than the one that was asked for"}
	case units != t.Units:
		return p, &unreadable{p.ID, "it is for another number of units than was asked for"}
	}
	return p, nil
}

func (c *client) read(ctx context.Context, id string) (ledger.Payment, error) {
	raw, err := c.call(ctx, http.StatusOK, http.MethodGet, strings.Replace(wire.Payment1, "{id}", id, 1), "", "")
	if err != nil {
		return ledger.Payment{}, err
	}
	p, _, err := c.payment(raw)
	if err == nil && p.ID != id {
		return ledger.Payment{}, &unreadable{id, "it is another payment"}
	}
	return p, err
}

func (c *client) cancel(ctx context.Context, id string) (ledger.Payment, error) {
	raw, err := c.call(ctx, http.StatusOK, http.MethodPost, strings.Replace(wire.Cancel, "{id}", id, 1), "", "")
	if err != nil {
		return ledger.Payment{}, err
	}
	p, _, err := c.payment(raw)
	return p, err
}

// changed reads one page of the payments that changed in a period, oldest change first.
// Each one is translated by itself later, so that one that we cannot read hides no other. The
// list ends where there is no next page, and nowhere else: a page may be short, or empty.
func (c *client) changed(ctx context.Context, from, until time.Time, cursor string) (payments []json.RawMessage, next *string, err error) {
	q := url.Values{wire.ChangedFrom: {from.UTC().Format(time.RFC3339Nano)}, wire.ChangedBefore: {until.UTC().Format(time.RFC3339Nano)}}
	if cursor != "" {
		q.Set(wire.Cursor, cursor)
	}
	raw, err := c.call(ctx, http.StatusOK, http.MethodGet, wire.Payments+"?"+q.Encode(), "", "")
	if err != nil {
		return nil, nil, err
	}
	var page wire.Page
	if json.Unmarshal(raw, &page) != nil || page.Payments == nil || json.Unmarshal(page.NextCursor, &next) != nil {
		return nil, nil, &unreadable{"", "it is no list of payments, or does not say whether it goes on"}
	}
	return *page.Payments, next, nil
}

// unreadable is an answer that we do not understand: a person has to look.
type unreadable struct{ payment, why string }

func (u *unreadable) Error() string {
	return fmt.Sprintf("ping: the answer about payment %q is not what we agreed on: %s", u.payment, u.why)
}

const (
	largest       = 1<<53 - 1     // an amount that every program can read
	mostUnits     = math.MaxInt32 // of a receipt: what our table can hold
	longestName   = 200
	longestAmount = 38 // digits
	mostDecimals  = 18
	mostReceipts  = 1000 // of one payment: each of them is its whole price
)

// name reports whether a text of Ping can be stored and shown as the name of something.
func name(s string) bool {
	return s != "" && len(s) <= longestName && !strings.ContainsFunc(s, func(r rune) bool {
		return r == unicode.ReplacementChar || !unicode.IsGraphic(r) || unicode.IsSpace(r)
	})
}

var digits = regexp.MustCompile(`^[0-9]+$`)

// decimals of the currencies whose amounts we can write out for a person. Another one is as
// good, and stands there in its smallest unit.
var decimals = map[string]int{"GRID": 9, "USD": 2}

// payment is the anti-corruption layer: it takes Ping's answer apart, refuses what we cannot
// read, and marks as a fault everything that this version does not know. Fields that we do
// not use may change as they like. It also returns for how many units the payment is.
func (c *client) payment(raw []byte) (ledger.Payment, int, error) {
	var w wire.Payment
	if err := json.Unmarshal(raw, &w); err != nil {
		return ledger.Payment{}, 0, &unreadable{"", "it is no payment"}
	}
	bad := func(why string) (ledger.Payment, int, error) {
		id := w.ID
		if !name(id) {
			id = ""
		}
		return ledger.Payment{}, 0, &unreadable{id, why}
	}
	switch {
	case !paymentForm.MatchString(w.ID):
		return bad("id")
	case !name(w.MerchantReference):
		return bad("merchantReference")
	case !codeForm.MatchString(w.Status):
		return bad("status")
	case w.ChangedAt == nil || w.ExpiresAt == nil:
		return bad("changedAt or expiresAt")
	case w.Receipts == nil || w.Unmatched == nil || len(*w.Receipts) > mostReceipts:
		return bad("receipts or unmatched")
	}
	p := ledger.Payment{
		Shop: c.shop.Number, ID: w.ID, Reference: w.MerchantReference, Status: w.Status, ExpiresAt: *w.ExpiresAt, ChangedAt: *w.ChangedAt,
		OtherWallet: w.PayTo != nil && *w.PayTo != c.shop.Wallet, // it names one only when a wallet can pay it
	}
	test := w.Environment == "test"
	if u, err := url.Parse(w.CheckoutURL); err == nil && safe(u) && test { // nobody pays with real money
		p.PayAt = w.CheckoutURL
	}
	fault := func(m wire.Money) string {
		switch {
		case !test:
			return ledger.OtherEnvironment
		case *m.Simulated && !c.simulated:
			return ledger.Played
		case p.OtherWallet:
			return ledger.OtherWallet
		}
		return ""
	}
	checked := func(check string) bool {
		return slices.Contains([]string{"clear", ledger.Unchecked, ledger.Restricted}, check)
	}

	ids := map[string]bool{} // each entry is stored once by its id: an answer that has one twice would stop the whole list
	for _, r := range *w.Receipts {
		m, ok := money(r.Money)
		if ids[r.ID] {
			return bad("one id twice")
		}
		ids[r.ID] = true
		if !ok || !name(r.Currency) || r.PaidMinor < 0 || r.RefundedQuantity == nil {
			return bad("a receipt")
		}
		// Not paid from a wallet, so there is nobody to check. From a wallet only "clear" is credit.
		if r.Method != "" && r.Method != "ping" && r.PayerCheck == nil && r.PayerAddress == nil {
			m.Check = ledger.NoPayer
		}
		m.Receipt, m.Token, m.Decimals, m.Amount = true, r.Currency, decimals[r.Currency], strconv.FormatInt(r.PaidMinor, 10)
		// How many units it pays for decides about credit, so its numbers have to agree.
		sound := r.Quantity >= 1 && r.Quantity <= mostUnits && r.UnitMinor >= 1 && r.UnitMinor <= largest &&
			r.PaidMinor%r.UnitMinor == 0 && r.PaidMinor/r.UnitMinor == int64(r.Quantity) && // multiplied, a large one could overflow
			slices.Contains([]string{"expected", "late", "double"}, r.Kind)
		if sound {
			m.Quantity, m.UnitPrice, m.Kind = r.Quantity, r.UnitMinor, r.Kind
		}
		m.Fault = fault(r.Money)
		switch {
		case m.Fault == ledger.Played && sound && *r.RefundedQuantity > 0 && *r.RefundedQuantity <= r.Quantity:
			m.GivenBack = *r.RefundedQuantity // it can be credit from before test payments were switched off
		case m.Fault != "":
		case !sound, m.Check != ledger.NoPayer && !checked(m.Check), *r.RefundedQuantity < 0, *r.RefundedQuantity > r.Quantity:
			m.Fault = ledger.UnknownValue
		case *r.RefundedQuantity != 0:
			m.Fault, m.GivenBack = ledger.SentBackAtPing, *r.RefundedQuantity
		}
		p.Money = append(p.Money, m)
	}
	for _, u := range *w.Unmatched {
		m, ok := money(u.Money)
		if ids[u.ID] {
			return bad("one id twice")
		}
		ids[u.ID] = true
		if !ok || !name(u.Token) || u.TokenDecimals == nil || *u.TokenDecimals < 0 || *u.TokenDecimals > mostDecimals ||
			!digits.MatchString(u.TokenAmount) || len(u.TokenAmount) > longestAmount {
			return bad("unmatched money")
		}
		m.Token, m.Decimals, m.Amount = u.Token, *u.TokenDecimals, cmp.Or(strings.TrimLeft(u.TokenAmount, "0"), "0")
		if m.Fault = fault(u.Money); m.Fault == "" && !checked(m.Check) {
			m.Fault = ledger.UnknownValue
		}
		p.Money = append(p.Money, m)
	}
	return p, w.Quantity, nil
}

func money(w wire.Money) (ledger.Money, bool) {
	if !name(w.ID) || !name(w.ExternalReference) || w.ReceivedAt == nil || w.Simulated == nil ||
		(w.PayerCheck != nil && !name(*w.PayerCheck)) || (w.PayerAddress != nil && !name(*w.PayerAddress)) {
		return ledger.Money{}, false
	}
	m := ledger.Money{ID: w.ID, Outside: w.ExternalReference, Check: "missing", ReceivedAt: *w.ReceivedAt, Simulated: *w.Simulated}
	if w.PayerCheck != nil && *w.PayerCheck != ledger.NoPayer { // our own word for no check at all
		m.Check = *w.PayerCheck
	}
	if w.PayerAddress != nil {
		m.Payer = *w.PayerAddress
	}
	return m, true
}
