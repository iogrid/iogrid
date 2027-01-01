package ledger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A month of the VPN without a limit. The app makes a secret and pays with a fingerprint of a fingerprint of it, paid.
// Then it shows the secret to vpn-svc, which shows us the first of the two, open. Only that opens the month: whoever has
// read what is paid, in our books or on its way, can do nothing with it. A claim is a fingerprint of the secret and the
// customer together, so we never learn who he is, and vpn-svc never learns who has paid (ADR 0004, section 10).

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

// hadForNothing: whoever shares their internet has one month for nothing in 30 days (docs/adr/0033), whichever of their
// workspaces asks. A month lasts as long, so the next one is there when it ends.
const hadForNothing = `SELECT EXISTS (SELECT 1 FROM credit_entry
	WHERE kind = '` + vpnKind + `' AND available = 0 AND who = $1 AND created_at > now() - interval '30 days')`

// FreeVPNMonth says whether somebody who shares has a month for nothing now.
func (l *Ledger) FreeVPNMonth(ctx context.Context, who string) (bool, error) {
	var had bool
	err := l.pool.QueryRow(ctx, hadForNothing, who).Scan(&had)
	return err == nil && !had, err
}

// PayVPNMonth takes the price of a month from the balance and returns it. The same fingerprint again is the same
// month, at the price of the first time. A new one costs no more than most, which is what the buyer has seen. It costs
// nothing when who shares their internet and has had no such month for 30 days.
func (l *Ledger) PayVPNMonth(ctx context.Context, workspace uuid.UUID, paid string, most int64, who string, shares bool) (cost int64, err error) {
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
		if shares {
			// One at a time, also out of two workspaces. It comes after the lock of the account.
			if err := lock(ctx, tx, "a VPN month for nothing: "+who); err != nil {
				return nil, err
			}
			var had bool
			if err := tx.QueryRow(ctx, hadForNothing, who).Scan(&had); err != nil {
				return nil, err
			}
			if !had {
				cost = 0
			}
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

// VPNMonthPaid reports whether somebody has paid a month with this fingerprint, from whatever balance.
func (l *Ledger) VPNMonthPaid(ctx context.Context, paid string) (yes bool, err error) {
	return yes, l.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM vpn_month WHERE paid = $1)`, paid).Scan(&yes)
}

// PaidWith is what was paid for a month that open opens. The app makes the same (mobile/iphone, App/Month.swift).
func PaidWith(open string) string {
	sum := sha256.Sum256([]byte("ioGrid VPN month, paid\n" + open))
	return hex.EncodeToString(sum[:])
}

// ClaimVPNMonth uses a paid month. The same claim again is the same use, whatever became of the answer to the
// first one, and another one is refused.
func (l *Ledger) ClaimVPNMonth(ctx context.Context, open, claim string) error {
	var mine bool
	err := l.pool.QueryRow(ctx, `UPDATE vpn_month SET claim = coalesce(claim, $2) WHERE paid = $1 RETURNING claim = $2`, PaidWith(open), claim).Scan(&mine)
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

// DeleteVPNCustomer deletes the number of a device, which is a key here, and takes the customer that is made from it out
// of the use of the VPN. known says whether there was anything. What was paid for a month does not say whose it is.
//
// The use gets the number of the connection in place of the customer, and vpn-svc makes the connection nobody's.
func (l *Ledger) DeleteVPNCustomer(ctx context.Context, customer uuid.UUID, keyHash string) (known bool, err error) {
	return known, pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM api_key WHERE key_hash = $1 AND label = 'consumer:self-registered')`, keyHash).Scan(&known); err != nil {
			return err
		}
		if known {
			// Without it mixVPNCustomers, which writes all of them anew at this moment, would bring the key back.
			if _, err := tx.Exec(ctx, `LOCK TABLE api_key IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM api_key WHERE key_hash = $1 AND label = 'consumer:self-registered'`, keyHash); err != nil {
				return err
			}
		}
		done, err := tx.Exec(ctx, `UPDATE usage_event SET workspace_id = workload_id WHERE workspace_id = $1 AND workload_type = 'BANDWIDTH_VPN'`, customer)
		known = known || done.RowsAffected() > 0
		return err
	})
}

// mixVPNCustomers writes the keys of all customers of the VPN anew, at once and in the order of their fingerprints.
// PostgreSQL keeps with each row the number of the transaction that wrote it. Whoever pays and then uses the month for
// the first time would have an entry here and a key with neighbouring numbers for ever.
func (l *Ledger) mixVPNCustomers(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `
		WITH gone AS (DELETE FROM api_key WHERE label = 'consumer:self-registered' RETURNING *)
		INSERT INTO api_key SELECT * FROM gone ORDER BY key_hash`)
	return err
}
