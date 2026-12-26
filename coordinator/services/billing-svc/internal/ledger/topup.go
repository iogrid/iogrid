package ledger

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// What a workspace buys through Ping (section 7 of the record). The package ping talks
// to Ping and says here what it heard; money.go alone decides what becomes credit.

const (
	// UnitAmount is what one unit of a top-up adds: a customer buys whole GRID.
	UnitAmount = 1 * Grid
	// MinUnits is the least of one order. The most stands beside the price.
	MinUnits = 10
	// openTopUps is how many top-ups of one workspace may wait for their payment. It is no
	// limit on what somebody buys, for a paid one does not count: all customers share how many
	// unfinished payments there may be, and nobody fills that up alone.
	openTopUps = 10
)

// Other codes of a Refusal.
const (
	TooManyTopUps = "too_many_topups"
	AmountNotSold = "amount_not_sold"
)

// TopUp is what a workspace asked Ping for.
type TopUp struct {
	ID, WorkspaceID uuid.UUID
	Shop            Shop
	Units           int
	UnitAmount      int64  // what one unit adds
	Currency        string // of the price
	UnitPrice       int64  // what one unit costs, in the smallest unit of the currency
	Who             string
	Request         string // the body for Ping, the same at every try
	CreatedAt       time.Time
	PaymentID       string // empty until Ping has answered
	Status          string // as Ping says it
	PayAt           string
	ExpiresAt       *time.Time
	OtherWallet     bool
	Lost            bool // its shop does not know the payment any more
	Again           bool // its order has to go to the shop once more
	Over            bool // its time was over when Ping last said something, and we ask no more

	// Only from TopUps.
	Added, TakenBack         int64 // what is credit now, and what was and went back to the buyer
	Checking, Person, Closed bool  // some of its money waits for the check of the payer, or for a person, or was closed by one
	Small                    bool  // money below the price came for it and waits for a person
	Wrong                    bool  // what waits for a person is another amount than the price
	Late, Twice, Test        bool  // of what is credit: some came late, there are two receipts, nobody paid
}

// State is what the buyer is told: "waiting" for the payment, "checking" as long as Ping works
// on it, "added", "taken_back", "help" (a person of ours has to look), "expired", "given_up",
// or "closed" by such a person without credit.
func (t TopUp) State() string {
	switch {
	case t.Person || t.OtherWallet:
		return "help"
	case t.Checking:
		return "checking"
	case t.Added > 0:
		return "added"
	case t.TakenBack > 0:
		return "taken_back"
	case t.Lost || t.Small:
		return "help"
	case t.Status == "open" && !t.Over:
		return "waiting"
	case t.Status == "processing": // also long after its time: who orders again may pay twice
		return "checking"
	case t.Closed:
		return "closed"
	case t.Status == "canceled":
		return "given_up"
	case t.Over || t.Status == "expired":
		return "expired"
	}
	return "checking" // paid, and Ping does not say by whom yet
}

// Amount is what the top-up adds once it is paid.
func (t TopUp) Amount() int64 { return int64(t.Units) * t.UnitAmount }

// Reference is what we call the top-up at Ping: 64 characters, all that fit there.
func (t TopUp) Reference() string { return reference(t.WorkspaceID, t.ID) }

func reference(workspace, topup uuid.UUID) string {
	return hex.EncodeToString(workspace[:]) + hex.EncodeToString(topup[:])
}

// ParseReference is the reverse of Reference. Anything else than what Reference makes is no.
func ParseReference(s string) (workspace, topup uuid.UUID, ok bool) {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return workspace, topup, false
	}
	copy(workspace[:], raw[:16])
	copy(topup[:], raw[16:])
	return workspace, topup, reference(workspace, topup) == s
}

const topUpColumns = `t.id, t.workspace_id, s.number, s.address, s.wallet, t.units, t.unit_amount, t.currency, t.unit_price, t.who, t.request, t.created_at,
	t.payment_id, t.status, t.pay_at, t.expires_at, t.other_wallet, t.lost_at IS NOT NULL, t.again, ` + over

func (t *TopUp) columns() []any {
	return []any{&t.ID, &t.WorkspaceID, &t.Shop.Number, &t.Shop.Address, &t.Shop.Wallet, &t.Units, &t.UnitAmount, &t.Currency, &t.UnitPrice, &t.Who, &t.Request, &t.CreatedAt,
		&t.PaymentID, &t.Status, &t.PayAt, &t.ExpiresAt, &t.OtherWallet, &t.Lost, &t.Again, &t.Over}
}

// findTopUp returns nil when there is none.
func findTopUp(ctx context.Context, q querier, rest string, args ...any) (*TopUp, error) {
	var t TopUp
	err := q.QueryRow(ctx, `SELECT `+topUpColumns+` FROM topup t JOIN ping_shop s ON s.number = t.shop `+rest, args...).Scan(t.columns()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// Frozen reports whether an operator has stopped the account of a workspace. One that has no
// account yet may buy like any other.
func (l *Ledger) Frozen(ctx context.Context, workspace uuid.UUID) (frozen bool, err error) {
	err = l.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM credit_account WHERE workspace_id = $1 AND frozen_at IS NOT NULL)`,
		workspace).Scan(&frozen)
	return frozen, err
}

// TokenPrice is what somebody can order now.
type TokenPrice struct {
	Currency string
	Unit     int64 // what one GRID costs, in the smallest unit of the currency
	Most     int   // how many GRID one order may have. Whoever wants more orders again
}

// NotSold is what a buyer reads who asks for less or for more than one order may have.
func (p TokenPrice) NotSold() *Refusal {
	return &Refusal{Code: AmountNotSold, Message: fmt.Sprintf(
		"One purchase is a whole number of GRID from %d to %d. Nothing was charged. You can buy as often as you like.", MinUnits, p.Most)}
}

// TokenPrice is the row that a migration changes.
func (l *Ledger) TokenPrice(ctx context.Context) (TokenPrice, error) { return tokenPrice(ctx, l.pool) }

func tokenPrice(ctx context.Context, q querier) (p TokenPrice, err error) {
	err = q.QueryRow(ctx, `SELECT currency, amount, most FROM price WHERE item = 'grid'`).Scan(&p.Currency, &p.Unit, &p.Most)
	return p, err
}

// OrderTopUp stores what will be asked of Ping, before it is asked. The same id again is
// the same top-up, with the request, the price and the shop of the first time.
func (l *Ledger) OrderTopUp(ctx context.Context, t TopUp) (TopUp, error) {
	err := l.locked(ctx, t.WorkspaceID, func(tx pgx.Tx, a account) (*Refusal, error) {
		old, err := findTopUp(ctx, tx, `WHERE t.id = $1`, t.ID)
		if err != nil {
			return nil, err
		}
		if old != nil {
			if old.WorkspaceID != t.WorkspaceID || old.Units != t.Units || old.Who != t.Who {
				return &Refusal{Code: OtherContent, Message: "this top-up was ordered with other content"}, nil
			}
			if old.PaymentID == "" && old.Shop.Number != t.Shop.Number {
				return &Refusal{Code: NotPossible, Message: "this order is from before a change at the payment service, and nobody can pay it: order again"}, nil
			}
			t = *old
			if t.PaymentID != "" {
				return nil, nil
			}
		} else if price, err := tokenPrice(ctx, tx); err != nil {
			return nil, err
		} else if t.Units > price.Most { // an order that is stored stays, whatever the row says since
			return price.NotSold(), nil
		}
		// Ping is asked now, for the first time or once more.
		if a.frozen {
			return refuse(AccountFrozen, 0, 0), nil
		}
		// An order without an answer may be a payment at Ping. It counts for a while and not as long as
		// that would stay open: nobody has its address, and its buyer shall not wait an hour for us.
		var open, unanswered int
		if err := tx.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE payment_id = '') FROM topup
			 WHERE workspace_id = $1 AND id <> $2 AND NOT other_wallet
			   AND CASE payment_id WHEN '' THEN asked_at > now() - interval '16 minutes'
			                       ELSE status IN ('open', 'processing') AND expires_at > now() END`,
			t.WorkspaceID, t.ID).Scan(&open, &unanswered); err != nil {
			return nil, err
		}
		if open >= openTopUps {
			if unanswered == open { // the buyer has seen none of them, and can finish none
				return &Refusal{Code: TooManyTopUps, Message: "there is no answer right now, and nothing was charged: try again in a quarter of an hour"}, nil
			}
			return &Refusal{Code: TooManyTopUps, Message: "too many payments of this workspace are not finished: pay one, or wait until it expires"}, nil
		}
		if old != nil {
			_, err = tx.Exec(ctx, `UPDATE topup SET asked_at = clock_timestamp() WHERE id = $1`, t.ID)
			return nil, err
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO topup (id, workspace_id, shop, units, unit_amount, currency, unit_price, who, request) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			t.ID, t.WorkspaceID, t.Shop.Number, t.Units, t.UnitAmount, t.Currency, t.UnitPrice, t.Who, t.Request)
		return nil, err
	})
	return t, err
}

// NotMade remembers that Ping refused to make the payment of a top-up: it is not open.
func (l *Ledger) NotMade(ctx context.Context, topup uuid.UUID) error {
	_, err := l.pool.Exec(ctx, `UPDATE topup SET asked_at = NULL WHERE id = $1 AND payment_id = ''`, topup)
	return err
}

// TopUpOf returns the top-up of a payment at one of these shops, or nil.
func (l *Ledger) TopUpOf(ctx context.Context, payment string, shops ...int64) (*TopUp, error) {
	return findTopUp(ctx, l.pool, `WHERE t.payment_id = $1 AND t.shop = ANY ($2) LIMIT 1`, payment, shops)
}

// TopUps returns the 20 newest top-ups of a workspace that Ping has answered, and the 50
// newest that money came for, with what became of it: the balance shows so many lines, and
// each purchase among them has a receipt, however many orders came to nothing after it.
func (l *Ledger) TopUps(ctx context.Context, workspace uuid.UUID) ([]TopUp, error) {
	rows, err := l.pool.Query(ctx, `
		SELECT `+topUpColumns+`, m.added, m.taken_back, m.checking, m.person, m.closed OR l.closed, l.waits, m.wrong OR l.waits, m.late, m.twice, m.test
		  FROM topup t JOIN ping_shop s ON s.number = t.shop CROSS JOIN LATERAL (
		       SELECT coalesce(sum(credit - taken_back), 0)::bigint AS added,
		              coalesce(sum(taken_back), 0)::bigint AS taken_back,
		              count(*) FILTER (WHERE state = 'checking') > 0 AS checking,
		              count(*) FILTER (WHERE state = 'operator') > 0 AS person,
		              count(*) FILTER (WHERE state IN ('sent_back', 'closed')) > 0 AS closed,
		              count(*) FILTER (WHERE state = 'operator' AND why IN ('`+WrongAmount+`', '`+WrongMoney+`')) > 0 AS wrong,
		              count(*) FILTER (WHERE state = 'booked' AND kind = 'late') > 0 AS late,
		              count(*) FILTER (WHERE state = 'booked') > 1 AS twice,
		              count(*) FILTER (WHERE state = 'booked' AND simulated) > 0 AS test
		         FROM ping_money WHERE topup_id = t.id) m CROSS JOIN LATERAL (
		       SELECT count(*) FILTER (WHERE x.done_at IS NULL) > 0 AS waits, count(x.done_at) > 0 AS closed
		         FROM ping_small y JOIN ping_money x ON x.number = y.line WHERE y.shop = t.shop AND y.payment_id = t.payment_id) l
		 WHERE t.id IN (
		       (SELECT id FROM topup WHERE workspace_id = $1 AND payment_id <> '' ORDER BY created_at DESC LIMIT 20)
		       UNION
		       (SELECT id FROM topup o WHERE workspace_id = $1 AND payment_id <> ''
		           AND EXISTS (SELECT FROM ping_money WHERE topup_id = o.id) ORDER BY created_at DESC LIMIT 50))
		 ORDER BY t.created_at DESC`, workspace)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (t TopUp, err error) {
		return t, row.Scan(append(t.columns(), &t.Added, &t.TakenBack, &t.Checking, &t.Person, &t.Closed, &t.Small, &t.Wrong, &t.Late, &t.Twice, &t.Test)...)
	})
}

// UnitMinutes is how many minutes of an iOS build one unit pays for, 0 without a price.
func (l *Ledger) UnitMinutes(ctx context.Context) (n int64, err error) {
	err = l.pool.QueryRow(ctx,
		`SELECT coalesce(max($1::bigint / amount), 0) FROM price WHERE item = 'ios_build_minute'`, UnitAmount).Scan(&n)
	return n, err
}
