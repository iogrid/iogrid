package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// KnownFor is how long a connection that has ended still says whose it was. The free share of a month is counted from
// these rows, and the longest month has 31 days.
const KnownFor = 31 * 24 * time.Hour

// IsNumber says of a customer that he is no account: he is made from the 16 digits of a phone, and so a UUID of version 5.
func IsNumber(customer uuid.UUID) bool { return customer.Version() == 5 }

// ofNobody empties what else than the customer and the time says whose a connection was.
const ofNobody = `customer_wg_public_key = NULL, client_public_key = NULL, inner_ip = NULL, payment_authorization = NULL,
	mlkem768_key = NULL, mlkem768_answer = NULL, exit_reason = NULL, key_id = NULL, charged_bytes = 0`

// Forget takes out of the connections that ended long ago whose they were: the number of the customer, the keys, which
// device, the address in the tunnel, why it ended, and the time. vpn_months and vpn_stops say when somebody was taken
// off a month or stopped, so the reason would lead from there to the connections of that day. The next connection of a
// phone ends the one before it, so with the times of the two somebody could go from a row without a name to the one that
// has it. Which computer it was, on which day and how much stays, and vpn_traffic_hours says for each hour what a
// computer has passed on.
//
// A connection ended when it was said, or when it expired, or with the last word of the phone that its computer has
// measured, if that was later: nothing ends a tunnel when it expires.
//
// It goes by whole days, so the connections that a customer had on one day are nearly always forgotten together. They
// get the same new number, which belongs to nobody, and the count of customers of that day stays right.
func Forget(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	done, err := pool.Exec(ctx, `
		WITH since AS (
			SELECT date_trunc($2, now(), $3) - $1::interval AS at
		), old AS (
			SELECT s.id, s.customer_id, date_trunc($2, s.created_at, $3) AS day FROM vpn_sessions s, since
			WHERE s.forgotten_at IS NULL AND s.created_at < since.at
			  AND GREATEST(LEAST(s.terminated_at, s.expires_at),
			      (SELECT max(v.handshake_at) FROM vpn_traffic v WHERE v.session_id = s.id), s.created_at) < since.at
			FOR UPDATE OF s SKIP LOCKED
		), nobody AS (
			SELECT customer_id, day, gen_random_uuid() AS number FROM old GROUP BY customer_id, day
		), gone AS (
			-- Not all at the same moment, because the list of connections is read by it, page after page.
			SELECT old.id, nobody.number, day, day + random() * $4::interval AS at FROM old JOIN nobody USING (customer_id, day)
		), measured AS (
			UPDATE vpn_traffic v SET first_at = gone.day, last_at = gone.day, handshake_at = NULL FROM gone WHERE v.session_id = gone.id
		)
		UPDATE vpn_sessions s
		   SET customer_id = gone.number, `+ofNobody+`, forgotten_at = now(),
		       created_at = gone.at, last_activity_at = gone.at, terminated_at = gone.at, expires_at = NULL,
		       billed_at = COALESCE(s.billed_at, now())
		  FROM gone WHERE s.id = gone.id`, KnownFor, "day", "UTC", time.Second)
	if err != nil {
		return 0, fmt.Errorf("forget: %w", err)
	}
	return done.RowsAffected(), nil
}

// ForgetStops takes the number out of the stops that ended long ago: one that was lifted after its number was deleted would
// keep it for ever. An account keeps its own until it is deleted.
func ForgetStops(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		UPDATE vpn_stops SET customer_id = gen_random_uuid()
		 WHERE ended_at < now() - $1::interval AND substr(customer_id::text, 15, 1) = '5'`, KnownFor) // IsNumber
	if err != nil {
		return fmt.Errorf("forget the stops: %w", err)
	}
	return nil
}

// ForgetEveryHour does so now and every hour until ctx ends.
func ForgetEveryHour(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	hour := time.NewTicker(time.Hour)
	defer hour.Stop()
	for {
		n, err := Forget(ctx, pool)
		if err == nil {
			err = ForgetStops(ctx, pool)
		}
		if err == nil {
			_, err = pool.Exec(ctx, `DELETE FROM vpn_refusal_hours WHERE hour < now() - $1::interval`, KnownFor)
		}
		if err == nil {
			_, err = pool.Exec(ctx, `DELETE FROM vpn_network_stops WHERE until <= now()`)
		}
		err = errors.Join(err, forgetGuests(ctx, pool))
		if err != nil && ctx.Err() == nil {
			logger.Error("connections still say whose they were, and should not", slog.String("error", err.Error()))
		} else if n > 0 {
			logger.Info("connections no longer say whose they were", slog.Int64("connections", n))
		}
		select {
		case <-ctx.Done():
			return
		case <-hour.C:
		}
	}
}
