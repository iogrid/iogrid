package ledger

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Open is what an owner still has here, in the balances of the workspaces and as earnings that are
// in no balance yet. Until all but the last two are 0 the account cannot be deleted; those two the
// owner can give up.
type Open struct {
	Orders  int // builds, phones and programs that run now
	TopUps  int // payments that may still bring something
	Payouts int // approved, and not at their end
	Calls   int // holds of calls for AI that the computers of the owner answer: what they earn is written when one closes
	Balance int64
	Earned  int64
}

// OpenOf looks at all of it at one moment. The hold of calls for AI is no order: nobody can end it, it
// does that itself ten minutes after the last call, also when the account is gone, and pays the owner of the
// computer (closeAI).
func (l *Ledger) OpenOf(ctx context.Context, owner uuid.UUID, workspaces []uuid.UUID) (o Open, err error) {
	err = l.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM credit_hold WHERE workspace_id = ANY($2) AND closed_at IS NULL AND kind <> $4),
		       (SELECT count(*) FROM topup t WHERE t.workspace_id = ANY($2) AND (`+unfinished+` OR t.payment_id = '' AND t.asked_at > now() - interval '16 minutes')),
		       (SELECT count(*) FROM owner_payout WHERE owner_user_id = $1 AND paid_at IS NULL AND returned_at IS NULL),
		       (SELECT count(*) FROM ai_hold a JOIN credit_hold h USING (build_id) WHERE a.owner_user_id = $1 AND h.closed_at IS NULL),
		       (SELECT coalesce(sum(available + reserved), 0)::bigint FROM credit_account WHERE workspace_id = ANY($2)),
		       (SELECT coalesce(sum(amount), 0)::bigint FROM earning_now WHERE owner_user_id = $1 AND state = ANY($3))`,
		owner, workspaces, []string{Held, Waiting, Payable}, aiKind).Scan(&o.Orders, &o.TopUps, &o.Payouts, &o.Calls, &o.Balance, &o.Earned)
	return o, err
}

// CloseOwner is for an owner who deletes the account. Nothing more is approved to be paid to them,
// also not what a build earns that ends after this, and a payout for which nothing was signed yet is
// taken back. A mail to them that has not left goes, and so does the ask for a wallet that nobody
// has answered. What was charged, earned and paid stays with its wallets: these rows hold ids and
// no name, and the law wants them. It can be repeated.
func (l *Ledger) CloseOwner(ctx context.Context, owner uuid.UUID) error {
	if err := l.StopPayouts(ctx, owner, true, "the owner", "the account was deleted"); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := lockWallet(ctx, tx, owner); err != nil {
			return err
		}
		for _, sql := range []string{
			// A mail does not say whose it is, but it names the wallet, and that is theirs alone.
			`DELETE FROM payout_wallet_mail m USING payout_wallet_of w WHERE w.owner_user_id = $1 AND strpos(m.text, w.wallet) > 0`,
			`DELETE FROM payout_wallet_ask WHERE owner_user_id = $1`,
			`DELETE FROM wallet_connect WHERE owner_user_id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, owner); err != nil {
				return err
			}
		}
		return nil
	})
}
