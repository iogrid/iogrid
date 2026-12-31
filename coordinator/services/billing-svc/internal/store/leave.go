package store

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SubscriptionRuns says whether a card is charged on for one of these workspaces. One that was
// cancelled and runs to the end of its paid month is charged no more.
func (s *Store) SubscriptionRuns(ctx context.Context, workspaces []uuid.UUID) (runs bool, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM subscription
		                WHERE workspace_id = ANY($1) AND canceled_at IS NULL
		                  AND lower(status) NOT IN ('canceled', 'cancelled', 'incomplete_expired'))`, workspaces).Scan(&runs)
	return runs, err
}

// CloseAccount ends what an account that is deleted could still be used for here: every key of its
// workspaces stops and loses its label, every key that the person made elsewhere stops too, and where
// earnings were paid to is forgotten. It can be repeated.
func (s *Store) CloseAccount(ctx context.Context, user uuid.UUID, workspaces []uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE api_key SET revoked_at = COALESCE(revoked_at, now()), label = '' WHERE workspace_id = ANY($1)`, workspaces); err != nil {
			return err
		}
		// Those that the person has made in the workspace of somebody else.
		if _, err := tx.Exec(ctx, `UPDATE api_key SET revoked_at = COALESCE(revoked_at, now()), user_id = NULL WHERE user_id = $1`, user); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM payout_methods WHERE user_id = $1`, user)
		return err
	})
}
