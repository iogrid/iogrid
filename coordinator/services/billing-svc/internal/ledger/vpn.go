package ledger

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A month of the VPN without a limit. The app makes a secret and pays for a month with its fingerprint. Then it
// shows the secret to vpn-svc, which makes the same fingerprint of it and asks here whether that is paid. We never
// see the secret, vpn-svc keeps another fingerprint of it, and a claim is one of the secret and the customer
// together. So neither of the two databases names the other one's customer, and both side by side say no more than
// on which day somebody paid and on which day somebody began.

const (
	vpnMonth = "vpn_month" // the row of the table price
	vpnKind  = "vpn"       // of the entry
)

// The codes of a Refusal.
const (
	UnknownMonth = "unknown_month"
	MonthUsed    = "month_used"
	PriceChanged = "price_changed"
)

// VPNMonth is what a month costs, 0 without a price.
func (l *Ledger) VPNMonth(ctx context.Context) (price int64, err error) {
	return price, l.pool.QueryRow(ctx, `SELECT coalesce(max(amount), 0) FROM price WHERE item = $1`, vpnMonth).Scan(&price)
}

// PayVPNMonth takes the price of a month from the balance and returns it. The same fingerprint again is the same
// month, at the price of the first time. A new one costs no more than most, which is what the buyer has seen.
func (l *Ledger) PayVPNMonth(ctx context.Context, workspace uuid.UUID, paid string, most int64, who string) (cost int64, err error) {
	return cost, l.locked(ctx, workspace, func(tx pgx.Tx, a account) (*Refusal, error) {
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT workspace_id, -available FROM credit_entry WHERE kind = $1 AND reference = $2`,
			vpnKind, paid).Scan(&owner, &cost)
		switch {
		case err == nil && owner != workspace:
			return &Refusal{Code: OtherContent, Message: "this month was paid from another balance"}, nil
		case err == nil:
			return nil, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, err
		}
		if err := tx.QueryRow(ctx, `SELECT amount FROM price WHERE item = $1`, vpnMonth).Scan(&cost); errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoPrice
		} else if err != nil {
			return nil, err
		}
		switch {
		case cost > most:
			return &Refusal{Code: PriceChanged, Message: "a month costs more now", Needed: cost}, nil
		case a.frozen:
			return refuse(AccountFrozen, cost, a.available), nil
		case a.available < cost:
			return refuse(InsufficientCredit, cost, a.available), nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO vpn_month (paid) VALUES ($1)`, paid); err != nil {
			return nil, err
		}
		return nil, post(ctx, tx, entry{workspace: workspace, kind: vpnKind, reference: paid, available: -cost, who: who})
	})
}

// ClaimVPNMonth uses a paid month. The same claim again is the same use, whatever became of the answer to the
// first one, and another one is refused.
func (l *Ledger) ClaimVPNMonth(ctx context.Context, paid, claim string) error {
	var mine bool
	err := l.pool.QueryRow(ctx, `UPDATE vpn_month SET claim = coalesce(claim, $2) WHERE paid = $1 RETURNING claim = $2`, paid, claim).Scan(&mine)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return &Refusal{Code: UnknownMonth, Message: "this month is not paid"}
	case err != nil:
		return err
	case !mine:
		return &Refusal{Code: MonthUsed, Message: "this month was used by somebody else"}
	}
	return nil
}
