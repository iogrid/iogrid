package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// NetworkStop says that no new free numbers come from a network.
type NetworkStop struct {
	Network string     `json:"network"`
	Why     string     `json:"why"`
	At      time.Time  `json:"stopped_at"`
	Until   *time.Time `json:"until"` // nil: until somebody lifts it
}

// NetworkStops are the networks that an administrator has stopped. One whose time is over does not count, also before
// ForgetEveryHour has deleted it.
type NetworkStops struct{ pool *pgxpool.Pool }

func NewNetworkStops(pool *pgxpool.Pool) *NetworkStops { return &NetworkStops{pool} }

const stillHolds = `(until IS NULL OR until > now())`

func (s *NetworkStops) Has(ctx context.Context, network string) (is bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_network_stops WHERE network = $1 AND `+stillHolds+`)`, network).Scan(&is)
	if err != nil {
		return false, fmt.Errorf("whether a network is stopped: %w", err)
	}
	return is, nil
}

// All are the networks that are stopped now, the newest first.
func (s *NetworkStops) All(ctx context.Context) ([]NetworkStop, error) {
	return list[NetworkStop](ctx, s.pool, `SELECT network, why, stopped_at, until FROM vpn_network_stops WHERE `+stillHolds+` ORDER BY stopped_at DESC, network`)
}

// Stop stops a network for so long, and with 0 until somebody lifts it. It takes the place of a stop that holds.
func (s *NetworkStops) Stop(ctx context.Context, network, why string, lasts time.Duration) error {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO vpn_network_stops (network, why, until) VALUES ($1, $2, now() + NULLIF($3::interval, interval '0'))
		ON CONFLICT (network) DO UPDATE SET why = excluded.why, stopped_at = excluded.stopped_at, until = excluded.until`,
		network, why, lasts); err != nil {
		return fmt.Errorf("stop a network: %w", err)
	}
	return nil
}

func (s *NetworkStops) Lift(ctx context.Context, network string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM vpn_network_stops WHERE network = $1`, network); err != nil {
		return fmt.Errorf("lift the stop of a network: %w", err)
	}
	return nil
}
