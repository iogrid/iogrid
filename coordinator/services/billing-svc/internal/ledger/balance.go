package ledger

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Balance is what a customer sees of the credit of his workspace. One that has none yet has zeros.
type Balance struct {
	Available, Reserved int64 // Reserved is held for what runs now
	Frozen              bool
	Price               int64  // of a minute of an iOS build, 0 while there is none
	Low                 bool   // Available is less than a build holds that names no limit of its own
	Lines               []Line // the 50 newest
}

// Line is one thing that made the credit of a workspace more or less for good. What still runs has none.
type Line struct {
	ID      int64
	At      time.Time
	Kind    string     // grant, topup, takeback, refund, close: what a build used, storage, earned, vpn, vpn_gb: the VPN of one day, or send and send_back
	Amount  int64      // less than nothing for what went out
	Minutes int        // of a build, a phone or a program
	GB      int        // of storage: so much was kept for a phone on that day
	Phone   bool       // it was a phone in the browser and no build
	Test    bool       // nobody paid for it
	TopUp   *uuid.UUID // the purchase that it is, when he knows it
	EndsIn  string     // of a send and what came back: the last four characters of the wallet
	State   string     // of a send: how far it is
	Sent    *string    // of one that has arrived: the signature of its transfer
	Reason  string     // why it came back
	Builds  int        // of earned: so many builds, phones and programs brought it on that day
	Phones  int
	Program bool // it was a customer's program, and neither a phone nor a build
	// Programs of earned: so many runs of programs.
	Programs int
	// AI: it was answers of AI, or some of what was earned came from them.
	AI bool
}

// usualMinutes is what a build holds that names no limit of its own (build-gateway, DefaultTimeoutSecs).
const usualMinutes = 60

// Balance reads the numbers and the lines at one moment, so that they fit together.
func (l *Ledger) Balance(ctx context.Context, workspace uuid.UUID) (Balance, error) {
	var b Balance
	err := pgx.BeginTxFunc(ctx, l.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT available, reserved, frozen_at IS NOT NULL FROM credit_account WHERE workspace_id = $1`,
			workspace).Scan(&b.Available, &b.Reserved, &b.Frozen)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT amount FROM price WHERE item = 'ios_build_minute'`).Scan(&b.Price)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		b.Low = b.Available < usualMinutes*b.Price
		// A hold moves credit from one side to the other: together that is nothing, and no line.
		// Of builds only the hold of a phone can grow, and that one has first_minutes.
		rows, err := tx.Query(ctx, `
			SELECT e.id, e.created_at, e.kind, e.available + e.reserved,
			       CASE WHEN e.kind = 'close' AND h.kind <> 'ai' THEN coalesce(h.charged_minutes, 0) ELSE 0 END,
			       CASE e.kind WHEN 'storage' THEN split_part(e.why, ' ', 1)::int ELSE 0 END,
			       coalesce(h.first_minutes IS NOT NULL AND h.kind = 'build', false), coalesce(m.simulated, false), m.topup_id,
			       coalesce(right(p.wallet, 4), ''),
			       CASE WHEN e.kind <> 'send' THEN '' WHEN p.paid_at IS NOT NULL THEN 'arrived'
			            WHEN p.returned_at IS NOT NULL THEN 'came_back' ELSE 'on_its_way' END,
			       p.signature, CASE e.kind WHEN 'send_back' THEN e.why ELSE '' END, 0::bigint, 0::bigint,
			       coalesce(h.kind = 'program', false), 0::bigint, coalesce(h.kind = 'ai', false)
			  FROM credit_entry e
			  LEFT JOIN credit_hold h ON e.kind IN ('close', 'refund') AND h.build_id = e.reference
			  LEFT JOIN ping_money m ON e.kind = 'topup' AND m.id = e.reference
			  LEFT JOIN wallet_send s ON s.id = CASE WHEN e.kind IN ('send', 'send_back') THEN e.reference::uuid END
			  LEFT JOIN owner_payout p ON p.id = s.payout_id
			 WHERE e.id IN ((SELECT id FROM credit_entry
			                  WHERE workspace_id = $1 AND available + reserved <> 0 AND kind NOT IN ('storage', 'earned', 'vpn_gb') ORDER BY id DESC LIMIT 50)
			                UNION ALL -- the data of a few phones, day after day, would push out what he bought
			                (SELECT id FROM credit_entry
			                  WHERE workspace_id = $1 AND kind = 'storage' ORDER BY id DESC LIMIT 50)
			                UNION ALL -- and so would the VPN
			                (SELECT id FROM credit_entry
			                  WHERE workspace_id = $1 AND kind = 'vpn_gb' ORDER BY id DESC LIMIT 50))
			UNION ALL -- what he earned comes in many times a day: one line for a day
			SELECT d.id, d.at, 'earned', d.amount, 0, 0, false, false, NULL, '', '', NULL, '', n.builds, n.phones, false, n.programs, n.ai
			  FROM (SELECT max(id) AS id, max(created_at) AS at, sum(available)::bigint AS amount, array_agg(reference::uuid) AS credits
			          FROM credit_entry WHERE workspace_id = $1 AND kind = 'earned'
			         GROUP BY (created_at AT TIME ZONE 'UTC')::date ORDER BY 1 DESC LIMIT 50) d
			 CROSS JOIN LATERAL (
			       SELECT count(DISTINCT i.build_id) FILTER (WHERE h.kind = 'build' AND h.first_minutes IS NULL) AS builds,
			              count(DISTINCT coalesce(nullif(h.phone_id, ''), h.build_id)) FILTER (WHERE h.kind = 'build' AND h.first_minutes IS NOT NULL) AS phones,
			              count(DISTINCT i.build_id) FILTER (WHERE h.kind = 'program') AS programs,
			              coalesce(bool_or(h.kind = 'ai'), false) AS ai
			         FROM owner_payout_item i JOIN credit_hold h ON h.build_id = i.build_id
			        WHERE i.payout_id = ANY (d.credits)) n
			 ORDER BY 1 DESC`, workspace)
		if err != nil {
			return err
		}
		b.Lines, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Line])
		return err
	})
	return b, err
}
