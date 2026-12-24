package grid

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound mirrors store.ErrNotFound but local to this package so
// callers don't import billing-svc/internal/store circularly.
var ErrNotFound = errors.New("grid: not found")

// PostgresStore is the Postgres implementation of Store.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore wraps the pgx pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

// InsertSettlement implements Store.
func (p *PostgresStore) InsertSettlement(ctx context.Context, s *Settlement) error {
	if s.ID == uuid.Nil {
		s.ID = uuid.New()
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now().UTC()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO grid_settlement (
			id, session_id, customer_wallet, provider_wallet, provider_id,
			bytes_in, bytes_out,
			escrowed_atomic, consumed_atomic, refund_atomic,
			provider_share, iogrid_share,
			created_at, settled_at, tx_signature, settle_attempts, last_error
		) VALUES ($1, $2, $3, NULLIF($4,''), NULLIF($5,'00000000-0000-0000-0000-000000000000')::uuid,
			$6, $7, $8, $9, $10, $11, $12, $13, $14, NULLIF($15,''), $16, NULLIF($17,''))
		ON CONFLICT (session_id) DO NOTHING`,
		s.ID, s.SessionID, s.CustomerWallet, s.ProviderWallet, s.ProviderID.String(),
		int64(s.BytesIn), int64(s.BytesOut),
		int64(s.EscrowedAtomic), int64(s.ConsumedAtomic), int64(s.RefundAtomic),
		int64(s.ProviderShare), int64(s.IogridShare),
		s.CreatedAt, s.SettledAt, s.TxSignature, s.SettleAttempts, s.LastError,
	)
	return err
}

// GetSettlementBySession implements Store.
func (p *PostgresStore) GetSettlementBySession(ctx context.Context, sessionID uuid.UUID) (*Settlement, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, session_id, customer_wallet, COALESCE(provider_wallet,''),
		       COALESCE(provider_id, '00000000-0000-0000-0000-000000000000'::uuid),
		       bytes_in, bytes_out,
		       escrowed_atomic, consumed_atomic, refund_atomic,
		       provider_share, iogrid_share,
		       created_at, settled_at, COALESCE(tx_signature,''),
		       settle_attempts, COALESCE(last_error,'')
		  FROM grid_settlement WHERE session_id = $1`,
		sessionID)
	s := &Settlement{}
	var bi, bo, esc, cons, refund, ps, ic int64
	var settledAt *time.Time
	if err := row.Scan(
		&s.ID, &s.SessionID, &s.CustomerWallet, &s.ProviderWallet, &s.ProviderID,
		&bi, &bo, &esc, &cons, &refund, &ps, &ic,
		&s.CreatedAt, &settledAt, &s.TxSignature, &s.SettleAttempts, &s.LastError,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.BytesIn = uint64(bi)
	s.BytesOut = uint64(bo)
	s.EscrowedAtomic = uint64(esc)
	s.ConsumedAtomic = uint64(cons)
	s.RefundAtomic = uint64(refund)
	s.ProviderShare = uint64(ps)
	s.IogridShare = uint64(ic)
	s.SettledAt = settledAt
	return s, nil
}

// ── Build-settlement store (BuildStore) ─────────────────────────────────
// The provider-earnings ledger for iOS builds (#700/#707). Mirrors the
// session-settlement methods but keyed on (build_id, attempt_id).

// InsertBuildSettlement implements BuildStore. Idempotent on
// (build_id, attempt_id) via ON CONFLICT DO NOTHING.
func (p *PostgresStore) InsertBuildSettlement(ctx context.Context, s *BuildSettlement) error {
	if s.ID == uuid.Nil {
		s.ID = uuid.New()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO grid_build_settlement (
			id, build_id, attempt_id, customer_wallet, provider_wallet, provider_id,
			escrowed_atomic, consumed_atomic, refund_atomic,
			provider_share, iogrid_share, tx_signature
		) VALUES ($1, $2, $3, $4, NULLIF($5,''),
			NULLIF($6,'00000000-0000-0000-0000-000000000000')::uuid,
			$7, $8, $9, $10, $11, NULLIF($12,''))
		ON CONFLICT (build_id, attempt_id) DO NOTHING`,
		s.ID, s.BuildID, s.AttemptID, s.CustomerWallet, s.ProviderWallet, s.ProviderID.String(),
		int64(s.EscrowedAtomic), int64(s.ConsumedAtomic), int64(s.RefundAtomic),
		int64(s.ProviderShare), int64(s.IogridShare), s.TxSignature,
	)
	return err
}

// GetBuildSettlement implements BuildStore. Returns nil (not ErrNotFound) on
// a missing row so the meter's idempotency check (`existing != nil`) reads
// cleanly.
func (p *PostgresStore) GetBuildSettlement(ctx context.Context, buildID, attemptID uuid.UUID) (*BuildSettlement, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, build_id, attempt_id, customer_wallet, COALESCE(provider_wallet,''),
		       COALESCE(provider_id, '00000000-0000-0000-0000-000000000000'::uuid),
		       escrowed_atomic, consumed_atomic, refund_atomic,
		       provider_share, iogrid_share, COALESCE(tx_signature,'')
		  FROM grid_build_settlement WHERE build_id = $1 AND attempt_id = $2`,
		buildID, attemptID)
	s := &BuildSettlement{}
	var esc, cons, refund, ps, ic int64
	if err := row.Scan(
		&s.ID, &s.BuildID, &s.AttemptID, &s.CustomerWallet, &s.ProviderWallet, &s.ProviderID,
		&esc, &cons, &refund, &ps, &ic, &s.TxSignature,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	s.EscrowedAtomic = uint64(esc)
	s.ConsumedAtomic = uint64(cons)
	s.RefundAtomic = uint64(refund)
	s.ProviderShare = uint64(ps)
	s.IogridShare = uint64(ic)
	return s, nil
}
