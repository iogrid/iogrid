package ledger

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Share is what the owner of a Mac earns, in percent of the charge (ADR 0009, section 2).
// Each earning keeps its own: a new share counts for the builds that are closed after it.
const Share = 85

// Network is the chain on which what is charged and earned here has its worth.
const Network = "devnet"

// The states of an earning, as the view earning_now counts them.
const (
	Refunded = "refunded"  // given back to the customer
	Unknown  = "unknown"   // nobody told us the owner of the Mac or who ordered the build
	OwnBuild = "own"       // ordered by the owner of the Mac
	Held     = "held"      // an operator stopped the owner, or froze the customer
	Waiting  = "waiting"   // until PayableFrom
	Payable  = "payable"   // goes into the next payout
	InPayout = "in_payout" // approved, on its way
	Paid     = "paid"      // final on the chain
	Credited = "credited"  // went into the balance of the owner
)

// earningNow is the view with that last state of its own. In the view it is a paid one, so that the
// version before this one takes it for what it is: nothing more is to be paid for it.
const earningNow = `(SELECT build_id, part, provider_id, owner_user_id, minutes, charged, amount, closed_at, payable_from,
	       payout_id, paid_at, signature, CASE WHEN credited THEN 'credited' ELSE state END AS state FROM earning_now) n`

// Several is the state of a build whose parts are in more than one.
const Several = "several"

// States are all that an earning can be in; his are those of what the owner has earned.
var (
	his    = []string{Held, Waiting, Payable, InPayout, Paid, Credited}
	States = append([]string{Refunded, Unknown, OwnBuild}, his...)
)

// earnPart writes what the minutes that the hold was just charged have earned, in the same
// transaction: part 0 at its close, part n with its n-th slice.
func (l *Ledger) earnPart(ctx context.Context, tx pgx.Tx, build string, part, minutes, low int, owner, orderedBy *uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO earning (build_id, part, minutes, workspace_id, provider_id, owner_user_id, ordered_by,
		                     charged, share, network, closed_at, payable_from, low_minutes)
		SELECT build_id, $2, $3, workspace_id, provider_id, $4, $5, minutes_cost(price, low_price, $3::int, $9::int),
		       $6, $7, at, at + make_interval(secs => $8), $9
		  FROM (SELECT *, CASE WHEN $2::int = 0 THEN closed_at ELSE renewed_at END AS at
		          FROM credit_hold WHERE build_id = $1) h
		    ON CONFLICT (build_id, part) DO NOTHING`,
		build, part, minutes, owner, orderedBy, Share, Network, l.limits.EarningAge.Seconds(), low)
	return err
}

// earn writes what the close of a build has charged beyond its slices. When the build is
// closed once more it fills in an owner or an orderer that was missing, but changes none.
func (l *Ledger) earn(ctx context.Context, tx pgx.Tx, h Hold, run Run) (*Refusal, error) {
	rest := h.ChargedMinutes - h.EarnedMinutes
	if rest == 0 {
		return nil, nil
	}
	if !h.Refunded {
		if err := l.earnPart(ctx, tx, h.BuildID, 0, rest, h.ChargedLow-h.EarnedLow, run.OwnerID, run.OrderedBy); err != nil {
			return nil, err
		}
	}
	var owner, orderedBy *uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE earning SET owner_user_id = coalesce(owner_user_id, $2), ordered_by = coalesce(ordered_by, $3)
		 WHERE build_id = $1 AND part = 0 RETURNING owner_user_id, ordered_by`,
		h.BuildID, run.OwnerID, run.OrderedBy).Scan(&owner, &orderedBy)
	switch {
	case errors.Is(err, pgx.ErrNoRows): // refunded, and closed before there were earnings
		return nil, nil
	case err != nil:
		return nil, err
	case other(run.OwnerID, owner) || other(run.OrderedBy, orderedBy):
		return &Refusal{Code: OtherContent, Message: "the hold of this build was closed with another owner"},
			raise(ctx, tx, "close_with_other_owner", h.BuildID, "Build "+h.BuildID+
				" was closed with one owner of the Mac and one who ordered it. A later call named somebody else and changed nothing.")
	case owner == nil || orderedBy == nil:
		mac := h.ProviderID.String()
		return nil, raiseAgain(ctx, tx, "earning_without_owner", mac, "Build "+h.BuildID+" was charged, but its close did not say"+
			" who owns Mac "+mac+" or who ordered the build. What it earned is not paid until both are known.", *h.ClosedAt)
	}
	return nil, nil
}

func other(said, known *uuid.UUID) bool { return said != nil && *said != *known }

// paidOut is how much of the charge of a build no refund gives back, because what it earned
// is in a payout: what an owner was paid is never taken from him. The entry of the refund
// takes back what the other parts of the build earned (earning_refunded in the migration 0019).
func paidOut(ctx context.Context, tx pgx.Tx, build string) (charged int64, err error) {
	// A payout that takes a part of this build holds its row until it is written. What it took
	// is seen by the statement after this one.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM earning WHERE build_id = $1 ORDER BY part FOR UPDATE`, build); err != nil {
		return 0, err
	}
	err = tx.QueryRow(ctx, `
		SELECT coalesce(sum(e.charged), 0)::bigint
		  FROM earning e JOIN owner_payout_item i ON i.build_id = e.build_id AND i.part = e.part AND i.held
		 WHERE e.build_id = $1`, build).Scan(&charged)
	return charged, err
}

// StopPayouts keeps an owner from being paid, or ends that. He goes on earning. A payout for
// which nothing was signed yet is taken back; one that is signed runs to its end.
func (l *Ledger) StopPayouts(ctx context.Context, owner uuid.UUID, stopped bool, who, why string) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := lockWallet(ctx, tx, owner); err != nil { // no payout is approved meanwhile
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO owner_payout_stop (owner_user_id, stopped, who, why)
			SELECT $1, $2, $3, $4
			 WHERE $2 <> coalesce((SELECT stopped FROM owner_payout_stop WHERE owner_user_id = $1 ORDER BY id DESC LIMIT 1), false)`,
			owner, stopped, who, why); err != nil || !stopped {
			return err
		}
		if err := lockSends(ctx, tx, owner); err != nil {
			return err
		}
		return withdraw(ctx, tx, `owner_user_id = $1`, owner, "your payouts were stopped")
	})
}

// Sum is how many builds there are of a state, and what they earned together.
type Sum struct {
	Builds int
	Amount int64
}

// Earnings is what one owner earned. Earned is all that is his: what is held, waits, is
// payable, is on its way, was paid and went into his balance.
type Earnings struct {
	Earned      Sum
	States      map[string]Sum // by the state of an earning
	NextPayable *time.Time     // when the next build that waits becomes payable
	Stopped     bool           // an operator stopped the payouts
	InBalance   int64          // how much of the balance of his workspace he earned
	GoesTo      string         // ToBalance or ToWallet
}

// EarningsOf adds up what an owner earned with all his Macs.
func (l *Ledger) EarningsOf(ctx context.Context, owner uuid.UUID) (Earnings, error) {
	e, err := l.earnings(ctx, "owner_user_id", owner)
	if err != nil {
		return Earnings{}, err
	}
	err = l.pool.QueryRow(ctx, `
		SELECT coalesce((SELECT stopped FROM owner_payout_stop WHERE owner_user_id = $1 ORDER BY id DESC LIMIT 1), false)`,
		owner).Scan(&e.Stopped)
	if err != nil {
		return Earnings{}, err
	}
	if e.InBalance, err = l.inBalance(ctx, owner); err != nil {
		return Earnings{}, err
	}
	e.GoesTo, _, err = l.GoesTo(ctx, owner)
	return e, err
}

// PayingOut says whether earnings are paid out, from which amount on, and how much time is
// between two payouts of an owner.
func (l *Ledger) PayingOut() (open bool, from int64, every time.Duration) {
	return l.limits.Payouts, l.limits.PayoutMin, l.limits.PayoutEvery
}

// EarningsOfMac adds up what one Mac earned, for whoever owned it at the time.
func (l *Ledger) EarningsOfMac(ctx context.Context, mac uuid.UUID) (Earnings, error) {
	return l.earnings(ctx, "provider_id", mac)
}

func (l *Ledger) earnings(ctx context.Context, column string, id uuid.UUID) (Earnings, error) {
	// A phone has parts in several states: it is one build of each of them, and one of all.
	rows, err := l.pool.Query(ctx, `
		SELECT state, his, count(DISTINCT build_id), sum(amount)::bigint, min(payable_from)
		  FROM (SELECT *, state = ANY ($2) AS his FROM `+earningNow+` WHERE `+column+` = $1) e
		 GROUP BY GROUPING SETS ((state), (his))`, id, his)
	if err != nil {
		return Earnings{}, err
	}
	e := Earnings{States: map[string]Sum{}}
	var (
		state *string
		all   *bool
		sum   Sum
		first time.Time
	)
	_, err = pgx.ForEachRow(rows, []any{&state, &all, &sum.Builds, &sum.Amount, &first}, func() error {
		switch {
		case state != nil:
			e.States[*state] = sum
			if *state == Waiting {
				next := first
				e.NextPayable = &next
			}
		case *all:
			e.Earned = sum
		}
		return nil
	})
	return e, err
}

// Earning is what one build earned, or the parts of it that were asked for. It never says
// whose build it was. What a refund took back of a build that earned something is left out.
type Earning struct {
	BuildID     string
	ProviderID  uuid.UUID
	From, To    time.Time // when its minutes ran: counted back from each charge, so right to a minute
	Minutes     int
	Charged     int64 // what the customer paid for them
	Amount      int64 // the owner's share of it
	Paid        int64 // of the amount, as the next four; what is left is held back
	Credited    int64
	InPayout    int64
	Payable     int64
	Waiting     int64
	State       string     // or Several
	Phone       bool       // else an app was built
	Program     bool       // it was neither of the two, but a customer's program
	AI          bool       // or answers of AI, which have no minutes
	Running     bool       // of all but a build: it goes on earning
	ClosedAt    time.Time  // when it was charged the last time
	PayableFrom time.Time  // the first of its parts
	WaitsUntil  *time.Time // the last of its parts that wait
	PaidAt      *time.Time // the last of its parts
	Signature   *string    // of the transfer, when it is only one
}

// Which builds EarningBuilds returns. What is empty chooses nothing out.
type Which struct {
	State  string
	Payout *uuid.UUID
	Before string // a build: those that were closed before it
	Limit  int
}

// EarningBuilds returns the builds of an owner, the newest first.
func (l *Ledger) EarningBuilds(ctx context.Context, owner uuid.UUID, which Which) ([]Earning, error) {
	rows, err := l.pool.Query(ctx, `
		WITH e AS (
		    SELECT *, max(closed_at) OVER build AS last, bool_and(state = 'refunded') OVER build AS all_refunded
		      FROM `+earningNow+` WHERE owner_user_id = $1 WINDOW build AS (PARTITION BY build_id))
		SELECT e.build_id, e.provider_id,
		       min(CASE h.kind WHEN 'ai' THEN h.created_at ELSE greatest(e.closed_at - make_interval(mins => e.minutes), h.created_at) END), max(e.closed_at),
		       sum(CASE h.kind WHEN 'ai' THEN 0 ELSE e.minutes END), sum(e.charged)::bigint, sum(e.amount)::bigint,
		       coalesce(sum(e.amount) FILTER (WHERE e.state = 'paid'), 0)::bigint,
		       coalesce(sum(e.amount) FILTER (WHERE e.state = 'credited'), 0)::bigint,
		       coalesce(sum(e.amount) FILTER (WHERE e.state = 'in_payout'), 0)::bigint,
		       coalesce(sum(e.amount) FILTER (WHERE e.state = 'payable'), 0)::bigint,
		       coalesce(sum(e.amount) FILTER (WHERE e.state = 'waiting'), 0)::bigint,
		       CASE count(DISTINCT e.state) WHEN 1 THEN min(e.state) ELSE $6 END, h.first_minutes IS NOT NULL AND h.kind = 'build', h.kind = 'program', h.kind = 'ai', h.closed_at IS NULL,
		       e.last, min(e.payable_from), max(e.payable_from) FILTER (WHERE e.state = 'waiting'), max(e.paid_at),
		       CASE count(DISTINCT e.payout_id) WHEN 1 THEN min(e.signature) END
		  FROM e JOIN credit_hold h ON h.build_id = e.build_id
		 WHERE (e.state = $2 OR ($2 = '' AND (e.state <> 'refunded' OR e.all_refunded)))
		   AND ($3 = '' OR (e.last, e.build_id) <
		        (SELECT max(closed_at), $3 FROM earning WHERE build_id = $3 AND owner_user_id = $1))
		   AND ($4::uuid IS NULL OR e.payout_id = $4)
		 GROUP BY e.build_id, e.provider_id, e.last, h.first_minutes, h.kind, h.closed_at
		 ORDER BY e.last DESC, e.build_id DESC LIMIT $5`,
		owner, which.State, which.Before, which.Payout, which.Limit, Several)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Earning, error) {
		var e Earning
		err := row.Scan(&e.BuildID, &e.ProviderID, &e.From, &e.To, &e.Minutes, &e.Charged, &e.Amount,
			&e.Paid, &e.Credited, &e.InPayout, &e.Payable, &e.Waiting, &e.State, &e.Phone, &e.Program, &e.AI, &e.Running,
			&e.ClosedAt, &e.PayableFrom, &e.WaitsUntil, &e.PaidAt, &e.Signature)
		return e, err
	})
}

// Payout is one payout of an owner: on its way until it is paid or returned.
type Payout struct {
	ID           uuid.UUID
	Wallet       string
	Builds       int
	Amount       int64
	CreatedAt    time.Time
	PaidAt       *time.Time
	Signature    *string // of the transfer that is final on the chain
	ReturnedAt   *time.Time
	ReturnReason string
}

// PayoutsOf returns the 100 newest payouts to the wallets of an owner of what he earned.
func (l *Ledger) PayoutsOf(ctx context.Context, owner uuid.UUID) ([]Payout, error) {
	rows, err := l.pool.Query(ctx, `
		SELECT p.id, p.wallet, (SELECT count(DISTINCT build_id) FROM owner_payout_item i WHERE i.payout_id = p.id), p.amount, p.created_at,
		       p.paid_at, p.signature, p.returned_at, p.return_reason
		  FROM owner_payout p WHERE p.owner_user_id = $1 AND `+earned+` ORDER BY p.created_at DESC, p.id LIMIT 100`, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Payout, error) {
		var p Payout
		err := row.Scan(&p.ID, &p.Wallet, &p.Builds, &p.Amount, &p.CreatedAt, &p.PaidAt, &p.Signature, &p.ReturnedAt, &p.ReturnReason)
		return p, err
	})
}

// checkBooks compares what the triggers and the code should have kept in step, and raises
// an alarm for each build, each payout and each balance where that is not so.
func (l *Ledger) checkBooks(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'books_do_not_balance', reference, text FROM (
		    SELECT h.build_id AS reference, 'Build ' || h.build_id ||
		           ' was charged, but the ledger has no earning for it.' AS text
		      FROM credit_hold h LEFT JOIN earning e ON e.build_id = h.build_id
		     WHERE h.charged_minutes > 0 AND e.build_id IS NULL
		       AND NOT EXISTS (SELECT 1 FROM credit_entry r WHERE r.kind = 'refund' AND r.reference = h.build_id)
		    UNION ALL
		    SELECT h.build_id, 'Build ' || h.build_id || ': its earning does not fit its charge and its refund.'
		      FROM earning e JOIN credit_hold h ON h.build_id = e.build_id
		     GROUP BY h.build_id
		    HAVING sum(e.minutes) <> greatest(h.charged_minutes, h.earned_minutes)
		        OR sum(e.low_minutes) <> CASE WHEN h.closed_at IS NULL THEN h.earned_low ELSE h.charged_low END
		        OR sum(e.charged) <> sum(minutes_cost(h.price, h.low_price, e.minutes, e.low_minutes))
		        OR bool_or(e.provider_id <> h.provider_id)
		        OR coalesce(sum(e.charged) FILTER (WHERE e.reversed_at IS NOT NULL), 0) <>
		           coalesce((SELECT sum(r.available) FROM credit_entry r WHERE r.kind = 'refund' AND r.reference = h.build_id), 0)
		    UNION ALL
		    -- Each minute at the full price that a phone was charged is one of its days, once.
		    SELECT phone, 'Phone ' || phone || ' was charged ' || coalesce(h.minutes, 0) || ' minutes at the full price, and its days have ' ||
		           coalesce(d.minutes, 0) || '.'
		      FROM (SELECT workspace_id, phone_id AS phone, sum(greatest(charged_minutes - charged_low, earned_minutes - earned_low)) AS minutes
		              FROM credit_hold WHERE phone_id <> '' GROUP BY workspace_id, phone_id) h
		      FULL JOIN (SELECT workspace_id, phone_id AS phone, sum(minutes) AS minutes
		                   FROM phone_day GROUP BY workspace_id, phone_id) d USING (workspace_id, phone)
		     WHERE coalesce(h.minutes, 0) <> coalesce(d.minutes, 0)
		    UNION ALL
		    SELECT p.id::text, 'Payout ' || p.id || ' does not fit its builds.'
		      FROM owner_payout p
		     WHERE `+noSend+` AND (EXISTS (SELECT 1 FROM owner_payout_item i JOIN earning e ON e.build_id = i.build_id AND e.part = i.part
		                    WHERE i.payout_id = p.id AND (i.amount <> e.amount OR e.owner_user_id IS DISTINCT FROM p.owner_user_id
		                       OR i.held <> (p.returned_at IS NULL) OR (i.held AND e.reversed_at IS NOT NULL)))
		        OR p.amount IS DISTINCT FROM (SELECT sum(i.amount) FROM owner_payout_item i WHERE i.payout_id = p.id))
		    UNION ALL
		    -- What went into a balance is what the parts of the builds earned, and came in once.
		    SELECT id, 'What went into a balance, ' || id || ', does not fit what was earned.'
		      FROM (SELECT id::text FROM owner_payout WHERE wallet = 'balance'
		            UNION SELECT payout_id::text FROM earning_credit
		            UNION SELECT reference FROM credit_entry WHERE kind = 'earned') c
		     WHERE CASE WHEN id ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN NOT earning_credit_fits(id::uuid) ELSE true END
		    UNION ALL
		    -- What was sent left the balance once, and is back in it when its payout is returned.
		    SELECT coalesce(s.id::text, e.reference), 'What was sent to a wallet, ' || coalesce(s.id::text, e.reference) || ', does not fit its entries.'
		      FROM (SELECT s.id, s.workspace_id, s.amount, p.amount AS paid, p.returned_at
		              FROM wallet_send s JOIN owner_payout p ON p.id = s.payout_id) s
		      FULL JOIN (SELECT reference, min(workspace_id::text) AS workspace_id, count(DISTINCT workspace_id) AS spaces,
		                        sum(available) FILTER (WHERE kind = 'send') AS gone, sum(available) FILTER (WHERE kind = 'send_back') AS back
		                   FROM credit_entry WHERE kind IN ('send', 'send_back') GROUP BY reference) e ON e.reference = s.id::text
		     WHERE s.id IS NULL OR e.reference IS NULL OR e.spaces <> 1 OR e.workspace_id <> s.workspace_id::text OR s.paid <> s.amount
		        OR e.gone IS DISTINCT FROM -s.amount OR e.back IS DISTINCT FROM CASE WHEN s.returned_at IS NOT NULL THEN s.amount END
		    UNION ALL
		    -- A slice reserves without an entry, so an open phone holds more than its entries say.
		    SELECT a.workspace_id::text, 'The balance of workspace ' || a.workspace_id || ' does not fit its entries and its open holds.'
		      FROM credit_account a
		      LEFT JOIN (SELECT workspace_id, sum(available) AS available, sum(reserved) AS reserved
		                   FROM credit_entry GROUP BY workspace_id) e USING (workspace_id)
		      LEFT JOIN (SELECT workspace_id, sum(minutes_cost(price, low_price, reserved_minutes, reserved_low)
		                                          - minutes_cost(price, low_price, first_minutes, first_low)) AS slices FROM credit_hold
		                  WHERE closed_at IS NULL AND first_minutes IS NOT NULL GROUP BY workspace_id) h USING (workspace_id)
		     WHERE a.available <> coalesce(e.available, 0) - coalesce(h.slices, 0)
		        OR a.reserved <> coalesce(e.reserved, 0) + coalesce(h.slices, 0)
		) wrong
		    ON CONFLICT (kind, reference) DO NOTHING`)
	return err
}
