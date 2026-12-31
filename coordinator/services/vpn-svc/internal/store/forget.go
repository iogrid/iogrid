package store

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// KnownFor is how long a connection that has ended still says whose it was. The free share of a month is counted from
// these rows, and the longest month has 31 days.
const KnownFor = 31 * 24 * time.Hour

// Forget takes out of the connections that ended long ago whose they were: the number of the customer, the keys and the
// address in the tunnel. Which computer it was, when and how much stays, so that its owner can show that the network was
// at work there. All connections that a customer had on one day get the same new number, which belongs to nobody, so the
// count of customers of a day stays right.
func Forget(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	done, err := pool.Exec(ctx, `
		WITH old AS (
			SELECT id, customer_id, date_trunc($2, created_at, $3) AS day FROM vpn_sessions
			WHERE forgotten_at IS NULL AND created_at < now() - $1::interval
			  AND GREATEST(created_at, last_activity_at, terminated_at, expires_at) < now() - $1::interval
		), nobody AS (
			SELECT customer_id, day, gen_random_uuid() AS number FROM old GROUP BY customer_id, day
		)
		UPDATE vpn_sessions s
		   SET customer_id = nobody.number, customer_wg_public_key = NULL, client_public_key = NULL, inner_ip = NULL,
		       payment_authorization = NULL, mlkem768_key = NULL, mlkem768_answer = NULL, forgotten_at = now()
		  FROM old JOIN nobody USING (customer_id, day)
		 WHERE s.id = old.id`, KnownFor, "day", "UTC")
	if err != nil {
		return 0, fmt.Errorf("forget: %w", err)
	}
	return done.RowsAffected(), nil
}

// ForgetEveryHour does so now and every hour until ctx ends.
func ForgetEveryHour(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	hour := time.NewTicker(time.Hour)
	defer hour.Stop()
	for {
		if n, err := Forget(ctx, pool); err != nil && ctx.Err() == nil {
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
