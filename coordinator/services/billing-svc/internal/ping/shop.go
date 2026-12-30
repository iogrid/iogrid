package ping

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// NotConnected is the code of a refusal while there is no connection to Ping.
const NotConnected = "not_connected"

var notConnected = &ledger.Refusal{Code: NotConnected, Message: "this installation is not connected to Ping"}

// Shop sells tokens through Ping, and looks after what was sold: also at an older shop, as
// long as its files are there.
type Shop struct {
	settings Settings
	caller   *caller
	ledger   *ledger.Ledger
	log      *slog.Logger
	now      func() time.Time
	keys     keyring      // of Ping, that its messages are signed with
	refused  atomic.Int64 // messages with a wrong signature since the last line in the log
}

func NewShop(s Settings, l *ledger.Ledger, log *slog.Logger) *Shop {
	return &Shop{settings: s, caller: newCaller(l), ledger: l, log: log, now: time.Now}
}

func (s *Shop) at(shop ledger.Shop) *client {
	return &client{caller: s.caller, files: s.settings.filesOf(shop), shop: shop, simulated: s.settings.simulated}
}

// here is the shop that the settings name.
func (s *Shop) here() ledger.Shop {
	return ledger.Shop{Address: s.settings.address, Wallet: s.settings.wallet}
}

// shops returns all shops that we ever had, and the one that the settings name as soon as we
// can ask it something.
func (s *Shop) shops(ctx context.Context) ([]ledger.Shop, error) {
	if s.askable() {
		if _, err := s.ledger.ShopAt(ctx, s.settings.address, s.settings.wallet); err != nil {
			return nil, err
		}
	}
	shops, err := s.ledger.Shops(ctx)
	if err == nil {
		s.keys.know(shops, s.now())
	}
	return shops, err
}

// askable reports whether we can ask the shop that the settings name.
func (s *Shop) askable() bool {
	_, noKey := s.settings.filesOf(s.here()).key()
	return len(s.settings.missing()) == 0 && noKey == nil
}

// works reports whether we can ask a shop, and check its messages in one of the two ways: with
// a secret in our file, or with the keys that it has told us. Before its first answer nobody is
// sent to pay there, unless we have the secret.
func (s *Shop) works(shop ledger.Shop) bool {
	f := s.settings.filesOf(shop)
	if _, noKey := f.key(); noKey != nil {
		return false
	}
	_, noSecret := f.secrets()
	by := s.keys.of(shop)
	return noSecret == nil || by != nil && by.held.Load() != nil
}

func (s *Shop) connected() bool { return len(s.settings.missing()) == 0 && s.works(s.here()) }

// broken reports whether this installation is to sell and cannot: the settings name a shop,
// and something else is missing or wrong.
func (s *Shop) broken() bool { return s.settings.named() && !s.connected() }

// faults names what somebody has to bring or to put right for the shop that the settings name.
func (s *Shop) faults() []string {
	return append(s.settings.missing(), s.settings.filesOf(s.here()).missing()...)
}

// missing names all that is not as it should be: also what only Ping can bring.
func (s *Shop) missing() []string {
	missing := s.faults()
	if s.askable() && !s.connected() {
		missing = append(missing, "the keys that Ping signs its messages with, which it has not told us yet")
	}
	return missing
}

// Offer reports whether a workspace can buy tokens here and now: every one can, unless its
// account is frozen. If not, broken says that it could if the connection to Ping were
// complete: the settings name a shop, and something else is missing or wrong.
func (s *Shop) Offer(ctx context.Context, workspace uuid.UUID) (sells, broken bool, err error) {
	sells, broken = s.connected(), s.broken()
	if !sells && !broken {
		return false, false, nil
	}
	frozen, err := s.ledger.Frozen(ctx, workspace)
	may := !frozen && err == nil
	return sells && may, broken && may, err
}

// Test reports whether this installation takes test payments, for which nobody is charged.
func (s *Shop) Test() bool { return s.settings.simulated }

// Payable reports whether somebody may be sent to pay a top-up: we can hear and ask what
// becomes of it.
func (s *Shop) Payable(t ledger.TopUp) bool { return s.works(t.Shop) }

// Buy orders a top-up and returns it with the address where the buyer pays. The same id
// again is the same top-up and the same payment, so a call that got no answer is repeated.
func (s *Shop) Buy(ctx context.Context, id, workspace uuid.UUID, units int, who string) (ledger.TopUp, error) {
	t := ledger.TopUp{ID: id, WorkspaceID: workspace, Units: units, UnitAmount: ledger.UnitAmount, Who: who}
	if !s.connected() {
		return t, notConnected
	}
	price, err := s.ledger.TokenPrice(ctx)
	if err != nil {
		return t, err
	}
	t.Currency, t.UnitPrice = price.Currency, price.Unit
	if t.Request, err = s.settings.request(t); err != nil {
		return t, err
	}
	if t.Shop, err = s.ledger.ShopAt(ctx, s.settings.address, s.settings.wallet); err != nil {
		return t, err
	}
	// The row comes first, with the very body that Ping gets: a reservation. If we stop
	// between here and Ping's answer, nothing is lost but an order that nobody can pay.
	if t, err = s.ledger.OrderTopUp(ctx, t); err != nil || t.PaymentID != "" {
		return t, err
	}
	c := s.at(t.Shop)
	p, err := c.create(ctx, t)
	if err != nil {
		if nothingMade(err) {
			if err := s.ledger.NotMade(ctx, t.ID); err != nil {
				return t, err
			}
		}
		if s.report(ctx, err) {
			return t, &ledger.Refusal{Code: ledger.NotPossible, Message: "Buying tokens is not possible right now. Nothing was charged, and we know about it. Try another amount, or come back later."}
		}
		return t, err
	}
	got, err := s.take(ctx, c, p)
	switch {
	case err != nil:
		return t, err
	case got == nil || got.PayAt == "": // no payment that anybody can pay
		s.report(ctx, &unreadable{p.ID, "it has no address to pay at, or is not from the test environment"})
		fallthrough
	case got.OtherWallet:
		return t, &ledger.Refusal{Code: ledger.NotPossible, Message: "The payment service's answer was not right, so nobody may pay it. Nothing was charged, and we know about it."}
	}
	return *got, nil
}

// Returned reads the payment of a buyer who is back on our page. That he is back says nothing
// about it, and the message can be behind him or lost. Without an answer the page shows what
// we knew before, and asks again.
func (s *Shop) Returned(ctx context.Context, workspace, id uuid.UUID) {
	t, err := s.ledger.Returned(ctx, workspace, id)
	if err == nil && t != nil {
		_, err = s.look(ctx, s.at(t.Shop), t.PaymentID)
	}
	if err != nil {
		s.log.Warn("the payment of a buyer who came back was not read", slog.String("topup", id.String()), slog.String("error", err.Error()))
	}
}

// Cancel gives up an order that nobody has paid, and reports whether it is given up now. It is
// done at Ping, so that nobody pays it by mistake. Ping says no when somebody is just paying: we
// read what became of it. Money that comes in after all counts, as for an order whose time is over.
func (s *Shop) Cancel(ctx context.Context, workspace, id uuid.UUID) (bool, error) {
	list, err := s.ledger.TopUps(ctx, workspace)
	i := slices.IndexFunc(list, func(t ledger.TopUp) bool { return t.ID == id })
	if err != nil || i < 0 {
		return false, err
	}
	t := list[i]
	if t.Status != "open" {
		return t.State() == "given_up", nil
	}
	c := s.at(t.Shop)
	p, err := c.cancel(ctx, t.PaymentID)
	if no := (*refused)(nil); errors.As(err, &no) && (no.status == http.StatusConflict || no.unknown()) {
		p, err = s.look(ctx, c, t.PaymentID)
	} else {
		err = s.heardOf(ctx, c, p, err)
	}
	return err == nil && p.Status == "canceled", err
}

// take gives the ledger what Ping says, and cancels a payment that nobody may pay.
func (s *Shop) take(ctx context.Context, c *client, p ledger.Payment) (*ledger.TopUp, error) {
	t, err := s.ledger.Take(ctx, p)
	if err != nil || t == nil || !t.OtherWallet || p.Status != "open" {
		return t, err
	}
	canceled, err := c.cancel(ctx, p.ID)
	if err != nil { // Run tries again
		s.log.Warn("a payment to a wallet that is not ours was not cancelled", slog.String("payment", p.ID), slog.String("error", err.Error()))
		return t, nil
	}
	return s.ledger.Take(ctx, canceled)
}

// Event takes a message from Ping, byte for byte as it arrived. It is only a sign that
// something changed: what counts is the payment that we then read with our own key. An
// error means that Ping has to send the message again.
func (s *Shop) Event(ctx context.Context, header http.Header, body []byte) error {
	sets, err := s.settings.sets()
	if err != nil {
		return err
	}
	if len(sets) == 0 {
		return notConnected
	}
	var from func(ledger.Shop) bool
	m, err := opened(header, body, s.now())
	if err == nil {
		from, err = s.whose(ctx, m, sets)
	}
	if err == nil {
		return s.heard(ctx, from, body)
	}
	if errors.Is(err, ErrNotFromPing) {
		s.refused.Add(1)
	}
	return err
}

// whose finds the shops that a message can be from: those whose secret or whose key signed it.
// Two shops may have the same ones, when only the address has changed. First it looks at what we
// have, so that nobody is asked about a good message. The error is ErrNotFromPing when we can
// tell that it is from none, and another one when we cannot.
func (s *Shop) whose(ctx context.Context, m *message, sets []files) (from func(ledger.Shop) bool, err error) {
	var good []files
	said := map[files][]error{}
	for _, f := range sets {
		if err := f.signed(m); err != nil {
			said[f] = append(said[f], err)
		} else {
			good = append(good, f)
		}
	}
	numbers := s.fits(m, sets)
	if len(good)+len(numbers) == 0 && len(m.v2a) > 0 {
		for f, err := range s.askAll(ctx, sets) {
			said[f] = append(said[f], err)
		}
		numbers = s.fits(m, sets)
	}
	if len(good)+len(numbers) > 0 {
		return func(shop ledger.Shop) bool {
			return slices.Contains(good, s.settings.filesOf(shop)) || slices.Contains(numbers, shop.Number)
		}, nil
	}
	for _, f := range sets {
		if slices.ContainsFunc(said[f], func(err error) bool { return errors.Is(err, ErrNotFromPing) }) {
			continue // one of the two ways is sure
		}
		for _, err := range said[f] {
			if !errors.Is(err, errNoWay) { // it may be good, and we cannot tell
				return nil, err
			}
		}
	}
	return nil, ErrNotFromPing
}

// heard looks at the payment that a good message is about, at the shop that signed it. When
// that can be more than one, it is the shop where the payment was opened.
func (s *Shop) heard(ctx context.Context, from func(ledger.Shop) bool, body []byte) error {
	id := about(body)
	if id == "" { // a kind of message that is not there today
		s.log.Info("a message of Ping is about no payment")
		return nil
	}
	shops, err := s.shops(ctx)
	if err != nil {
		return err
	}
	shops = slices.DeleteFunc(shops, func(shop ledger.Shop) bool { return !from(shop) })
	if len(shops) == 0 {
		return notConnected
	}
	var numbers []int64
	for _, shop := range shops {
		numbers = append(numbers, shop.Number)
	}
	t, err := s.ledger.TopUpOf(ctx, id, numbers...)
	if err != nil {
		return err
	}
	shop := shops[0]
	if t != nil {
		shop = t.Shop
	}
	_, err = s.look(ctx, s.at(shop), id)
	return err
}

// look reads a payment at its shop and gives it to the ledger.
func (s *Shop) look(ctx context.Context, c *client, payment string) (ledger.Payment, error) {
	p, err := c.read(ctx, payment)
	if no := (*refused)(nil); errors.As(err, &no) && no.unknown() {
		p, err = s.gone(ctx, c, payment)
	}
	return p, s.heardOf(ctx, c, p, err)
}

// heardOf gives an answer to the ledger, or reports why there is none.
func (s *Shop) heardOf(ctx context.Context, c *client, p ledger.Payment, err error) error {
	if err != nil {
		s.report(ctx, err)
		return err
	}
	_, err = s.take(ctx, c, p)
	return err
}

// gone is about a payment that its shop does not know. When it is one of ours, the same
// order may bring it back. We try that once.
func (s *Shop) gone(ctx context.Context, c *client, payment string) (ledger.Payment, error) {
	lost := ledger.Payment{Shop: c.shop.Number, ID: payment, Absent: true}
	t, err := s.ledger.TopUpOf(ctx, payment, c.shop.Number)
	if err != nil || t == nil {
		return lost, err
	}
	lost.Reference = t.Reference()
	if t.Lost && !t.Again {
		return lost, nil
	}
	p, err := s.repeat(ctx, c, *t)
	if no := (*refused)(nil); errors.As(err, &no) && no.final() { // Ping does not know it, and does not make it again
		s.report(ctx, err)
		return lost, nil
	}
	return p, err
}

// repeat sends the order of a top-up once more, word for word. A shop that knows it answers
// with the same payment, and so can one that has lost it. A new payment is no help, and is
// cancelled: nobody gets its address.
func (s *Shop) repeat(ctx context.Context, c *client, t ledger.TopUp) (ledger.Payment, error) {
	p, err := c.create(ctx, t)
	if err != nil || p.ID == t.PaymentID {
		return p, err
	}
	if _, err := c.cancel(ctx, p.ID); err != nil {
		s.log.Warn("a payment that nobody needs was not cancelled", slog.String("payment", p.ID), slog.String("error", err.Error()))
	}
	if p.OtherWallet || p.PayAt == "" { // the shop of this payment was never asked
		return p, &unreadable{t.PaymentID, "our key opens another shop, with another wallet or for real money"}
	}
	return ledger.Payment{Shop: c.shop.Number, ID: t.PaymentID, Reference: t.Reference(), Absent: true, Instead: p.ID}, nil
}

// report raises an alarm for an answer that a person has to look at, one a day for each
// kind, and says whether it was one. Ping being away or busy is none.
func (s *Shop) report(ctx context.Context, err error) bool {
	var what string
	text := "Something is wrong between us and Ping, and credit may be missing until it is right: "
	var odd *unreadable
	var bad *badKeys
	var no *refused
	switch {
	case errors.As(err, &odd):
		what = cmp.Or(odd.payment, "a list")
	case errors.As(err, &bad):
		what = "the keys of its messages"
	case errors.Is(err, errTooLong):
		what = "too long"
	case errors.As(err, &no) && no.final():
		what = fmt.Sprintf("%d %s", no.status, no.code)
		if no.order {
			what += " order"
			text = "Ping did not take an order of ours. When it is about the amount, only that customer is stopped, else nobody can buy tokens until it is right. To order the same once more does not help, ask Ping: "
		}
	default:
		return false
	}
	s.raise(ctx, "ping_answer", what, text+err.Error()+".")
	return true
}

// raise makes an alarm that comes back every day until its reason is gone.
func (s *Shop) raise(ctx context.Context, kind, what, text string) {
	if err := s.ledger.Raise(ctx, kind, s.now().UTC().Format(time.DateOnly)+" "+what, text); err != nil {
		s.log.Error("an alarm could not be raised", slog.String("error", err.Error()), slog.String("alarm", text))
	}
}

// Run looks after what no message tells us, now and once a minute: top-ups whose time is
// over, orders that have to be repeated, and once a day everything that changed at Ping.
// Every replica does it; the database gives each piece of work to one.
func (s *Shop) Run(ctx context.Context) {
	said := "nothing"
	for tick := time.NewTicker(time.Minute); ; {
		s.hear(ctx)
		said = s.say(ctx, said)
		if err := s.round(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("not everything could be compared with Ping", slog.String("error", err.Error()))
		}
		if n := s.refused.Swap(0); n > 0 {
			s.log.Warn("messages to the address of Ping's messages were refused, for their signature or their time was wrong. When they are Ping's, our clock is wrong, or Ping signs with a key that it does not tell us",
				slog.Int64("messages", n))
		}
		select {
		case <-ctx.Done():
			tick.Stop()
			return
		case <-tick.C:
		}
	}
}

// say writes to the log how the connection to Ping is, when that is something else than said,
// and returns it. Where nothing is missing, Ping is asked for what changed within a minute, once
// a minute until it answers: so a wrong key shows now and not with the first buyer.
func (s *Shop) say(ctx context.Context, said string) string {
	now := strings.Join(s.missing(), ", ")
	if now == said {
		return now
	}
	if !s.connected() {
		s.log.Info("not connected to Ping: no tokens can be bought, everything else goes on", slog.String("missing", now))
		return now
	}
	shop, err := s.ledger.ShopAt(ctx, s.settings.address, s.settings.wallet)
	if err == nil {
		until := s.now().Add(-2 * time.Minute)
		_, _, err = s.at(shop).changed(ctx, until.Add(-time.Minute), until, "")
	}
	switch {
	case err == nil && now == "":
		s.log.Info("connected to Ping: tokens can be bought")
		return now
	case err == nil: // the keys of Ping do without the file that is wrong
		s.log.Warn("connected to Ping: tokens can be bought, but something of it is wrong", slog.String("missing", now))
		return now
	}
	if now = kindOf(err); now != said && ctx.Err() == nil {
		s.report(ctx, err)
		s.log.Warn("connected to Ping, and it does not answer as it should: tokens cannot be bought until it does", slog.String("error", err.Error()))
	}
	return now
}

// round looks after every shop that we ever had, each by itself: one that is away holds up no other.
func (s *Shop) round(ctx context.Context) error {
	// What a person can bring is an alarm at once. That Ping is away is one when it lasts, and what
	// else is wrong with its answer about its keys, report has said.
	lacks := s.faults()
	if by := s.keys.of(s.here()); by != nil && s.now().Sub(by.since) >= keysMissed {
		lacks = s.missing()
	}
	if s.broken() && len(lacks) > 0 { // the page of the customers says that we know about it
		s.raise(ctx, "ping_broken", "", "Nobody can buy tokens, for the connection to Ping lacks: "+strings.Join(lacks, ", ")+".")
	}
	here := s.here()
	shops, err := s.shops(ctx)
	if err != nil {
		return err
	}
	bad := make([]error, len(shops))
	var all sync.WaitGroup
	for i, shop := range shops {
		all.Go(func() { bad[i] = s.lookAfter(ctx, shop, here) })
	}
	all.Wait()
	return errors.Join(bad...)
}

func (s *Shop) lookAfter(ctx context.Context, shop, here ledger.Shop) error {
	c := s.at(shop)
	current := shop.Address == here.Address && shop.Wallet == here.Wallet
	_, noKey := c.key()
	var bad []error
	if noKey == nil { // also when nothing can check the messages: we can ask
		if by := s.keys.of(shop); by != nil {
			s.keep(ctx, by)
		}
		bad = append(bad, s.finish(ctx, c), s.compare(ctx, c))
	}
	if noKey == nil || current {
		bad = append(bad, s.ledger.ListIsLate(ctx, shop.Number))
	}
	lacks := strings.Join(c.missing(), ", ")
	if lacks != "" && s.works(shop) { // only the secret is wrong, and the keys do without it
		s.raise(ctx, "ping_broken", fmt.Sprintf("secret %d", shop.Number), "Something is wrong, and nobody waits for it: the connection to the shop at "+shop.Address+" with the wallet "+shop.Wallet+
			" lacks: "+lacks+". Its messages are checked with Ping's public keys instead. Put the right secret into the file, or take the file away.")
		lacks = ""
	}
	bad = append(bad, s.ledger.Unread(ctx, shop.Number, lacks))
	if !current && here.Address != "" && here.Wallet != "" {
		bad = append(bad, s.ledger.ShopChanged(ctx, shop, here, fmt.Sprintf(
			"That needs the key of the old shop in IOGRID_PING_DIR, under the name %s, and its secret under the name %s if it has one. Leave them there for a month: money can still arrive late.", c.token, c.events)))
	}
	return errors.Join(bad...)
}

// finish reads the payments that no message will tell us about, those whose time is over, for
// a list does not name the ones that nobody paid. And it repeats the orders that an operator
// has marked after Ping lost payments.
func (s *Shop) finish(ctx context.Context, c *client) error {
	return errors.Join(
		s.each(ctx, c, s.ledger.Unfinished, func(t ledger.TopUp) error {
			p, err := s.look(ctx, c, t.PaymentID)
			if err == nil {
				s.unheard(ctx, t, p)
			}
			return err
		}),
		s.each(ctx, c, s.ledger.ToRepeat, func(t ledger.TopUp) error {
			p, err := s.repeat(ctx, c, t)
			return s.heardOf(ctx, c, p, err)
		}))
}

// eachRound is how many payments one round looks at: as many as a minute has room for. A shop
// can have thousands that are open, and each is read twice within a quarter of an hour.
const eachRound = int(time.Minute / callsApart)

// each works through the top-ups that are due, and stops after three without an answer: Ping is
// away or has enough of us.
func (s *Shop) each(ctx context.Context, c *client, next func(context.Context, int64) (*ledger.TopUp, error), do func(ledger.TopUp) error) error {
	var bad []error
	for range eachRound {
		t, err := next(ctx, c.shop.Number)
		if err != nil || t == nil {
			return errors.Join(append(bad, err)...)
		}
		if err := do(*t); err != nil {
			bad = append(bad, err)
			if len(bad) == 3 {
				break
			}
		}
	}
	return errors.Join(bad...)
}

// unheard raises an alarm when we found money by asking that a message should have told us about.
func (s *Shop) unheard(ctx context.Context, before ledger.TopUp, p ledger.Payment) {
	if before.Status == "paid" || !slices.ContainsFunc(p.Money, func(m ledger.Money) bool { return m.Receipt && s.now().Sub(m.ReceivedAt) > 10*time.Minute }) {
		return
	}
	s.raise(ctx, "ping_no_message", "", "Payment "+p.ID+" was paid, and no message of Ping told us in time: we found it by asking. "+
		"Either Ping's messages do not reach us, or we refuse them: the log of billing-svc counts those. Credit comes late until that is right.")
}

// compare reads Ping's list of the payments that changed since the last time, once a day.
// It finds the money whose message never reached us.
func (s *Shop) compare(ctx context.Context, c *client) error {
	ctx, cancel := context.WithTimeout(ctx, 9*time.Minute) // less than ListDue gives
	defer cancel()
	from, until, due, err := s.ledger.ListDue(ctx, c.shop.Number)
	if err != nil || !due {
		return err
	}
	r := reader{shop: s, client: c, saves: true}
	if err := r.read(ctx, from, until); err != nil { // it goes on where it stopped, in ten minutes
		s.report(ctx, err)
		return errors.Join(append(r.odd, err)...)
	}
	if len(r.odd) > 0 {
		return errors.Join(append(r.odd, s.ledger.ListRest(ctx, c.shop.Number))...)
	}
	return s.ledger.ListRead(ctx, c.shop.Number, until, true)
}

// reader goes through a list of changed payments, page by page, the oldest change first. It
// remembers in the database how far it came. What it cannot read hides nothing behind it, but
// the list is not remembered as read past that: it is read again until this version, or the
// next, understands it.
type reader struct {
	shop   *Shop
	client *client
	odd    []error
	saves  bool
}

func (r *reader) stumble(ctx context.Context, err error) {
	r.shop.report(ctx, err)
	r.odd, r.saves = append(r.odd, err), false
}

func (r *reader) read(ctx context.Context, from, until time.Time) error {
	reached := from
	var seen []string
	for cursor := ""; ; {
		payments, next, err := r.client.changed(ctx, from, until, cursor)
		if errors.Is(err, errTooLong) {
			// Somebody sent so much to one payment that nobody can read it. Two halves of the
			// time find out which one it is, and everybody else's is read.
			half := until.Sub(reached) / 2
			if half < time.Millisecond {
				r.stumble(ctx, &unreadable{"", "what changed at " + reached.UTC().Format(time.RFC3339Nano) + " is too long to read"})
				return nil
			}
			if err := r.read(ctx, reached, reached.Add(half)); err != nil {
				return err
			}
			return r.read(ctx, reached.Add(half), until)
		}
		if err != nil {
			return err
		}
		for _, raw := range payments {
			p, _, err := r.client.payment(raw)
			if err != nil {
				r.stumble(ctx, err)
				continue
			}
			if _, err := r.shop.take(ctx, r.client, p); err != nil {
				return err
			}
			if p.ChangedAt.Before(reached) { // not in order: then only the end counts
				r.saves = false
			} else {
				reached = p.ChangedAt
			}
		}
		if r.saves {
			if err := r.shop.ledger.ListRead(ctx, r.client.shop.Number, reached, false); err != nil {
				return err
			}
		}
		if next == nil {
			return nil
		}
		seen = append(seen, cursor)
		if slices.Contains(seen, *next) || len(seen) > 10_000 {
			return &unreadable{"", "the list does not end"}
		}
		cursor = *next
	}
}

// RetryAfter returns after how many seconds a call that failed may be repeated.
func RetryAfter(err error) int {
	if no := (*refused)(nil); errors.As(err, &no) && no.after > 0 {
		return int(no.after / time.Second)
	}
	return 10
}
