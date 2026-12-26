package ledger

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Why money is no credit by itself. The operator's page and the alarms explain each one.
const (
	Unchecked        = "unchecked" // the only one that ends without a person
	Restricted       = "restricted"
	UnknownTopUp     = "unknown_topup"
	WrongAmount      = "wrong_amount"
	WrongPrice       = "wrong_price"
	WrongMoney       = "wrong_money"
	Small            = "small"
	OtherWallet      = "other_wallet"
	OtherEnvironment = "other_environment"
	Played           = "played"
	SentBackAtPing   = "refunded"
	SameTransaction  = "same_transaction"
	Changed          = "changed"
	UnknownValue     = "unknown_value"
)

var whyText = map[string]string{
	Unchecked:        "It is added or comes back here by itself.",
	Restricted:       "Ping's check of the payer says restricted. Give no credit and send nothing back. Ask Ping.",
	UnknownTopUp:     "We know no top-up for it. Look for the workspace in the reference and book it there.",
	WrongAmount:      "It pays for another number of GRID than the top-up asks for. Compare the two, then book what was paid.",
	WrongPrice:       "It was not paid at the price of the top-up. Ask Ping, then close it and give what the buyer should have as a grant.",
	WrongMoney:       "It does not pay for the payment: it is another amount than the price, or Ping could not tell whom it is for. Send it back by hand, once.",
	Small:            "It is not the price, or in another token, so it pays for nothing. Send it back by hand, once, or close it.",
	OtherWallet:      "The payment names a wallet that is not ours. Ask Ping before anything else.",
	OtherEnvironment: "It is not from the test environment. Only test money is taken.",
	Played:           "It is a test payment: nobody paid. This installation takes none of those (IOGRID_PING_SIMULATED).",
	SentBackAtPing:   "Ping says that it was given back, as a whole or in part. If a part is left for the buyer, give it as a grant.",
	SameTransaction:  "Money of the same transaction is credit, or it was sent back or closed before, through Ping or by hand. This may be the same money under a second number: look at the transaction on the chain before anything else.",
	Changed:          "Ping says something else about it than before. Ask Ping.",
	UnknownValue:     "Ping says something about it that this version does not know.",
}

// playedWrong stands in place of WrongMoney for a test payment: no money came, so none goes back.
const playedWrong = "It is a test payment and does not pay for the order, for it is another amount than the price. Nobody paid, so nothing goes back. Close it."

// reason is whyText, but for a test payment it never asks anybody to send money back.
func reason(why string, simulated bool) string {
	if simulated && why == WrongMoney {
		return playedWrong
	}
	return whyText[why]
}

// stillChecked stands before the reason as long as nobody may do anything about it.
const stillChecked = "Ping still checks the payer: give nothing and send nothing back yet. "

// byPing is who does what no person has done.
const byPing = "ping"

// bookable are the reasons that a person can overrule: the money is here and is clear.
var bookable = map[string]bool{UnknownTopUp: true, WrongAmount: true}

// NoPayer is the check of a receipt that names no wallet: there is nobody whom Ping could check.
const NoPayer = "none"

// cleared reports whether the check of the payer is over and says clear, or there is nobody to
// check.
func cleared(check string) bool { return check == "clear" || check == NoPayer }

// marked puts the mark of a test payment before what an entry of the ledger says.
func marked(simulated bool, why string) string {
	if simulated {
		return "test credit, nobody paid: " + why
	}
	return why
}

// Payment is what Ping says about one payment, in our words.
type Payment struct {
	Shop                 int64 // where we asked
	ID, Reference        string
	Status               string
	PayAt                string // where the buyer pays
	ExpiresAt, ChangedAt time.Time
	OtherWallet          bool // its money goes to a wallet that is not ours
	Money                []Money

	// Absent: the shop does not know this payment. Then only Shop, ID, Reference and Instead
	// are set, the last one when the same order made another payment there.
	Absent  bool
	Instead string
}

// Money is a receipt of a payment, or money that pays for nothing.
type Money struct {
	ID         string
	Receipt    bool
	Token      string // or the currency
	Decimals   int
	Amount     string // a whole number of its smallest unit
	Quantity   int    // of a receipt: for how many units,
	UnitPrice  int64  // at what price for one, in the smallest unit of Token,
	Kind       string // and whether it was expected, late or double
	Simulated  bool   // a test payment: nobody paid
	GivenBack  int    // how many units of a receipt Ping has given back
	Outside    string // the number of the transfer outside Ping, as on the chain
	Payer      string
	Check      string // clear, unchecked or restricted, or NoPayer
	ReceivedAt time.Time
	Fault      string // why it is no credit, whatever the top-up says
}

// small reports whether this is one of the transfers that are counted in a line: it pays for
// nothing, and it is less than the price or not even in GRID. A test payment never is: a line
// is about money that lies in our wallet, and a person sends it back.
func (m Money) small(price int64) bool {
	if m.Receipt || m.Simulated || m.Fault != "" && m.Fault != UnknownValue {
		return false
	}
	return m.Token != "GRID" || m.Decimals != 9 || number(m.Amount).Cmp(big.NewInt(price)) < 0
}

// number reads a text of digits. Anything else is 0.
func number(digits string) *big.Int {
	n, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return new(big.Int)
	}
	return n
}

// Take writes down what Ping says about a payment. A receipt for a top-up that we know, for its
// number of units and its price, with a payer who is clear or none to check, becomes credit, once per
// receipt: also a second one for the same top-up, and also when one transaction holds several.
// How much credit that is says our own order, and nothing that Ping sends. After that it stays
// credit, whatever Ping says later, but for what Ping has given back. The same payment may come
// any number of times, at once and in any order. Take returns the top-up, or nil when we know none.
func (l *Ledger) Take(ctx context.Context, p Payment) (*TopUp, error) {
	workspace, topup, _ := ParseReference(p.Reference)
	rows, err := l.pool.Query(ctx, `
		SELECT workspace_id FROM topup WHERE id = $1 AND workspace_id = $2 AND shop = $3 AND payment_id IN ('', $4)
		 UNION SELECT workspace_id FROM ping_money WHERE shop = $3 AND payment_id = $4 AND state = 'booked'`, topup, workspace, p.Shop, p.ID)
	if err != nil {
		return nil, err
	}
	spaces, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	for err == nil {
		var t *TopUp
		err = pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) (err error) {
			t, err = take(ctx, tx, p, spaces)
			return err
		})
		more := (*otherAccount)(nil) // a person has booked a receipt there just now
		if !errors.As(err, &more) {
			return t, err
		}
		spaces, err = append(spaces, more.workspace), nil
	}
	return nil, err
}

// otherAccount is an account that a payment touches and that is not locked.
type otherAccount struct{ workspace uuid.UUID }

func (o *otherAccount) Error() string {
	return "ledger: the account of " + o.workspace.String() + " is not locked"
}

// lock lets one at a time do what has this name.
func lock(ctx context.Context, tx pgx.Tx, name string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 868))`, name)
	return err
}

// lockTransactions lets one at a time handle the money of a transaction on the chain, in
// whichever payment it stands. It comes after the lock of an account, and in one order.
func lockTransactions(ctx context.Context, tx pgx.Tx, outside []string) error {
	var ends []string // a wrong copy of a signature shares one of them
	for _, o := range outside {
		letters := []rune(o)
		ends = append(ends, "begins "+string(letters[:min(len(letters), 40)]), "ends "+string(letters[max(0, len(letters)-40):]))
	}
	ends = slices.Compact(slices.Sorted(slices.Values(ends)))
	for some := range slices.Chunk(ends, 500) {
		if _, err := tx.Exec(ctx, `
			SELECT pg_advisory_xact_lock(hashtextextended('ping ' || x, 868))
			  FROM (SELECT x FROM unnest($1::text[]) WITH ORDINALITY u(x, n) ORDER BY n) sorted`, some); err != nil {
			return err
		}
	}
	return nil
}

func take(ctx context.Context, tx pgx.Tx, p Payment, spaces []uuid.UUID) (t *TopUp, err error) {
	if err := lock(ctx, tx, fmt.Sprintf("ping payment %d %s", p.Shop, p.ID)); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM credit_account WHERE workspace_id = ANY ($1) ORDER BY workspace_id FOR UPDATE`, spaces); err != nil {
		return nil, err
	}
	buyer, price, repeated := p.ID, int64(MinUnits*UnitAmount), false
	if workspace, id, ok := ParseReference(p.Reference); ok {
		buyer = workspace.String()
		if t, err = findTopUp(ctx, tx, `WHERE t.id = $1 AND t.workspace_id = $2 AND t.shop = $3 AND t.payment_id IN ('', $4)`,
			id, workspace, p.Shop, p.ID); err != nil {
			return nil, err
		}
	}
	if t != nil {
		if !slices.Contains(spaces, t.WorkspaceID) {
			return nil, &otherAccount{t.WorkspaceID}
		}
		repeated = t.Again
		if t, err = remember(ctx, tx, p, t.ID); err != nil {
			return nil, err
		}
		price = t.Amount()
	}

	// What is below the price is counted. Everything else has a row of its own.
	var whole []Money
	small := map[coin][]Money{}
	for _, m := range p.Money {
		if m.small(price) {
			small[coin{m.Token, m.Decimals}] = append(small[coin{m.Token, m.Decimals}], m)
		} else {
			whole = append(whole, m)
		}
	}
	known, err := stand(ctx, tx, p, whole, small)
	if err != nil {
		return nil, err
	}
	if err := name(ctx, tx, p, whole); err != nil {
		return nil, err
	}
	if p.Absent {
		return t, absent(ctx, tx, p, t, len(known) > 0)
	}
	// A receipt is credit, and this answer does not name it but a new one of its transaction:
	// that can be the same money under a second number, also when this is an older copy.
	second := map[string]bool{}
	for id, s := range known {
		if s.State == "booked" && !slices.ContainsFunc(whole, func(m Money) bool { return m.ID == id }) {
			second[s.Outside] = true
		}
	}
	for _, m := range whole {
		s := known[m.ID]
		delete(known, m.ID)
		if err := one(ctx, tx, p, t, buyer, m, s, second[m.Outside], spaces); err != nil {
			return nil, err
		}
	}
	if repeated { // Ping has just made the payment anew, and still looks for its money
		clear(known)
	}
	for _, id := range slices.Sorted(maps.Keys(known)) { // it was there, and Ping does not name it
		if err := gone(ctx, tx, p, known[id]); err != nil {
			return nil, err
		}
	}
	return t, count(ctx, tx, p, buyer, small)
}

// remember writes down the state of the payment of a top-up. An older copy changes nothing.
func remember(ctx context.Context, tx pgx.Tx, p Payment, topup uuid.UUID) (*TopUp, error) {
	var err error
	if p.Absent {
		// An order that has made another payment brings this one back no more.
		_, err = tx.Exec(ctx, `UPDATE topup SET lost_at = coalesce(lost_at, now()), again = again AND $2 = '', read_at = clock_timestamp() WHERE id = $1`, topup, p.Instead)
	} else if _, err = tx.Exec(ctx, `UPDATE topup SET payment_id = $2, lost_at = NULL, again = false, read_at = clock_timestamp() WHERE id = $1`, topup, p.ID); err == nil {
		_, err = tx.Exec(ctx, `
			UPDATE topup SET status = $2, pay_at = $3, expires_at = $4, changed_at = $5, other_wallet = other_wallet OR $6
			 WHERE id = $1 AND (changed_at IS NULL OR changed_at <= $5)`, topup, p.Status, p.PayAt, p.ExpiresAt, p.ChangedAt, p.OtherWallet)
	}
	if err != nil {
		return nil, err
	}
	t, err := findTopUp(ctx, tx, `WHERE t.id = $1`, topup)
	if err != nil || !t.OtherWallet {
		return t, err
	}
	return t, raise(ctx, tx, "ping_other_wallet", t.ID.String(), fmt.Sprintf(
		"Ping's payment %s for top-up %s of workspace %s names a wallet that is not the one in our settings. "+
			"Nobody was sent there to pay, and it is cancelled. Tell Ping before anybody buys again.", t.PaymentID, t.ID, t.WorkspaceID))
}

// absent raises the alarm about a payment that its own shop does not know.
func absent(ctx context.Context, tx pgx.Tx, p Payment, t *TopUp, money bool) error {
	if t == nil && !money {
		// Not ours, whoever signed the message about it. It will not be found later either.
		return raise(ctx, tx, "ping_unknown_payment", p.ID,
			"Ping sent us a message about payment "+p.ID+" and does not know it when we ask. Nothing was credited. Ask Ping.")
	}
	text := "Ping does not know payment " + p.ID + " any more. "
	if t != nil {
		text = fmt.Sprintf("Ping does not know payment %s of workspace %s any more. ", p.ID, t.WorkspaceID)
	}
	if p.Instead != "" {
		text += "The same order made another one, " + p.Instead + ". "
	}
	return raise(ctx, tx, "ping_lost_payment", p.ID, text+
		"Credit that it gave stays. Whoever paid it and has no credit waits for it. Look whether the key is the one of this shop, then ask Ping. "+
		"When Ping has lost payments, the runbook has a command that repeats our orders (8.2).")
}

// stored is money that has a row of its own.
type stored struct {
	Number          int64
	ID, Payment     string
	Shop            int64
	Receipt         bool
	Token           string
	Decimals        int
	Amount, Outside string
	State           string
	Workspace       *uuid.UUID
	TakenBack       int64
	GivenBack       int64
	ChangedAt       time.Time
	Quantity        int
	Simulated       bool
	Credit          int64
}

// stand returns the rows of a payment and of its money, with every transaction in them locked.
func stand(ctx context.Context, tx pgx.Tx, p Payment, whole []Money, small map[coin][]Money) (map[string]*stored, error) {
	rows, err := tx.Query(ctx, `SELECT outside FROM ping_money WHERE shop = $1 AND payment_id = $2 AND day IS NULL`, p.Shop, p.ID)
	if err != nil {
		return nil, err
	}
	outside, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range whole {
		ids, outside = append(ids, m.ID), append(outside, m.Outside)
	}
	for _, list := range small {
		if len(list) == 1 {
			outside = append(outside, list[0].Outside)
		}
	}
	if err := lockTransactions(ctx, tx, outside); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `
		SELECT number, id, payment_id, shop, receipt, token, decimals, amount::text, outside, state, workspace_id, taken_back, given_back, changed_at,
		       quantity, simulated, credit
		  FROM ping_money WHERE (shop = $1 AND payment_id = $2 AND day IS NULL) OR id = ANY ($3)`, p.Shop, p.ID, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByPos[stored])
	known := map[string]*stored{}
	for _, s := range list {
		known[s.ID] = s
	}
	return known, err
}

// name writes down which money of a payment Ping still names. What it names no more can come
// again under another id, also in another payment. An older copy says nothing about that, also
// when it comes after the answer that did not name it.
func name(ctx context.Context, tx pgx.Tx, p Payment, whole []Money) error {
	ids := make([]string, 0, len(whole))
	for _, m := range whole {
		ids = append(ids, m.ID)
	}
	_, err := tx.Exec(ctx, `
		UPDATE ping_money SET named = NOT named, changed_at = greatest(changed_at, $5)
		 WHERE shop = $1 AND payment_id = $2 AND day IS NULL AND named <> (id = ANY ($3)) AND ($4 OR changed_at <= $5)`,
		p.Shop, p.ID, ids, p.Absent, p.ChangedAt)
	return err
}

// against says why this is no credit, or "". What Ping may still change stands last, so
// that nobody waits for the check of something that is no credit either way.
func (m Money) against(t *TopUp) string {
	switch {
	case m.Fault != "":
		return m.Fault
	case !m.Receipt:
		return WrongMoney
	case t == nil:
		return UnknownTopUp
	case m.Quantity != t.Units:
		return WrongAmount
	case m.Token == t.Currency && m.UnitPrice != t.UnitPrice:
		return WrongPrice
	}
	return ""
}

// handled is what became of the money of a transaction, in whichever payment. Wrong money and a
// receipt, or wrong money twice, may be the same money. Several receipts are none of each
// other's business, for one transaction can pay several times: but only while Ping names them.
// What a person wrote down is all that the transaction brought, and Ping does not name it.
type handled struct {
	credit       bool // a receipt of it is credit, or what a person wrote down
	nameless     bool // and Ping names that one no more
	back, closed bool // a person has sent wrong money of it back, or closed some
}

func handledOf(ctx context.Context, tx pgx.Tx, outside string) (h handled, err error) {
	err = tx.QueryRow(ctx, `
		SELECT coalesce(bool_or(state = 'booked'), false), coalesce(bool_or(state = 'booked' AND NOT named), false),
		       coalesce(bool_or(state = 'sent_back' AND NOT receipt), false), coalesce(bool_or(state = 'closed' AND NOT receipt), false)
		  FROM (SELECT state, receipt, named FROM ping_money WHERE outside = $1
		        UNION ALL SELECT state, false, false FROM credit_money WHERE `+byHandLike+` AND done_by <> $2) m`, outside, byPing).Scan(&h.credit, &h.nameless, &h.back, &h.closed)
	return h, err
}

// one handles money that has a row of its own, or gets one now. Second says that it may be the
// same money as a receipt that is credit.
func one(ctx context.Context, tx pgx.Tx, p Payment, t *TopUp, buyer string, m Money, s *stored, second bool, spaces []uuid.UUID) error {
	switch {
	case s == nil:
		var topup *uuid.UUID
		if t != nil {
			topup = &t.ID
		}
		s = &stored{Receipt: m.Receipt, Token: m.Token, Decimals: m.Decimals, Amount: m.Amount, Outside: m.Outside, Quantity: m.Quantity, Simulated: m.Simulated}
		if err := tx.QueryRow(ctx, `
			INSERT INTO ping_money (id, shop, receipt, payment_id, reference, topup_id, buyer, token, decimals, amount, outside, payer, payer_check, received_at, changed_at,
			       quantity, kind, simulated)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::text::numeric, $11, $12, $13, $14, $15, $16, $17, $18) RETURNING number`,
			m.ID, p.Shop, m.Receipt, p.ID, p.Reference, topup, buyer, m.Token, m.Decimals, m.Amount, m.Outside, m.Payer, m.Check, m.ReceivedAt, p.ChangedAt,
			m.Quantity, m.Kind, m.Simulated).
			Scan(&s.Number); err != nil {
			return err
		}
		// Ping knows more about it than the person who wrote it down, so his entry ends if nobody has decided yet.
		if _, err := tx.Exec(ctx, `
			UPDATE credit_money SET state = 'closed', done_at = clock_timestamp(), done_by = $2, done_why = $3 WHERE `+byHandLike+` AND done_at IS NULL`,
			m.Outside, byPing, "Ping names it, for payment "+p.ID); err != nil {
			return err
		}
	case s.Payment != p.ID || s.Shop != p.Shop:
		return raise(ctx, tx, "ping_money", m.ID+" in "+p.ID, fmt.Sprintf(
			"Ping names %s, which belongs to payment %s, in payment %s too. Nothing was done because of that. Ask Ping.", m.ID, s.Payment, p.ID))
	case s.State == "booked":
		return settle(ctx, tx, p, s, m, spaces)
	case s.State == "sent_back" && m.GivenBack > 0:
		return raise(ctx, tx, "ping_money", m.ID+" back twice", fmt.Sprintf(
			"%s was sent back by hand (payment %s, entry %s), and Ping says that it gave it back as well. Ask Ping.", amountText(m.Amount, m.Decimals, m.Token), p.ID, m.ID))
	case s.State == "sent_back" || s.State == "closed" || p.ChangedAt.Before(s.ChangedAt):
		return nil
	default:
		if _, err := tx.Exec(ctx, `UPDATE ping_money SET payer = $2, payer_check = $3, changed_at = $4 WHERE number = $1`,
			s.Number, m.Payer, m.Check, p.ChangedAt); err != nil {
			return err
		}
	}

	why, state := m.against(t), "operator"
	// Whoever has closed the same money before may have given something for it.
	was, err := handledOf(ctx, tx, m.Outside)
	switch {
	case err != nil:
		return err
	case !s.same(m) || number(s.Amount).Cmp(number(m.Amount)) != 0:
		why = Changed
	case m.Check == Restricted && why != Played:
		why = Restricted
	case why == WrongMoney && (was.credit || was.back || was.closed):
		why = SameTransaction
	case (why == "" || bookable[why]) && (second || was.nameless):
		why = SameTransaction
	case why != "":
	case was.back || was.closed:
		why = SameTransaction
	case m.Check == Unchecked:
		why, state = Unchecked, "checking"
	case !cleared(m.Check):
		why = UnknownValue
	default:
		if err := post(ctx, tx, entry{t.WorkspaceID, "topup", m.ID, t.Amount(), 0, byPing, marked(m.Simulated, "top-up "+t.ID.String())}); err != nil {
			return err
		}
		return finishFromPing(ctx, tx, s.Number, "booked", &t.WorkspaceID, t.Amount(), byPing, "")
	}
	return s.wait(ctx, tx, state, why)
}

// wait puts money on the list of what is no credit yet, with an alarm when a person has to look.
func (s *stored) wait(ctx context.Context, tx pgx.Tx, state, why string) error {
	var id, payment, check string
	if err := tx.QueryRow(ctx, `UPDATE ping_money SET state = $2, why = $3 WHERE number = $1 RETURNING id, payment_id, payer_check`,
		s.Number, state, why).Scan(&id, &payment, &check); err != nil || state == "checking" {
		return err
	}
	name, text := id+" "+why, reason(why, s.Simulated)
	if check == Unchecked && why != Played { // and another alarm once he is clear
		name, text = name+" "+Unchecked, stillChecked+text
	}
	return raise(ctx, tx, "ping_money", name, fmt.Sprintf(
		"%s arrived through Ping and is no credit (payment %s, entry %s). %s It stands on the page of the credit.",
		amountText(s.Amount, s.Decimals, s.Token), payment, id, text))
}

func finishFromPing(ctx context.Context, tx pgx.Tx, number int64, state string, workspace *uuid.UUID, credit int64, who, why string) error {
	_, err := tx.Exec(ctx, `
		UPDATE ping_money SET state = $2, workspace_id = $3, credit = $4, done_at = clock_timestamp(), done_by = $5, done_why = $6
		 WHERE number = $1`, number, state, workspace, credit, who, why)
	return err
}

// gone raises an alarm about money that a newer answer does not name any more. It did arrive,
// so nothing else happens: credit stays credit, and what waits goes on waiting.
func gone(ctx context.Context, tx pgx.Tx, p Payment, s *stored) error {
	if p.ChangedAt.Before(s.ChangedAt) || s.State == "sent_back" || s.State == "closed" {
		return nil // from before the money, or nothing depends on it any more
	}
	return raise(ctx, tx, "ping_changed", s.ID+" gone", fmt.Sprintf("Ping does not name %s any more, which arrived for payment %s (entry %s). %s",
		amountText(s.Amount, s.Decimals, s.Token), p.ID, s.ID, nothingChanged))
}

const nothingChanged = "Nothing was changed because of that. When Ping has lost payments it is no harm (8.2 of the runbook). Else ask Ping."

// same reports whether this is what we wrote down, but for the amount.
func (s *stored) same(m Money) bool {
	return s.Receipt == m.Receipt && s.Token == m.Token && s.Decimals == m.Decimals && s.Outside == m.Outside &&
		s.Quantity == m.Quantity && s.Simulated == m.Simulated
}

// settle holds a receipt that is credit against what Ping says now. The money was here and
// clear, so it stays credit, and when Ping says something else about it later, a person hears
// of it. One thing is no opinion of Ping but a transfer: what it has given back to the buyer
// is taken back here, with an entry of its own and also when it is spent, for nobody keeps
// the money and the credit.
func settle(ctx context.Context, tx pgx.Tx, p Payment, s *stored, m Money, spaces []uuid.UUID) error {
	if !slices.Contains(spaces, *s.Workspace) {
		return &otherAccount{*s.Workspace}
	}
	if p.ChangedAt.Before(s.ChangedAt) {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE ping_money SET changed_at = $2 WHERE number = $1`, s.Number, p.ChangedAt); err != nil {
		return err
	}
	what := fmt.Sprintf("%s for workspace %s (payment %s, entry %s)", GridText(s.Credit), s.Workspace, p.ID, s.ID)
	var odd, about string
	switch {
	case !s.same(m) || m.Amount != s.Amount:
		odd, about = Changed, "another amount, another currency or another transaction"
	case m.GivenBack > 0:
	case m.Fault == Played: // it was one when it became credit, and test payments were taken then
	case m.Fault != "":
		odd, about = m.Fault, whyText[m.Fault]
	case !cleared(m.Check):
		odd, about = m.Check, "the check of its payer says "+m.Check
	}
	if odd != "" {
		return raise(ctx, tx, "ping_changed", s.ID+" "+odd, what+" is credit, and Ping says something else about it now: "+about+". "+nothingChanged)
	}

	// Ping can fail to give something back, and try again. Each change is said once, for a person
	// may have given a grant after the one before. A unit takes back what it once added.
	given := s.Credit / int64(s.Quantity) * int64(min(m.GivenBack, s.Quantity))
	if given == s.GivenBack {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE ping_money SET given_back = $2 WHERE number = $1`, s.Number, given); err != nil {
		return err
	}
	at := fmt.Sprintf("%d %s", given, p.ChangedAt.UTC().Format(time.RFC3339Nano))
	if given < s.GivenBack {
		return raise(ctx, tx, "ping_taken_back", s.ID+" good again "+at, what+
			" was given back, in part or as a whole, and now Ping counts less of it as given back. Nothing is added by itself. "+
			"Ask Ping, and give a grant only when the buyer did not get his money (8.2 of the runbook).")
	}
	twice := ""
	if s.GivenBack < s.TakenBack {
		twice = fmt.Sprintf(" Before that Ping had failed to give it back, and %s of it were taken back here all the same. Whoever gave a grant for them since has given them twice.", GridText(s.TakenBack))
	}
	back := given - s.TakenBack
	if back <= 0 {
		return raise(ctx, tx, "ping_taken_back", s.ID+" back again "+at, what+fmt.Sprintf(
			" was credit. Ping has given %s of it back to the buyer now. Nothing more is taken back here.", GridText(given))+twice)
	}
	var available int64
	if err := tx.QueryRow(ctx, `UPDATE credit_account SET taken_back = taken_back + $2 WHERE workspace_id = $1 RETURNING available - $2`,
		s.Workspace, back).Scan(&available); err != nil {
		return err
	}
	s.TakenBack += back
	if err := post(ctx, tx, entry{*s.Workspace, "takeback", fmt.Sprintf("%s %d", s.ID, s.TakenBack), -back, 0, byPing, "Ping gave it back to the buyer"}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE ping_money SET taken_back = $2 WHERE number = $1`, s.Number, s.TakenBack); err != nil {
		return err
	}
	what += fmt.Sprintf(" was credit. Ping has given %s of it back to the buyer, so that much is taken back here. The balance is %s now.", GridText(back), GridText(available)) + twice
	if available < 0 {
		what += " It was spent already: new builds wait until the balance is filled up."
	}
	return raise(ctx, tx, "ping_taken_back", fmt.Sprintf("%s %d", s.ID, s.TakenBack), what)
}

// coin is what amounts can be added up in.
type coin struct {
	Token    string
	Decimals int
}

// worst is the check of two payers together.
func worst(a, b string) string {
	switch {
	case a == b:
		return a
	case a == Restricted || b == Restricted:
		return Restricted
	}
	return Unchecked
}

// count adds the transfers below the price to the line of their buyer and the day: one line
// with how many and how much, whatever somebody sends. How much of a payment stands in lines
// is written down, so reading it again adds only what is new. A line that a person has ended
// stays as it is, and what comes after that goes into the one of the next day.
func count(ctx context.Context, tx pgx.Tx, p Payment, buyer string, small map[coin][]Money) error {
	for _, c := range slices.SortedFunc(maps.Keys(small), func(a, b coin) int {
		return cmp.Or(cmp.Compare(a.Token, b.Token), cmp.Compare(a.Decimals, b.Decimals))
	}) {
		list := small[c]
		sum, check := new(big.Int), list[0].Check
		for _, m := range list {
			sum.Add(sum, number(m.Amount))
			check = worst(check, m.Check)
		}
		var had int64
		var hadAmount string
		err := tx.QueryRow(ctx, `SELECT transfers, amount::text FROM ping_small WHERE shop = $1 AND payment_id = $2 AND token = $3 AND decimals = $4`,
			p.Shop, p.ID, c.Token, c.Decimals).Scan(&had, &hadAmount)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := checkAlone(ctx, tx, p, list); err != nil {
			return err
		}
		more := int64(len(list)) - had
		if more <= 0 {
			continue
		}
		added := new(big.Int).Sub(sum, number(hadAmount))
		if added.Sign() < 0 {
			added.SetInt64(0)
		}
		newest := slices.MaxFunc(list, func(a, b Money) int { return a.ReceivedAt.Compare(b.ReceivedAt) })
		outside, payer := "", "" // several, or we cannot tell which one is new
		if had == 0 && more == 1 {
			outside, payer = newest.Outside, newest.Payer
		}
		line, day, err := addToLine(ctx, tx, p, buyer, c, more, added.String(), outside, payer, check, newest.ReceivedAt)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ping_small (shop, payment_id, token, decimals, transfers, amount, line) VALUES ($1, $2, $3, $4, $5, $6::text::numeric, $7)
			ON CONFLICT (shop, payment_id, token, decimals) DO UPDATE SET transfers = excluded.transfers, amount = excluded.amount, line = excluded.line`,
			p.Shop, p.ID, c.Token, c.Decimals, len(list), sum.String(), line); err != nil {
			return err
		}
		if err := raise(ctx, tx, "ping_small", fmt.Sprintf("%s %s %s %d", buyer, day, c.Token, c.Decimals), fmt.Sprintf(
			"%s arrived for payment %s of %s, which does not pay for it, so it is no credit. "+
				"What this buyer sends like that in one day is one line on the page of the credit, with its number and its sum.",
			amountText(added.String(), c.Decimals, c.Token), p.ID, buyer)); err != nil {
			return err
		}
	}
	return nil
}

// checkAlone brings the check of a payer up to date where a line is one transfer, for that one
// can be sent back.
func checkAlone(ctx context.Context, tx pgx.Tx, p Payment, list []Money) error {
	rows, err := tx.Query(ctx, `
		SELECT number, outside FROM ping_money WHERE shop = $1 AND payment_id = $2 AND day IS NOT NULL AND outside <> '' AND done_at IS NULL AND changed_at <= $3`,
		p.Shop, p.ID, p.ChangedAt)
	if err != nil {
		return err
	}
	type line struct {
		Number  int64
		Outside string
	}
	lines, err := pgx.CollectRows(rows, pgx.RowToStructByPos[line])
	for _, l := range lines {
		if i := slices.IndexFunc(list, func(m Money) bool { return m.Outside == l.Outside }); i >= 0 && err == nil {
			_, err = tx.Exec(ctx, `UPDATE ping_money SET payer = $2, payer_check = $3, changed_at = $4 WHERE number = $1`,
				l.Number, list[i].Payer, list[i].Check, p.ChangedAt)
		}
	}
	return err
}

func addToLine(ctx context.Context, tx pgx.Tx, p Payment, buyer string, c coin, more int64, amount, outside, payer, check string, at time.Time) (line int64, day string, err error) {
	for later := 0; ; later++ {
		err := tx.QueryRow(ctx, `
			INSERT INTO ping_money AS l (id, shop, receipt, payment_id, reference, buyer, day, transfers, token, decimals, amount, outside, payer, payer_check, received_at, changed_at, why)
			VALUES ('small ' || gen_random_uuid(), $1, false, $2, $3, $4, (now() AT TIME ZONE 'UTC')::date + $5::int, $6, $7, $8, $9::text::numeric, $10, $11, $12, $13, $14, $15)
			ON CONFLICT (buyer, token, decimals, day) DO UPDATE
			   SET shop = excluded.shop, payment_id = excluded.payment_id, reference = excluded.reference, transfers = l.transfers + excluded.transfers,
			       amount = l.amount + excluded.amount, outside = '', payer = '', received_at = greatest(l.received_at, excluded.received_at), changed_at = excluded.changed_at,
			       payer_check = CASE WHEN l.payer_check = excluded.payer_check THEN l.payer_check
			                          WHEN $16 IN (l.payer_check, excluded.payer_check) THEN $16 ELSE $17 END
			 WHERE l.done_at IS NULL
			RETURNING number, day::text`,
			p.Shop, p.ID, p.Reference, buyer, later, more, c.Token, c.Decimals, amount, outside, payer, check, at, p.ChangedAt, Small, Restricted, Unchecked).
			Scan(&line, &day)
		if !errors.Is(err, pgx.ErrNoRows) {
			return line, day, err
		}
	}
}

func GridText(amount int64) string { return amountText(strconv.FormatInt(amount, 10), 9, "GRID") }

// amountText writes a whole number of a token's smallest unit as people read it.
func amountText(amount string, decimals int, token string) string {
	amount, below := strings.CutPrefix(amount, "-")
	if len(amount) <= decimals {
		amount = strings.Repeat("0", decimals-len(amount)+1) + amount
	}
	whole, rest := amount[:len(amount)-decimals], amount[len(amount)-decimals:]
	if decimals > 3 { // cents are written out, and the nine places of GRID are not
		rest = strings.TrimRight(rest, "0")
	}
	if rest != "" {
		rest = "." + rest
	}
	if below {
		whole = "-" + whole
	}
	return whole + rest + " " + token
}
