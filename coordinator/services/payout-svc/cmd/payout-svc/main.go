// payout-svc sends the owners of Macs what they earned (ADR 0009). It holds the key of the
// paying wallet and does nothing else: it asks the ledger of billing-svc which payouts are
// approved, checks each once more, and sends one transfer for it. Nobody can call it.
//
//	LISTEN_ADDR              /healthz, /readyz, /metrics (:8080)
//	DATABASE_URL             the ledger, with the login payout_user, which may read the
//	                         approved payouts and write down its own transactions
//	IOGRID_PAYOUT_KEY_PATH   the file with the key of the paying wallet
//	SOLANA_RPC_URL           a node that keeps its past (README.md)
//	GRID_TOKEN_MINT_ADDRESS  the token
//	IOGRID_PAYOUT_GENESIS    the hash of the first block of the network on which it pays;
//	                         the main network is refused
//	WEB_BASE_URL             our web address, the same as in billing-svc: an owner signs for his
//	                         wallet with its name in the text
//	IOGRID_PAYOUT_OWNER_PER_DAY  GRID for one owner (1000)
//	IOGRID_PAYOUT_ALL_PER_DAY    GRID for all together (10000)
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/payer"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/health"
	"github.com/iogrid/iogrid/coordinator/shared/log"
	"github.com/iogrid/iogrid/coordinator/shared/otel"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

const serviceName = "payout-svc"

func main() {
	logger := log.Setup(serviceName)
	settings.LoadOrExit(logger)
	if err := run(context.Background(), logger); err != nil {
		logger.Error("payout-svc stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	key, err := chain.LoadKey(cfg.KeyPath)
	if err != nil {
		return err
	}
	network, err := chain.New(cfg.NodeURL, cfg.Genesis, cfg.Mint, key)
	if err != nil {
		return err
	}
	stopTraces, err := otel.Setup(ctx, serviceName, "0.0.1")
	if err != nil {
		return err
	}
	defer func() { _ = stopTraces(context.WithoutCancel(ctx)) }()
	pool, err := db.Connect(ctx, db.Config{URL: cfg.DatabaseURL})
	if err != nil {
		return err
	}
	defer pool.Close()
	logger.Info("the paying wallet", slog.String("wallet", network.Wallet()))

	worker := payer.New(pool, network, payer.Settings{
		Site:        cfg.Site,
		OwnerPerDay: cfg.OwnerPerDay, AllPerDay: cfg.AllPerDay, LamportsPerDay: cfg.LamportsPerDay,
		Every: time.Minute, Open: 15 * time.Second, Second: time.Minute, Check: time.Hour, Late: time.Hour,
		Skew: time.Minute,
	}, logger)
	paying, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		worker.Run(paying)
	}()

	ready := health.New()
	ready.AddProbe("db", db.PingProbe(pool))
	ready.MarkReady()
	err = sharedserver.Run(ctx, sharedserver.Options{ServiceName: serviceName, ListenAddr: cfg.Listen, Logger: logger, Health: ready})
	// Wherever this cuts the worker, the next one goes on from what is written down.
	stop()
	<-ended
	return err
}
