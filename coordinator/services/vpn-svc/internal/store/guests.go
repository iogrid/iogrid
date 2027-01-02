package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// mostGuestsOfOne is how many connections through homes one customer has at the same time, or one device of somebody who
// is signed in. Homes have few places, and nobody is to be at all of them.
const mostGuestsOfOne = 3

// AddGuest makes the connection of somebody who goes out through a home that is somebody else's (package way): the
// session, and what lets the device in. It returns which of the customer's earlier ones have ended for it: those of the
// same device, and the oldest that are too many. The newest one counts, so nobody shuts himself out with connections
// that an app has left behind.
//
// The key of the home stands in the session from the start, and that of the guest does not: a computer that also gives
// the VPN through our server must not take it for one of those.
func AddGuest(ctx context.Context, pool *pgxpool.Pool, session *Session, homeKey string, publicKey, secretHash []byte) (ended []string, err error) {
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := lockMonthsOf(ctx, tx, session.CustomerID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			UPDATE vpn_sessions SET terminated_at = now(), exit_reason = $3, state = 'TERMINATING', last_activity_at = now()
			 WHERE id IN (SELECT id FROM (
				SELECT s.id, g.public_key = $2 AS same, s.key_id IS NOT DISTINCT FROM $5 AS of_key,
				       row_number() OVER (PARTITION BY g.public_key = $2, s.key_id ORDER BY s.created_at DESC, s.id) AS newer
				  FROM vpn_way_guests g JOIN vpn_sessions s ON s.id = g.session_id
				 WHERE s.customer_id = $1 AND s.terminated_at IS NULL) open
			 WHERE same OR of_key AND newer >= $4)
			RETURNING id::text`, session.CustomerID, publicKey, ExitReasonReplaced, mostGuestsOfOne, session.KeyID)
		if err != nil {
			return err
		}
		if ended, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if err := insertSession(ctx, tx, session); err != nil {
			return err
		}
		// Nobody is paid for it: whoever shares has the VPN for nothing.
		if _, err := tx.Exec(ctx, `UPDATE vpn_sessions SET provider_wg_public_key = $2, billed_at = now(), through_home = true WHERE id = $1`, session.ID, homeKey); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO vpn_way_guests (session_id, public_key, secret_hash) VALUES ($1, $2, $3)`, session.ID, publicKey, secretHash)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("add a guest: %w", err)
	}
	return ended, nil
}

// forgetGuests deletes what has let in the guests whose connections are over, and the days of sharing that count no more.
func forgetGuests(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		WITH days AS (DELETE FROM vpn_way_shared WHERE day < (now() AT TIME ZONE 'UTC')::date - 8)
		DELETE FROM vpn_way_guests WHERE session_id IN (
			SELECT id FROM vpn_sessions WHERE terminated_at IS NOT NULL OR expires_at < now())`)
	if err != nil {
		return fmt.Errorf("forget what has let guests in: %w", err)
	}
	return nil
}
