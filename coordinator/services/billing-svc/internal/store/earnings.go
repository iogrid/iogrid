// earnings.go: store layer for the /provide/earnings headline-card
// surface (#324). Two concerns:
//
//   - PayoutMethod election (per user): see payout_methods table from
//     migration 0005_payout_methods.sql.
//   - What one Mac earned (lifetime, last_30d, last_7d, paid, number of
//     builds): added up from the ledger's earnings, see ADR 0009.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ── PayoutMethod ────────────────────────────────────────────────────

// PayoutMethod mirrors the proto PayoutMethod message. Stored as one
// row per user_id in the payout_methods table.
type PayoutMethod struct {
	UserID             uuid.UUID
	Kind               string // 'UNSPECIFIED' | 'CASH_USDC' | 'FREE_VPN' | 'CHARITY'
	DestinationAddress string
	CharityID          string
	UpdatedAt          time.Time
}

// GetPayoutMethod returns the saved election for a user. When no row
// exists we synthesise an UNSPECIFIED record so callers don't need to
// special-case ErrNotFound — the /provide/earnings page treats
// UNSPECIFIED as "hold $GRID (default)" anyway.
func (s *Store) GetPayoutMethod(ctx context.Context, userID uuid.UUID) (*PayoutMethod, error) {
	const q = `
SELECT user_id, kind, destination_address, charity_id, updated_at
  FROM payout_methods
 WHERE user_id = $1`
	var m PayoutMethod
	err := s.pool.QueryRow(ctx, q, userID).Scan(
		&m.UserID, &m.Kind, &m.DestinationAddress, &m.CharityID, &m.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return &PayoutMethod{
			UserID:    userID,
			Kind:      "UNSPECIFIED",
			UpdatedAt: time.Time{},
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// UpsertPayoutMethod persists the election. Last write wins on user_id.
func (s *Store) UpsertPayoutMethod(ctx context.Context, m PayoutMethod) error {
	const q = `
INSERT INTO payout_methods (user_id, kind, destination_address, charity_id, updated_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (user_id) DO UPDATE SET
    kind                = EXCLUDED.kind,
    destination_address = EXCLUDED.destination_address,
    charity_id          = EXCLUDED.charity_id,
    updated_at          = now()`
	_, err := s.pool.Exec(ctx, q, m.UserID, m.Kind, m.DestinationAddress, m.CharityID)
	return err
}

// ── EarningsSummary aggregation ────────────────────────────────────

// EarningsTotals is what one Mac earned with the builds that were charged, in millionths
// of a GRID. The amounts come from the ledger's table earning (ADR 0009) and from nowhere
// else: usage_event is in US cents, and the rows of the old trial were never charged.
type EarningsTotals struct {
	LifetimeMicros    int64
	Last30DMicros     int64
	Last7DMicros      int64
	PaidMicros        int64
	LifetimeWorkloads int64
	PaidWorkloads     int64
}

// SumProviderEarnings adds up what a Mac earned, for whoever owned it at the time. A build
// that was refunded, that its own owner ordered, or whose owner is not known earned nothing.
func (s *Store) SumProviderEarnings(ctx context.Context, providerID uuid.UUID, now time.Time) (t EarningsTotals, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT coalesce(sum(amount), 0)::bigint / 1000,
		       coalesce(sum(amount) FILTER (WHERE closed_at >= $2), 0)::bigint / 1000,
		       coalesce(sum(amount) FILTER (WHERE closed_at >= $3), 0)::bigint / 1000,
		       coalesce(sum(amount) FILTER (WHERE state = 'paid'), 0)::bigint / 1000,
		       count(DISTINCT build_id), count(DISTINCT build_id) FILTER (WHERE state = 'paid')
		  FROM earning_now WHERE provider_id = $1 AND state NOT IN ('refunded', 'unknown', 'own')`,
		providerID, now.Add(-30*24*time.Hour), now.Add(-7*24*time.Hour),
	).Scan(&t.LifetimeMicros, &t.Last30DMicros, &t.Last7DMicros, &t.PaidMicros, &t.LifetimeWorkloads, &t.PaidWorkloads)
	return t, err
}
