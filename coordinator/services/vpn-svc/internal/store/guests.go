package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AddGuest makes the connection of somebody who goes out through a home that is somebody else's (package way): the
// session, and what lets the device in. Earlier connections of the same device through a home end; it returns how many.
//
// The key of the home stands in the session from the start, and that of the guest does not: a computer that also gives
// the VPN through our server must not take it for one of those.
func AddGuest(ctx context.Context, pool *pgxpool.Pool, session *Session, homeKey string, publicKey, secretHash []byte) (replaced int, err error) {
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := lockMonthsOf(ctx, tx, session.CustomerID); err != nil {
			return err
		}
		ended, err := tx.Exec(ctx, `
			UPDATE vpn_sessions SET terminated_at = now(), exit_reason = $3, state = 'TERMINATING', last_activity_at = now()
			 WHERE customer_id = $1 AND terminated_at IS NULL
			   AND id IN (SELECT session_id FROM vpn_way_guests WHERE public_key = $2)`, session.CustomerID, publicKey, ExitReasonReplaced)
		if err != nil {
			return err
		}
		replaced = int(ended.RowsAffected())
		if err := insertSession(ctx, tx, session); err != nil {
			return err
		}
		// Nobody is paid for it: whoever shares has the VPN for nothing.
		if _, err := tx.Exec(ctx, `UPDATE vpn_sessions SET provider_wg_public_key = $2, billed_at = now() WHERE id = $1`, session.ID, homeKey); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO vpn_way_guests (session_id, public_key, secret_hash) VALUES ($1, $2, $3)`, session.ID, publicKey, secretHash)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("add a guest: %w", err)
	}
	return replaced, nil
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
