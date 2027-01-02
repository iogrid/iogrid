package store

import (
	"context"
	"fmt"
	"time"
)

// Why a phone that asked could not be connected.
const (
	RefusedNoComputer = "no_peer"
	RefusedNoKind     = "no_kind"            // none of the kind that was asked for
	RefusedFull       = "all_addresses_used" // every computer there is full
	RefusedShareUsed  = "share_used"
	RefusedEmpty      = ExitReasonBalanceEmpty  // of a signed-in device, as the next one
	RefusedFrozen     = ExitReasonAccountFrozen // we have stopped the account
	RefusedStopped    = "stopped"
	RefusedTooManyNew = "too_many_new"    // a new number, just after too many others from the same network
	RefusedNetwork    = "network_stopped" // a new number, and an administrator has stopped those of its network
	RefusedFault      = "internal_error"
)

// CountRefusal notes that a phone asked for a place and could not be connected. A place where we have no computer is
// counted without its name: it is what somebody has sent us.
func (p *Postgres) CountRefusal(ctx context.Context, region, why string) error {
	if _, err := p.pool.Exec(ctx, `
		WITH hour AS (
			INSERT INTO vpn_refusal_hours AS h (hour, why, times) VALUES (date_trunc('hour', now()), $2, 1)
			ON CONFLICT (hour, why) DO UPDATE SET times = h.times + 1
		)
		INSERT INTO vpn_refusals AS r (day, region, why, times)
		SELECT (now() AT TIME ZONE $3)::date, COALESCE((SELECT region FROM vpn_providers WHERE region = $1 LIMIT 1), $4), $2, 1
		ON CONFLICT (day, region, why) DO UPDATE SET times = r.times + 1`, region, why, "UTC", ""); err != nil {
		return fmt.Errorf("count a refusal: %w", err)
	}
	return nil
}

// CountRefusal: the store without a database keeps no counts.
func (m *Memory) CountRefusal(context.Context, string, string) error { return nil }

// Refusal is how often one day (UTC) had phones that could not be connected to one place, for one reason.
type Refusal struct {
	Day    time.Time `json:"day"`
	Region string    `json:"region"`
	Why    string    `json:"why"`
	Times  int64     `json:"times"`
}

func (t *Traffic) Refusals(ctx context.Context, days int) ([]Refusal, error) {
	return list[Refusal](ctx, t.pool, `
		SELECT day::timestamp AT TIME ZONE $1, region, why, times FROM vpn_refusals
		WHERE day > (now() AT TIME ZONE $1)::date - $2::int ORDER BY day, region, why`, "UTC", days)
}
