package config

import (
	"strings"
	"testing"
)

func setLiveSolana(t *testing.T, rpcURL string) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://localhost/billing")
	t.Setenv("GRID_TOKEN_MINT_ADDRESS", "Mint111")
	t.Setenv("SOLANA_HOT_WALLET_KEYPAIR_PATH", "/var/run/solana/keypair.json")
	t.Setenv("SOLANA_RPC_URL", rpcURL)
}

// A missing RPC URL used to fall back to a mainnet endpoint while $GRID only
// exists on a test network (#820).
func TestLoadLiveSolanaRequiresRPCURL(t *testing.T) {
	for _, v := range []string{"", "  "} {
		setLiveSolana(t, v)
		cfg, err := Load()
		if err == nil {
			t.Fatalf("SOLANA_RPC_URL=%q: want an error, got SolanaRPCURL=%q", v, cfg.SolanaRPCURL)
		}
		if !strings.Contains(err.Error(), "SOLANA_RPC_URL") {
			t.Errorf("error does not name the variable: %v", err)
		}
	}
}

// Stub mode makes no RPC calls, so it must still boot, but without any
// endpoint filled in behind the operator's back.
func TestLoadStubModeHasNoRPCDefault(t *testing.T) {
	setLiveSolana(t, "")
	t.Setenv("GRID_TOKEN_MINT_ADDRESS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("stub mode must boot without SOLANA_RPC_URL: %v", err)
	}
	if cfg.SolanaRPCURL != "" {
		t.Errorf("SolanaRPCURL = %q, want no default", cfg.SolanaRPCURL)
	}
	if got := cfg.SolanaTarget(); got != (SolanaTarget{}) {
		t.Errorf("stub-mode target = %v, want zero", got)
	}
}

func TestSolanaTarget(t *testing.T) {
	load := func(rpcURL, mint string) SolanaTarget {
		t.Helper()
		setLiveSolana(t, rpcURL)
		t.Setenv("GRID_TOKEN_MINT_ADDRESS", mint)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		return cfg.SolanaTarget()
	}
	base := load("https://rpc.example/?api-key=s3cret", "MintA")
	if base != load("https://rpc.example/?api-key=s3cret", "MintA") {
		t.Error("same configuration must give the same target")
	}
	for name, other := range map[string]SolanaTarget{
		"other host":           load("http://solana-validator:8899", "MintA"),
		"same host, other URL": load("https://rpc.example/devnet?api-key=s3cret", "MintA"),
		"other mint":           load("https://rpc.example/?api-key=s3cret", "MintB"),
	} {
		if base == other {
			t.Errorf("%s: targets must differ", name)
		}
		if base.String() == other.String() {
			t.Errorf("%s: messages must differ: %s", name, base)
		}
	}
	if base.RPCHost != "rpc.example" || strings.Contains(base.String(), "s3cret") {
		t.Errorf("target must show the host and never the key: %s", base)
	}
}
