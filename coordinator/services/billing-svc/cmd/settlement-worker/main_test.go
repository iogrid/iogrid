package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

func target(rpcURL, mint string) config.SolanaTarget {
	return (&config.Config{
		SolanaRPCURL:        rpcURL,
		SolanaHotWalletPath: "/k.json",
		GRIDTokenMint:       mint,
	}).SolanaTarget()
}

func TestCheckReader(t *testing.T) {
	const validator = "http://solana-validator.iogrid.svc.cluster.local:8899"
	own := target(validator, "MintA")
	dbDown := errors.New("connection refused")

	cases := []struct {
		name    string
		reader  config.SolanaTarget
		err     error
		wantErr string // empty = the worker may start
	}{
		{name: "same endpoint and mint", reader: target(validator, "MintA")},
		// The split reported in #820: worker on the in-cluster validator,
		// balance API on public devnet.
		{name: "other endpoint", reader: target("https://api.devnet.solana.com", "MintA"), wantErr: "api.devnet.solana.com"},
		{name: "other mint", reader: target(validator, "MintB"), wantErr: "MintB"},
		{name: "billing-svc in stub mode", reader: config.SolanaTarget{}, wantErr: "stub mode"},
		{name: "nothing recorded", err: store.ErrNotFound, wantErr: "start billing-svc"},
		{name: "lookup failed", err: dbDown, wantErr: dbDown.Error()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkReader(context.Background(), own,
				func(context.Context) (config.SolanaTarget, error) { return c.reader, c.err })
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("want start, got %v", err)
			case c.wantErr != "" && err == nil:
				t.Fatal("want the worker to refuse, it would have started")
			case c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr):
				t.Fatalf("error %q does not mention %q", err, c.wantErr)
			}
		})
	}
}
