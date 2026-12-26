//go:build integration

package grid

import (
	"context"

	"github.com/google/uuid"
)

// BuildSettlement is a row of grid_build_settlement. Releases before builds were
// charged from prepaid credit wrote one per build. Nothing writes them any more;
// the rows stay, and the tests of what was made of them write them here.
type BuildSettlement struct {
	ID             uuid.UUID
	BuildID        uuid.UUID
	AttemptID      uuid.UUID
	CustomerWallet string
	ProviderWallet string
	ProviderID     uuid.UUID
	EscrowedAtomic uint64
	ConsumedAtomic uint64
	RefundAtomic   uint64
	ProviderShare  uint64
	IogridShare    uint64
	TxSignature    string
}

// InsertBuildSettlement writes the row as those releases did.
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
