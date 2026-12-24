// earnings.go: store layer for the /provide/earnings headline-card
// surface (#324). Two concerns:
//
//   - PayoutMethod election (per user): see payout_methods table from
//     migration 0005_payout_methods.sql.
//   - Derived earnings totals (lifetime, last_30d, last_7d, pending,
//     workload count): aggregated off the existing usage_event rows.
//     Phase 0 has no real metering, so every aggregation collapses to
//     zero — which is the contract the empty-state UI #312/#315 expects.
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

// EarningsTotals captures the five numeric rollups the headline cards
// render. cost_cents in the underlying usage_event table mirrors the
// $GRID ledger micros for Phase-0 native-currency earnings (#312); we
// surface micros directly so the proto-side Money.micros lines up.
//
// The provider's shares in the two ledgers (grid_build_settlement and
// grid_settlement) are added on top, see #758.
type EarningsTotals struct {
	LifetimeMicros      int64
	Last30DMicros       int64
	Last7DMicros        int64
	PendingPayoutMicros int64 // recorded and not paid
	LifetimeWorkloads   int64
	Currency            string
	// SettledGridMicros is the part of LifetimeMicros that was paid in test
	// tokens (settled_at is set), and SettledBuilds the number of those builds.
	// Nothing pays any more, so both stay as they are.
	SettledGridMicros int64
	SettledBuilds     int64
}

// atomicGridPerMicro converts atomic $GRID (9 decimals, 1e9 atomic ==
// 1 $GRID) to Money micros (1e6 micros == 1 unit): micros = atomic / 1000.
// $GRID amounts on the settlement ledgers are whole-lamport multiples
// well above 1000 atomic (MinSettlementAtomic == 1_000_000), so the
// integer division loses no economically-meaningful precision.
const atomicGridPerMicro = 1_000 // 1e9 atomic / 1e6 micros

// SumProviderEarnings rolls up the headline numbers for a provider.
// All aggregations run against usage_event, which is the source of
// truth for what's been credited. Currency defaults to "GRID" when no
// rows exist — see #312/#315.
//
// On top of usage_event come the provider's shares in the ledgers of the iOS
// builds and the VPN sessions (#758): all that are recorded, paid or not.
// Pending is what was recorded and never paid.
//
// SQL deliberately uses COALESCE so a zero-row provider returns
// zero-totals (not NULL) and we never raise ErrNoRows for an
// authenticated but unmetered Phase-0 provider.
func (s *Store) SumProviderEarnings(ctx context.Context, providerID uuid.UUID, now time.Time) (EarningsTotals, error) {
	const lifetimeQ = `
SELECT COALESCE(SUM(cost_cents), 0)::bigint AS total,
       COALESCE(COUNT(DISTINCT workload_id), 0)::bigint AS workloads,
       COALESCE(MAX(currency), 'GRID') AS currency
  FROM usage_event
 WHERE provider_id = $1`
	const windowQ = `
SELECT COALESCE(SUM(cost_cents), 0)::bigint
  FROM usage_event
 WHERE provider_id = $1 AND recorded_at >= $2`

	var t EarningsTotals
	if err := s.pool.QueryRow(ctx, lifetimeQ, providerID).Scan(
		&t.LifetimeMicros, &t.LifetimeWorkloads, &t.Currency,
	); err != nil {
		return EarningsTotals{}, err
	}
	if err := s.pool.QueryRow(ctx, windowQ, providerID, now.Add(-30*24*time.Hour)).Scan(&t.Last30DMicros); err != nil {
		return EarningsTotals{}, err
	}
	if err := s.pool.QueryRow(ctx, windowQ, providerID, now.Add(-7*24*time.Hour)).Scan(&t.Last7DMicros); err != nil {
		return EarningsTotals{}, err
	}

	// Best-effort: if the ledgers are absent (e.g. a fresh test DB without the
	// grid migrations) we keep the usage_event-only totals rather than fail
	// the whole earnings card.
	if s, serr := s.sumShares(ctx, providerID, now); serr == nil {
		t.LifetimeMicros += s.total / atomicGridPerMicro
		t.Last30DMicros += s.last30D / atomicGridPerMicro
		t.Last7DMicros += s.last7D / atomicGridPerMicro
		t.LifetimeWorkloads += s.builds
		t.SettledGridMicros = s.paid / atomicGridPerMicro
		t.SettledBuilds = s.paidBuilds
		// The ledgers are in $GRID, whatever usage_event defaulted to.
		if s.total > 0 {
			t.Currency = "GRID"
		}
	}
	t.PendingPayoutMicros = t.LifetimeMicros - t.SettledGridMicros
	return t, nil
}

// shares are a provider's shares in the ledgers, in atomic $GRID.
type shares struct {
	total, last30D, last7D, paid int64
	builds, paidBuilds           int64
}

func (s *Store) sumShares(ctx context.Context, providerID uuid.UUID, now time.Time) (sum shares, err error) {
	const q = `
WITH l AS (
    SELECT provider_share, created_at, settled_at, TRUE AS build
      FROM grid_build_settlement WHERE provider_id = $1
    UNION ALL
    SELECT provider_share, created_at, settled_at, FALSE
      FROM grid_settlement WHERE provider_id = $1
)
SELECT COALESCE(SUM(provider_share), 0)::bigint,
       COALESCE(SUM(provider_share) FILTER (WHERE created_at >= $2), 0)::bigint,
       COALESCE(SUM(provider_share) FILTER (WHERE created_at >= $3), 0)::bigint,
       COALESCE(SUM(provider_share) FILTER (WHERE settled_at IS NOT NULL), 0)::bigint,
       COUNT(*) FILTER (WHERE build),
       COUNT(*) FILTER (WHERE build AND settled_at IS NOT NULL)
  FROM l`
	err = s.pool.QueryRow(ctx, q, providerID,
		now.Add(-30*24*time.Hour), now.Add(-7*24*time.Hour),
	).Scan(&sum.total, &sum.last30D, &sum.last7D, &sum.paid, &sum.builds, &sum.paidBuilds)
	return sum, err
}
