package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Account is one customer, as the people who look after ioGrid see them.
type Account struct {
	User  uuid.UUID `json:"user"`
	Mail  string    `json:"mail"`
	Since time.Time `json:"since"`
	// Last is when they last used a sign-in of the website. An app with a key of its own is not in it.
	Last *time.Time `json:"last,omitempty"`
	// Workspaces that they own: the other services know a customer by one of these.
	Workspaces []uuid.UUID `json:"workspaces"`
	// Leaving: they have asked that the account be deleted.
	Leaving bool `json:"leaving,omitempty"`
}

// Accounts are the newest that began before a time, nil for all, and at most so many.
func (s *Store) Accounts(ctx context.Context, before *time.Time, most int) ([]Account, error) {
	rows, err := s.Pool.Query(ctx, `SELECT u.id, u.primary_email::text, u.created_at,
			(SELECT max(s.last_used_at) FROM sessions s WHERE s.user_id = u.id),
			ARRAY(SELECT w.id FROM workspaces w WHERE w.owner_user_id = u.id AND w.deleted_at IS NULL ORDER BY w.created_at, w.id),
			EXISTS (SELECT 1 FROM leavings l WHERE l.user_id = u.id)
		FROM users u WHERE u.deleted_at IS NULL AND ($1::timestamptz IS NULL OR u.created_at < $1)
		ORDER BY u.created_at DESC, u.id LIMIT $2`, before, most)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Account])
}
