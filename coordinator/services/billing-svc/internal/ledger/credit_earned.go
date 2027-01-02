package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// What an owner has earned goes into the balance of his own workspace as soon as it is payable, and
// is ordinary credit there (docs/adr/0009-providers-earn.md, section 11). It is one transaction of
// this database: a payout that is paid the moment it is written, the parts of the builds that it
// takes, and the entry of the balance. A part is in one payout that holds it and in no second one
// (payout_item_once), so what payout-svc sends to a wallet and what is written here never take the
// same part. Nothing here depends on who is first: every replica does it.

// Where the earnings of an owner go.
const (
	ToBalance = "balance"
	ToWallet  = "wallet"
)

// toWallet is true for an owner whose earnings go to his wallet: he chose that, and he has one, also
// one that still waits. Those of everybody else go into his balance. owner is a column or a $n.
func toWallet(owner string) string {
	return `(EXISTS (SELECT FROM payout_wallet_now n WHERE n.owner_user_id = ` + owner + ` AND n.network = '` + Network + `')
	     AND 'wallet' IS NOT DISTINCT FROM (SELECT c.goes_to FROM earning_choice c WHERE c.owner_user_id = ` + owner + ` ORDER BY c.id DESC LIMIT 1))`
}

// Outside answers what the ledger does not know. An error means that nobody knows now: what it was
// asked for waits a minute.
type Outside interface {
	// FirstWorkspace is the oldest workspace that a person owns, uuid.Nil when he owns none.
	FirstWorkspace(ctx context.Context, owner uuid.UUID) (uuid.UUID, error)
	// Mailbox is a fingerprint of the mailbox that a person signs in with, the same for all spellings of the address,
	// and empty for somebody who has none.
	Mailbox(ctx context.Context, person uuid.UUID) (string, error)
	// GoodMac says how much of what a Mac has earned is good. All of it for a Mac that ioGrid trusts with builds.
	// Nothing, the zero time, for one that it has stopped or does not trust. For one that was set up again since,
	// what it had begun until then: the program that earned it was in order.
	GoodMac(ctx context.Context, mac uuid.UUID) (all bool, until time.Time, err error)
}

// always is after everything that a Mac can begin.
var always = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// begun is when the work of a row of earning_now e with its hold h began. It is booked some time after its end, and a
// Mac may have been set up again in between.
const begun = `CASE h.kind WHEN 'ai' THEN h.created_at ELSE greatest(e.closed_at - make_interval(mins => e.minutes), h.created_at) END`

// Credits lets Watch put earnings into balances. Without it they stay payable.
func (l *Ledger) Credits(outside Outside) { l.outside = outside }

// askingFor is how long the others are asked in one round: a service that hangs must not keep the
// alarms and the payouts waiting.
const askingFor = 20 * time.Second

// whoEarned is an owner with something payable that goes into his balance.
type whoEarned struct {
	Owner uuid.UUID
	Macs  []uuid.UUID
	Late  bool // it has been payable for more than a day
}

// creditEarnings puts what is payable into the balances. When it fails for one owner, the others
// still get theirs.
func (l *Ledger) creditEarnings(ctx context.Context) error {
	if l.outside == nil {
		return nil
	}
	rows, err := l.pool.Query(ctx, `
		SELECT e.owner_user_id, array_agg(DISTINCT e.provider_id), min(e.payable_from) < now() - interval '1 day'
		  FROM earning_now e
		 WHERE e.state = 'payable' AND e.network = $1 AND e.amount > 0 AND NOT `+toWallet("e.owner_user_id")+`
		 GROUP BY e.owner_user_id ORDER BY min(e.closed_at)`, Network)
	if err != nil {
		return err
	}
	owners, err := pgx.CollectRows(rows, pgx.RowToStructByPos[whoEarned])
	if err != nil {
		return err
	}
	asking, done := context.WithTimeout(ctx, askingFor)
	defer done()
	var first error
	for _, o := range owners {
		err := l.creditOwner(ctx, asking, o)
		if err == nil {
			continue
		}
		if first == nil {
			first = fmt.Errorf("the earnings of owner %s: %w", o.Owner, err)
		}
		if o.Late {
			if err := l.Raise(ctx, "credit_waits", o.Owner.String(), "What owner "+o.Owner.String()+
				" has earned with his Macs has been payable for more than a day and is not in his balance: "+err.Error()+
				". It is not lost. It is tried again every minute."); err != nil {
				return err
			}
		}
	}
	return first
}

// creditOwner looks which of his Macs are good and where his balance is, before any lock is taken.
func (l *Ledger) creditOwner(ctx, asking context.Context, o whoEarned) error {
	good := map[uuid.UUID]time.Time{} // until when what it began is good
	var unknown error
	for _, mac := range o.Macs {
		all, until, err := l.outside.GoodMac(asking, mac)
		switch {
		case err != nil: // what this one earned waits, that of the others does not
			unknown = fmt.Errorf("nobody knows whether Mac %s is good: %w", mac, err)
			continue
		case all:
			good[mac] = always
			continue
		case !until.IsZero():
			good[mac] = until
		}
		var stays bool
		if err := l.pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT FROM earning_now e JOIN credit_hold h ON h.build_id = e.build_id
			                WHERE e.owner_user_id = $1 AND e.provider_id = $2 AND e.state = 'payable' AND e.network = $3 AND e.amount > 0
			                  AND `+begun+` > $4)`, o.Owner, mac, Network, until).Scan(&stays); err != nil {
			return err
		}
		if !stays {
			continue
		}
		if err := l.Raise(ctx, "earning_stays", mac.String(), "Mac "+mac.String()+" is stopped or not trusted. What it has earned "+since(until)+
			"does not go into the balance of its owner, "+o.Owner.String()+", until the Mac is trusted. If it is not his, refund the builds."); err != nil {
			return err
		}
	}
	if len(good) == 0 {
		return unknown
	}
	workspace, err := l.outside.FirstWorkspace(asking, o.Owner)
	switch {
	case err != nil:
		return fmt.Errorf("nobody knows his workspace: %w", err)
	case workspace == uuid.Nil:
		return errors.New("he owns no workspace")
	}
	if err := l.credit(ctx, o.Owner, workspace, good); err != nil {
		return err
	}
	return unknown
}

func since(until time.Time) string {
	if until.IsZero() {
		return ""
	}
	return "since " + until.UTC().Format("2006-01-02 15:04") + " UTC, when it was set up again, "
}

// credit puts all that these Macs of an owner have earned until the time of each, and that is payable, into the
// balance of a workspace. The locks are taken in the order of the whole ledger: his wallet, the account, the
// earnings. The first is the one under which a payout to his wallet is approved, by this version and
// by the one before: one of the two finds the parts taken. What was read before the lock is read again.
func (l *Ledger) credit(ctx context.Context, owner, workspace uuid.UUID, good map[uuid.UUID]time.Time) error {
	macs, untils := make([]uuid.UUID, 0, len(good)), make([]time.Time, 0, len(good))
	for mac, until := range good {
		macs, untils = append(macs, mac), append(untils, until)
	}
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := lockWallet(ctx, tx, owner); err != nil {
			return err
		}
		if wallet, err := sendsToWallet(ctx, tx, owner); err != nil || wallet {
			return err
		}
		a, err := lockAccount(ctx, tx, workspace)
		if err != nil || a.frozen { // an operator froze it: nothing comes in until he ends that
			return err
		}
		var builds []string
		var parts []int
		var amount int64
		if err := tx.QueryRow(ctx, `
			SELECT coalesce(array_agg(e.build_id ORDER BY e.build_id, e.part), '{}'), coalesce(array_agg(e.part ORDER BY e.build_id, e.part), '{}'),
			       coalesce(sum(e.amount), 0)::bigint
			  FROM earning_now e
			  JOIN credit_hold h ON h.build_id = e.build_id
			  JOIN unnest($3::uuid[], $4::timestamptz[]) AS good (mac, until) ON good.mac = e.provider_id
			 WHERE e.owner_user_id = $1 AND e.state = 'payable' AND e.network = $2 AND e.amount > 0 AND `+begun+` <= good.until`,
			owner, Network, macs, untils).Scan(&builds, &parts, &amount); err != nil || amount == 0 {
			return err
		}
		// The database looks at the end of the transaction whether the four fit together (earning_credit_fits).
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO owner_payout (owner_user_id, day, wallet, amount, network, paid_at)
			VALUES ($1, (now() AT TIME ZONE 'UTC')::date, 'balance', $2, $3, now()) RETURNING id`,
			owner, amount, Network).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO earning_credit (payout_id, workspace_id, amount) VALUES ($1, $2, $3)`, id, workspace, amount); err != nil {
			return err
		}
		if err := takeParts(ctx, tx, id, builds, parts); err != nil {
			return err
		}
		return post(ctx, tx, entry{workspace, "earned", id.String(), amount, 0, "billing-svc", "by owner " + owner.String()})
	})
}

// Choose says where the earnings of an owner go from now on. A payout that is approved already runs
// to its end.
func (l *Ledger) Choose(ctx context.Context, owner uuid.UUID, to string) error {
	return l.wallet(ctx, owner, func(tx pgx.Tx, now Wallet) (*Refusal, error) {
		if to == ToWallet && now.ID == 0 {
			return &Refusal{Code: NoWallet, Message: "there is no wallet to send them to. Connect one first"}, nil
		}
		return nil, choose(ctx, tx, owner, to)
	})
}

// choose keeps a choice when it is another one than the last. The lock of the owner's wallet is held.
func choose(ctx context.Context, tx pgx.Tx, owner uuid.UUID, to string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO earning_choice (owner_user_id, goes_to)
		SELECT $1, $2 WHERE $2 IS DISTINCT FROM (SELECT goes_to FROM earning_choice WHERE owner_user_id = $1 ORDER BY id DESC LIMIT 1)`,
		owner, to)
	return err
}

// sendsToWallet says whether the earnings of an owner go to his wallet now.
func sendsToWallet(ctx context.Context, db querier, owner uuid.UUID) (yes bool, err error) {
	err = db.QueryRow(ctx, `SELECT `+toWallet("$1::uuid"), owner).Scan(&yes)
	return yes, err
}

// GoesTo returns where the earnings of an owner go, and whether he has a wallet.
func (l *Ledger) GoesTo(ctx context.Context, owner uuid.UUID) (to string, wallet bool, err error) {
	err = l.pool.QueryRow(ctx, `
		SELECT CASE WHEN `+toWallet("$1::uuid")+` THEN 'wallet' ELSE 'balance' END,
		       EXISTS (SELECT FROM payout_wallet_now WHERE owner_user_id = $1 AND network = $2)`, owner, Network).Scan(&to, &wallet)
	return to, wallet, err
}

// inBalance is how much of the balance of his workspace an owner has earned, with what is held for
// what runs now. What was bought or given is used first. So of what he earned is gone only by how
// much more was used, up to some moment, than was bought and given until then. A build that was
// refunded and tokens that came back count as never gone.
func (l *Ledger) inBalance(ctx context.Context, owner uuid.UUID) (amount int64, err error) {
	err = l.pool.QueryRow(ctx, `
		WITH e AS (
		    SELECT e.kind = 'earned' AS earned, e.available + e.reserved AS amount,
		           coalesce((SELECT o.id FROM credit_entry o
		                      WHERE o.kind = CASE e.kind WHEN 'refund' THEN 'close' WHEN 'send_back' THEN 'send' END
		                        AND o.reference = e.reference), e.id) AS at
		      FROM credit_entry e
		     WHERE e.available + e.reserved <> 0 AND e.workspace_id = (
		           SELECT c.workspace_id FROM earning_credit c JOIN owner_payout p ON p.id = c.payout_id
		            WHERE p.owner_user_id = $1 ORDER BY p.created_at DESC, p.id DESC LIMIT 1))
		SELECT greatest(0, coalesce(sum(amount) FILTER (WHERE earned), 0) + least(0, min(others)))::bigint
		  FROM (SELECT earned, amount, sum(amount) FILTER (WHERE NOT earned) OVER (ORDER BY at) AS others FROM e) e`,
		owner).Scan(&amount)
	return amount, err
}
