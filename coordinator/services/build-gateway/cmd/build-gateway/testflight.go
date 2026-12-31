package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/testflight"
)

// buildTestFlight makes what sends apps to TestFlight with a customer's own Apple key (docs/adr/0031). It needs a database, an
// object store and BUILD_GATEWAY_SECRETS_KEY, with which the keys are sealed. Without one of them it returns nil, and the
// routes say so.
func buildTestFlight(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, svc *builds.Service, store bool) *testflight.Service {
	setting := os.Getenv("BUILD_GATEWAY_SECRETS_KEY")
	if pool == nil {
		logger.Warn("no app can go to TestFlight", slog.Bool("database", false))
		return nil
	}
	// Also while it is off: a key that somebody gave before goes with them.
	tables := testflight.NewTables(pool)
	if err := tables.EnsureSchema(ctx); err != nil {
		refuse(logger, err.Error())
	}
	svc.EndsWith(tables.EndWorkspace)
	svc.EndsWithPerson(tables.EndPerson)
	go repeat(ctx, logger, time.Hour, "old uploads to TestFlight", func(ctx context.Context) error { return tables.Tidy(ctx, time.Now()) })
	if !store || setting == "" {
		logger.Warn("no app can go to TestFlight", slog.Bool("object_store", store), slog.Bool("key_for_secrets", setting != ""))
		return nil
	}
	s, err := testflight.New(pool, svc, setting, logger)
	if err != nil {
		refuse(logger, err.Error())
	}
	s.Run(ctx)
	return s
}
