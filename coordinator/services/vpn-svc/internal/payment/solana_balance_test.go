package payment

import (
	"context"
	"strings"
	"testing"
)

func TestRPCAddressIsNotInErrors(t *testing.T) {
	const wallet = "So11111111111111111111111111111111111111112"
	for addr, want := range map[string]string{
		"http://127.0.0.1:1?api-key=s3cr3t":       "connection refused",
		"http://127.0.0.1:1/s3cr3t":               "connection refused",
		"http://s3cr3t@127.0.0.1:1":               "connection refused",
		"http://user:s3cr3t@127.0.0.1:1/x":        "connection refused",
		"http://user:s3cr3t/x@127.0.0.1:1/s3cr3t": "SOLANA_RPC_URL is not a valid address",
		"http://user:pa@s3cr3t/x@127.0.0.1:1":     "SOLANA_RPC_URL is not a valid address",
	} {
		_, err := NewSolanaRPCBalance(addr, wallet, "").GRIDAtomicBalance(context.Background(), wallet)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: %v, want %q", addr, err, want)
		}
	}
}
