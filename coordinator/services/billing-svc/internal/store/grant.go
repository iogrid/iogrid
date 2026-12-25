package store

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// grantPayouts is all that payout-svc may do in this database (docs/adr/0009-providers-earn.md,
// section 7). It reads what was approved and why, writes its own attempts and raises alarms.
// It cannot approve a payout, change one, set a wallet or enter an earning; a payout comes
// back only through payout_return, which refuses while a transaction for it may still count.
const grantPayouts = `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'payout_user') THEN
        RETURN;
    END IF;
    EXECUTE format('REVOKE ALL ON ALL TABLES IN SCHEMA %1$I FROM payout_user; GRANT USAGE ON SCHEMA %1$I TO payout_user', current_schema());
    GRANT SELECT ON owner_payout, owner_payout_item, owner_payout_stop, earning,
                    payout_wallet_now, payout_attempt, payout_known TO payout_user;
    GRANT SELECT (build_id, price, charged_minutes) ON credit_hold TO payout_user;
    GRANT INSERT ON payout_attempt TO payout_user;
    GRANT UPDATE (sent_at, missed_at, ended_at, outcome, why) ON payout_attempt TO payout_user;
    GRANT INSERT (signature) ON payout_known TO payout_user;
    GRANT EXECUTE ON FUNCTION payout_return(UUID, TEXT) TO payout_user;
    GRANT SELECT (kind, reference, closed_at), INSERT (kind, reference, text) ON alarm TO payout_user;
END $$`

// GrantPayouts gives payout-svc its rights, after the migrations and at every start. Where the
// role payout_user is not there, payout-svc does not run, and there is nothing to give.
func GrantPayouts(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, grantPayouts)
	return err
}
