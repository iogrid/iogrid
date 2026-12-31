package store

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MixMonths writes all paid months anew, at once and in the order of their fingerprints. PostgreSQL keeps with each row
// the number of the transaction that wrote it, and billing-svc has its books in the same cluster: a payment and the month
// that it bought would have neighbouring numbers for ever.
func MixMonths(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Reading goes on. A month that is added waits for some milliseconds.
		if _, err := tx.Exec(ctx, `LOCK TABLE vpn_months IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			WITH gone AS (DELETE FROM vpn_months RETURNING used, customer_id, ends_on)
			INSERT INTO vpn_months (used, customer_id, ends_on) SELECT used, customer_id, ends_on FROM gone ORDER BY used`)
		return err
	})
}

// MixMonthsEveryDay does so now and every day until ctx ends.
func MixMonthsEveryDay(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	day := time.NewTicker(24 * time.Hour)
	defer day.Stop()
	for {
		if err := MixMonths(ctx, pool); err != nil && ctx.Err() == nil {
			logger.Error("the paid months were not mixed: their order says more than it should", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-day.C:
		}
	}
}
