package store

import (
	"context"
	_ "embed"

	"github.com/jackc/pgx/v5/pgxpool"
)

// It lies in a file of its own so that the tests of payout-svc run with the same rights.
//
//go:embed grant_payouts.sql
var grantPayouts string

// GrantPayouts gives payout-svc its rights, after the migrations and at every start. Where the
// role payout_user is not there, payout-svc does not run, and there is nothing to give.
func GrantPayouts(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, grantPayouts)
	return err
}
