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
// passed on stands in vpn-svc, without the customer. A connection that has cost something stays: it belongs to a bill.
func (s *Store) ForgetConnections(ctx context.Context) (int64, error) {
	done, err := s.pool.Exec(ctx, `
		DELETE FROM usage_event
		 WHERE workload_type = $1 AND cost_cents = 0 AND recorded_at < now() - $2::interval`,
		"BANDWIDTH_VPN", ConnectionsKnownFor)
	if err != nil {
		return 0, fmt.Errorf("forget the connections: %w", err)
	}
	return done.RowsAffected(), nil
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
