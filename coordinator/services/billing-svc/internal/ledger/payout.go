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

// noSend is true for a payout p of what an owner earned, and false for what a customer sent. earned
// is true for one that goes to his wallet, and false also for what went into his balance.
const (
	noSend = `NOT EXISTS (SELECT 1 FROM wallet_send s WHERE s.payout_id = p.id)`
	earned = `p.wallet <> 'balance' AND ` + noSend
)

// nextPayout is true for a wallet w whose owner may get a payout now: none of his is open, and
// the last one is as old as the rhythm, $1. Each payout that came back from this wallet since
// the last paid one doubles the wait, up to a day, so that a wallet which cannot take GRID does
// not cost a fee and an alarm every few minutes. The rhythm is only a rhythm: that no build is
// paid twice is the work of payout_item_once and of the signed attempt. So a payout dated in the
// future, from a time when the clock of the database was ahead, holds nothing up. What he sent
// himself is no part of the rhythm, but he waits while it is on its way.
const nextPayout = `NOT EXISTS (
	SELECT 1 FROM owner_payout p
	 WHERE p.owner_user_id = w.owner_user_id
	   AND ((p.paid_at IS NULL AND p.returned_at IS NULL)
	     OR ` + earned + ` AND p.created_at <= clock_timestamp() AND p.created_at > now() - greatest($1::interval, least(interval '24 hours', $1::interval * power(2, (
	            SELECT least(count(*), 20) FROM owner_payout r
	             WHERE NOT EXISTS (SELECT 1 FROM wallet_send s WHERE s.payout_id = r.id) AND r.owner_user_id = w.owner_user_id AND r.wallet = w.wallet AND r.returned_at IS NOT NULL
	               AND r.created_at > coalesce((SELECT max(o.created_at) FROM owner_payout o
	                                             WHERE o.owner_user_id = w.owner_user_id AND o.wallet <> 'balance' AND o.paid_at IS NOT NULL
	                                               AND o.created_at <= clock_timestamp()), '-infinity')))))))`

// makePayouts approves one payout for each owner who has one due, and whose earnings go to his
// wallet. When it fails for one owner, the others still get theirs.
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
		 WHERE e.state = 'payable' AND e.network = $2 AND e.amount <= $4 AND `+toWallet("e.owner_user_id")+` AND `+nextPayout+`
		 GROUP BY e.owner_user_id HAVING sum(e.amount) >= $3
		 ORDER BY min(e.closed_at)`, l.limits.PayoutEvery, Network, l.limits.PayoutMin, l.limits.PayoutOwnerPerDay)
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
// in a day: a payout takes a build, or a part of a phone, whole, so no day would ever have room
// for it. The payouts leave it out, and the builds after it are paid.
func (l *Ledger) lookForTooLarge(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'payout_too_large', build_id, 'The share of build ' || build_id || ' is ' || ceil(amount / $3::bigint::numeric)
		       || ' GRID, more than the ' || $2::bigint / $3::bigint || ' GRID that an owner gets in a day. It is not paid, '
		       || 'the other builds are. If it is right, raise the limit; if not, refund it.'
		  FROM earning_now e WHERE state = 'payable' AND network = $1 AND amount > $2::bigint AND `+toWallet("e.owner_user_id")+`
		    ON CONFLICT (kind, reference) DO NOTHING`, Network, l.limits.PayoutOwnerPerDay, int64(Grid))
	return err
}

// approve writes one payout with its builds, the oldest first, as many as the limits of this
// day, for this owner and for all, leave room for.
func (l *Ledger) approve(ctx context.Context, owner uuid.UUID) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		// One approval after another: each counts against the limit for all.
		if err := lockPayouts(ctx, tx); err != nil {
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
		var due bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM payout_wallet_now w WHERE w.owner_user_id = $2 AND w.usable AND `+toWallet("w.owner_user_id")+` AND `+nextPayout+`)`,
			l.limits.PayoutEvery, owner).Scan(&due); err != nil {
			return err
		}
		if !wallet.Usable || !due {
			return nil
		}
		d, err := l.paidToday(ctx, tx, owner)
		if err != nil {
			return err
		}
		today, ownRoom, allRoom := d.today, l.limits.PayoutOwnerPerDay-d.own, l.limits.PayoutAllPerDay-d.all
		var builds []string
		var parts []int
		var amount, sum int64
		if err := tx.QueryRow(ctx, `
			SELECT coalesce(array_agg(build_id ORDER BY upto) FILTER (WHERE upto <= $3), '{}'),
			       coalesce(array_agg(part ORDER BY upto) FILTER (WHERE upto <= $3), '{}'),
			       coalesce(sum(amount) FILTER (WHERE upto <= $3), 0)::bigint, coalesce(sum(amount), 0)::bigint
			  FROM (SELECT build_id, part, amount, sum(amount) OVER (ORDER BY closed_at, build_id, part) AS upto
			          FROM earning_now
			         WHERE owner_user_id = $1 AND state = 'payable' AND network = $2 AND amount BETWEEN 1 AND $4) e`,
			owner, Network, min(ownRoom, allRoom), l.limits.PayoutOwnerPerDay).Scan(&builds, &parts, &amount, &sum); err != nil {
			return err
		}
		if allRoom < ownRoom && sum > allRoom {
			if err := raise(ctx, tx, "payout_limit", today.Format(time.DateOnly), fmt.Sprintf(
				"The payouts of %s have reached the limit of %d GRID for all owners. The rest is paid on the next day. "+
					"If so much is right, raise the limit; if not, stop the owners.",
				today.Format(time.DateOnly), l.limits.PayoutAllPerDay/Grid)); err != nil {
				return err
			}
		}
		// Too little for a payout waits for more. But when more is there, and a whole day has no
		// room for both, the little goes out alone: else nothing would ever go out again.
		if amount == 0 || amount < l.limits.PayoutMin &&
			(sum < l.limits.PayoutMin || min(ownRoom, allRoom) < l.limits.PayoutOwnerPerDay) {
			return nil
		}
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO owner_payout (owner_user_id, day, wallet, amount, network) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			owner, today, wallet.Address, amount, Network).Scan(&id); err != nil {
			return err
		}
		return takeParts(ctx, tx, id, builds, parts)
	})
}

// takeParts puts the parts of the builds into a payout, always in the same order: each locks its part.
func takeParts(ctx context.Context, tx pgx.Tx, payout uuid.UUID, builds []string, parts []int) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO owner_payout_item (payout_id, build_id, part, amount)
		SELECT $1, build_id, part, amount
		  FROM earning JOIN unnest($2::text[], $3::int[]) AS taken (build_id, part) USING (build_id, part)
		 ORDER BY build_id, part`, payout, builds, parts)
	return err
}

// lockPayouts lets one approval follow the other: each counts against the limit for all.
func lockPayouts(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('owner_payout', 0))`)
	return err
}

// ofDay is what is paid today: to one owner, to all, and of that what customers sent.
type ofDay struct {
	today          time.Time
	own, all, sent int64
}

// paidToday adds it up. payout-svc counts a payout on the day on which it signs it. So it counts
// here on that day too, and as long as it is open on every day: what is approved never waits
// there for a limit that was not seen here. What went into a balance left nobody's wallet.
func (l *Ledger) paidToday(ctx context.Context, tx pgx.Tx, owner uuid.UUID) (d ofDay, err error) {
	err = tx.QueryRow(ctx, `
		SELECT d.today, coalesce(sum(p.amount) FILTER (WHERE p.owner_user_id = $1), 0)::bigint,
		       coalesce(sum(p.amount), 0)::bigint, coalesce(sum(p.amount) FILTER (WHERE s.id IS NOT NULL), 0)::bigint
		  FROM (SELECT (now() AT TIME ZONE 'UTC')::date AS today) d
		  LEFT JOIN owner_payout p ON p.returned_at IS NULL AND p.wallet <> 'balance' AND (p.day = d.today OR p.paid_at IS NULL OR EXISTS (
		       SELECT 1 FROM payout_attempt a WHERE a.payout_id = p.id AND a.day = d.today AND a.outcome IN ('', 'paid')))
		  LEFT JOIN wallet_send s ON s.payout_id = p.id
		 GROUP BY d.today`, owner).Scan(&d.today, &d.own, &d.all, &d.sent)
	return d, err
}

// withdraw takes open payouts back, unless something is signed for one that may still pay it:
// those for which which is true, with $1 in it. First the lock, then the look: so it sees what
// was signed until now. Where they may be what somebody sent, the account is locked already.
func withdraw(ctx context.Context, tx pgx.Tx, which string, id uuid.UUID, why string) error {
	if _, err := tx.Exec(ctx, `
		SELECT id FROM owner_payout
		 WHERE `+which+` AND paid_at IS NULL AND returned_at IS NULL ORDER BY id FOR UPDATE`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		UPDATE owner_payout p SET returned_at = now(), return_reason = $2
		 WHERE `+which+` AND paid_at IS NULL AND returned_at IS NULL
		   AND NOT EXISTS (SELECT 1 FROM payout_attempt a WHERE a.payout_id = p.id AND a.outcome IN ('', 'paid'))`,
		id, why)
	return err
}

// lookAtPayouts raises an alarm for each payout that nobody has sent for more than a day:
// payout-svc is off or away, or waits for something of which it has raised its own alarm.
// It raises one more, once a day, when an owner who should have got a payout got none: his
// wallet could be paid, and enough was payable, for longer than the rhythm and a day.
func (l *Ledger) lookAtPayouts(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'old_payout', id::text, 'Payout ' || id || ' was approved more than a day ago and is not paid. '
		       || 'Look whether payout-svc runs, and what it says.'
		  FROM owner_payout WHERE paid_at IS NULL AND returned_at IS NULL AND created_at < now() - interval '1 day'
		    ON CONFLICT (kind, reference) DO NOTHING`)
	if err != nil || !l.limits.Payouts {
		return err
	}
	_, err = l.pool.Exec(ctx, `
		WITH late AS (SELECT now() - interval '1 day' - $1::interval AS since),
		waits AS (
		    SELECT e.owner_user_id, min(e.payable_from) AS first
		      FROM late, earning_now e
		      JOIN payout_wallet_now w ON w.owner_user_id = e.owner_user_id AND w.network = e.network
		     WHERE e.state = 'payable' AND e.network = $2 AND e.amount <= $4 AND `+toWallet("e.owner_user_id")+`
		       AND e.payable_from < late.since AND w.usable_at < late.since
		       AND NOT EXISTS (SELECT 1 FROM owner_payout p
		                        WHERE p.owner_user_id = e.owner_user_id AND p.created_at BETWEEN late.since AND now() AND `+earned+`)
		     GROUP BY e.owner_user_id HAVING sum(e.amount) >= $3)
		INSERT INTO alarm (kind, reference, text)
		SELECT 'owner_waits', ((now() AT TIME ZONE 'UTC')::date)::text,
		       count(*) || ' owner(s) of Macs have earned enough for a payout for more than a day and got none. '
		       || 'The one who waits longest is ' || (array_agg(owner_user_id ORDER BY first))[1]
		       || '. Look whether the limit of the day for all is used up every day, and what billing-svc says.'
		  FROM waits HAVING count(*) > 0
		    ON CONFLICT (kind, reference) DO NOTHING`,
		l.limits.PayoutEvery, Network, l.limits.PayoutMin, l.limits.PayoutOwnerPerDay)
	return err
}
