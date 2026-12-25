package ledger

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The approval of payouts (docs/adr/0009-providers-earn.md, section 6). billing-svc says who
// is paid what, and to which wallet; payout-svc, which holds the key, reads it from the
// database, checks it once more and sends. Nothing else approves a payout.

// makePayouts approves for each owner who has a payout due at most one payout for this day.
// When it fails for one owner, the others still get theirs.
func (l *Ledger) makePayouts(ctx context.Context) error {
	if !l.limits.Payouts {
		return nil
	}
	if err := l.lookForTooLarge(ctx); err != nil {
		return err
	}
	rows, err := l.pool.Query(ctx, `
		SELECT e.owner_user_id
		  FROM earning_now e
		  JOIN payout_wallet_now w ON w.owner_user_id = e.owner_user_id AND w.network = e.network AND w.usable
		 WHERE e.state = 'payable' AND e.network = $1 AND e.amount <= $3
		   AND NOT EXISTS (SELECT 1 FROM owner_payout p
		                    WHERE p.owner_user_id = e.owner_user_id AND p.day = (now() AT TIME ZONE 'UTC')::date)
		 GROUP BY e.owner_user_id HAVING sum(e.amount) >= $2
		 ORDER BY min(e.closed_at)`, Network, l.limits.PayoutMin, l.limits.PayoutOwnerPerDay)
	if err != nil {
		return err
	}
	owners, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	var first error
	for _, owner := range owners {
		if err := l.approve(ctx, owner); err != nil && first == nil {
			first = fmt.Errorf("the payout of owner %s: %w", owner, err)
		}
	}
	return first
}

// lookForTooLarge raises an alarm for each build whose share alone is more than an owner gets
// in a day: a payout takes whole builds, so no day would ever have room for it. The payouts
// leave it out, and the builds after it are paid.
func (l *Ledger) lookForTooLarge(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'payout_too_large', build_id, 'The share of build ' || build_id || ' is ' || ceil(amount / $3::bigint::numeric)
		       || ' GRID, more than the ' || $2::bigint / $3::bigint || ' GRID that an owner gets in a day. It is not paid, '
		       || 'the other builds are. If it is right, raise the limit; if not, refund it.'
		  FROM earning_now WHERE state = 'payable' AND network = $1 AND amount > $2::bigint
		    ON CONFLICT (kind, reference) DO NOTHING`, Network, l.limits.PayoutOwnerPerDay, int64(Grid))
	return err
}

// approve writes one payout with its builds, the oldest first, as many as the limits of this
// day leave room for.
func (l *Ledger) approve(ctx context.Context, owner uuid.UUID) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		// One approval after another: each counts against the limit for all.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('owner_payout', 0))`); err != nil {
			return err
		}
		// The wallet stays what it is until this payout is written.
		if err := lockWallet(ctx, tx, owner); err != nil {
			return err
		}
		wallet, err := walletOf(ctx, tx, owner)
		if err != nil {
			return err
		}
		var today time.Time
		var all, had int64
		if err := tx.QueryRow(ctx, `
			SELECT d.today, coalesce(sum(p.amount) FILTER (WHERE p.returned_at IS NULL), 0)::bigint,
			       count(*) FILTER (WHERE p.owner_user_id = $1)
			  FROM (SELECT (now() AT TIME ZONE 'UTC')::date AS today) d LEFT JOIN owner_payout p ON p.day = d.today
			 GROUP BY d.today`, owner).Scan(&today, &all, &had); err != nil {
			return err
		}
		if !wallet.Usable || had > 0 {
			return nil
		}

		room := min(l.limits.PayoutOwnerPerDay, l.limits.PayoutAllPerDay-all)
		var builds []string
		var amount, due int64
		if err := tx.QueryRow(ctx, `
			SELECT coalesce(array_agg(build_id) FILTER (WHERE upto <= $3), '{}'),
			       coalesce(sum(amount) FILTER (WHERE upto <= $3), 0)::bigint, coalesce(sum(amount), 0)::bigint
			  FROM (SELECT build_id, amount, sum(amount) OVER (ORDER BY closed_at, build_id) AS upto
			          FROM earning_now
			         WHERE owner_user_id = $1 AND state = 'payable' AND network = $2 AND amount BETWEEN 1 AND $4) e`,
			owner, Network, room, l.limits.PayoutOwnerPerDay).Scan(&builds, &amount, &due); err != nil {
			return err
		}
		if room < l.limits.PayoutOwnerPerDay && due > room {
			if err := raise(ctx, tx, "payout_limit", today.Format(time.DateOnly), fmt.Sprintf(
				"The payouts of %s have reached the limit of %d GRID for all owners. The rest is paid on the next day. "+
					"If so much is right, raise the limit; if not, stop the owners.",
				today.Format(time.DateOnly), l.limits.PayoutAllPerDay/Grid)); err != nil {
				return err
			}
		}
		if amount < l.limits.PayoutMin {
			return nil
		}
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO owner_payout (owner_user_id, day, wallet, amount, network) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			owner, today, wallet.Address, amount, Network).Scan(&id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO owner_payout_item (payout_id, build_id, amount)
			SELECT $1, build_id, amount FROM earning WHERE build_id = ANY($2) ORDER BY build_id`, id, builds)
		return err
	})
}

// withdraw takes the open payout of an owner back, unless something is signed for it that
// may still pay it. First the lock, then the look: so it sees what was signed until now.
func withdraw(ctx context.Context, tx pgx.Tx, owner uuid.UUID, why string) error {
	if _, err := tx.Exec(ctx, `
		SELECT id FROM owner_payout
		 WHERE owner_user_id = $1 AND paid_at IS NULL AND returned_at IS NULL FOR UPDATE`, owner); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		UPDATE owner_payout p SET returned_at = now(), return_reason = $2
		 WHERE owner_user_id = $1 AND paid_at IS NULL AND returned_at IS NULL
		   AND NOT EXISTS (SELECT 1 FROM payout_attempt a WHERE a.payout_id = p.id AND a.outcome IN ('', 'paid'))`,
		owner, why)
	return err
}

// lookAtPayouts raises an alarm for each payout that nobody has sent for more than a day:
// payout-svc is off or away, or waits for something of which it has raised its own alarm.
func (l *Ledger) lookAtPayouts(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'old_payout', id::text, 'Payout ' || id || ' was approved more than a day ago and is not paid. '
		       || 'Look whether payout-svc runs, and what it says.'
		  FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL AND created_at < now() - interval '1 day'
		    ON CONFLICT (kind, reference) DO NOTHING`)
	return err
}
