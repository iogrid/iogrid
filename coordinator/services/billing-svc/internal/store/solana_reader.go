package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
)

// RecordSolanaReader stores the chain and token billing-svc reads balances
// from. There is one row; the latest boot wins.
func (s *Store) RecordSolanaReader(ctx context.Context, t config.SolanaTarget) error {
	const q = `
INSERT INTO solana_reader (singleton, rpc_host, rpc_fingerprint, mint, updated_at)
VALUES (TRUE, $1, $2, $3, now())
ON CONFLICT (singleton) DO UPDATE SET
    rpc_host        = EXCLUDED.rpc_host,
    rpc_fingerprint = EXCLUDED.rpc_fingerprint,
    mint            = EXCLUDED.mint,
    updated_at      = now()`
	if _, err := s.pool.Exec(ctx, q, t.RPCHost, t.RPCFingerprint, t.Mint); err != nil {
		return fmt.Errorf("record solana reader: %w", err)
	}
	return nil
}

// SolanaReader returns what billing-svc last recorded, or ErrNotFound.
func (s *Store) SolanaReader(ctx context.Context) (config.SolanaTarget, error) {
	const q = `SELECT rpc_host, rpc_fingerprint, mint FROM solana_reader`
	var t config.SolanaTarget
	err := s.pool.QueryRow(ctx, q).Scan(&t.RPCHost, &t.RPCFingerprint, &t.Mint)
	if errors.Is(err, pgx.ErrNoRows) {
		return config.SolanaTarget{}, ErrNotFound
	}
	if err != nil {
		return config.SolanaTarget{}, fmt.Errorf("select solana reader: %w", err)
	}
	return t, nil
}
