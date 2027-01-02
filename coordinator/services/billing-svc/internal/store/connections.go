package store

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// ConnectionsKnownFor is how long the use of the VPN still says which customer had which connection. It is the time of
// KnownFor in vpn-svc, which takes the customer out of its own rows then: a row that stays here would give him back.
const ConnectionsKnownFor = 31 * 24 * time.Hour

// ForgetConnections deletes what the use of the VPN says about connections that ended long ago. How much a computer has
// passed on stands in vpn-svc, without the customer. A connection with a price stays, for what its computer has passed
// on, with its own number in place of the customer and with the day: every connection of more than some megabytes has one.
// How much is counted of a connection that is paid by the gigabyte goes too.
func (s *Store) ForgetConnections(ctx context.Context) (n int64, err error) {
	err = s.pool.QueryRow(ctx, `
		WITH old AS (
			SELECT id, cost_cents = 0 AS free FROM usage_event
			 WHERE workload_type = $1 AND recorded_at < now() - $2::interval
			   AND (cost_cents = 0 OR workspace_id <> workload_id OR recorded_at <> date_trunc($3, recorded_at, $4))
		), gone AS (
			DELETE FROM usage_event u USING old WHERE u.id = old.id AND old.free RETURNING 1
		), nobody AS (
			UPDATE usage_event u SET workspace_id = workload_id, recorded_at = date_trunc($3, recorded_at, $4)
			  FROM old WHERE u.id = old.id AND NOT old.free RETURNING 1
		), counted AS (
			DELETE FROM vpn_use WHERE day < ((now() - $2::interval) AT TIME ZONE 'UTC')::date RETURNING 1
		)
		SELECT (SELECT count(*) FROM gone) + (SELECT count(*) FROM nobody) + (SELECT count(*) FROM counted)`,
		"BANDWIDTH_VPN", ConnectionsKnownFor, "day", "UTC").Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("forget the connections: %w", err)
	}
	return n, nil
}

// ForgetConnectionsEveryHour does so now and every hour until ctx ends.
func (s *Store) ForgetConnectionsEveryHour(ctx context.Context, logger *slog.Logger) {
	hour := time.NewTicker(time.Hour)
	defer hour.Stop()
	for {
		if n, err := s.ForgetConnections(ctx); err != nil && ctx.Err() == nil {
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
