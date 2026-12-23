//go:build integration

package store

import (
	"context"
	"errors"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
)

func TestSolanaReader_RoundTrip(t *testing.T) {
	st, cleanup := newMoneyFixture(t)
	defer cleanup()
	ctx := context.Background()

	if _, err := st.SolanaReader(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty table: want ErrNotFound, got %v", err)
	}
	// The last boot wins, including a boot that fell back to stub mode.
	for _, want := range []config.SolanaTarget{
		{RPCHost: "solana-validator:8899", RPCFingerprint: "aa", Mint: "MintA"},
		{RPCHost: "rpc.example", RPCFingerprint: "bb", Mint: "MintB"},
		{},
	} {
		if err := st.RecordSolanaReader(ctx, want); err != nil {
			t.Fatalf("RecordSolanaReader(%v): %v", want, err)
		}
		got, err := st.SolanaReader(ctx)
		if err != nil {
			t.Fatalf("SolanaReader: %v", err)
		}
		assertFieldsEqual(t, want, got)
	}
}
