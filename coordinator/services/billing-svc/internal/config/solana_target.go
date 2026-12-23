package config

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// SolanaTarget identifies the chain and token a process uses for $GRID.
// billing-svc records the one its balance API reads; the settlement-worker
// compares it with its own before paying anything out (#820).
//
// The zero value means stub mode: the process uses no chain at all.
type SolanaTarget struct {
	RPCHost string
	// RPCFingerprint is the SHA-256 of the whole URL. The URL itself is never
	// stored or logged because hosted RPC URLs carry an API key.
	RPCFingerprint string
	Mint           string
}

// SolanaTarget returns the chain and token this process is configured for,
// or the zero value in stub mode.
func (c *Config) SolanaTarget() SolanaTarget {
	if !c.SolanaEnabled() {
		return SolanaTarget{}
	}
	t := SolanaTarget{RPCHost: settings.Host(c.SolanaRPCURL), Mint: c.GRIDTokenMint}
	sum := sha256.Sum256([]byte(c.SolanaRPCURL))
	t.RPCFingerprint = hex.EncodeToString(sum[:])
	return t
}

// String is safe to log. The short fingerprint tells apart two URLs that
// share a host.
func (t SolanaTarget) String() string {
	if t == (SolanaTarget{}) {
		return "no chain (stub mode)"
	}
	fp := t.RPCFingerprint
	if len(fp) > 8 {
		fp = fp[:8]
	}
	return "rpc " + t.RPCHost + " (url sha256 " + fp + ") mint " + t.Mint
}
