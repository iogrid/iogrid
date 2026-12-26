// Package store — Apple sign-in helpers.
//
// The Sign-in-with-Apple flow (#582 / EPIC #581) introduces a fast
// denormalised lookup on the `users` table keyed by the 32-byte
// SHA-256 hash of (apple_sub + APPLE_SUB_SALT). This file isolates
// every method that reads / writes that column so the rest of the
// store package stays oblivious to the Apple-specific path.
//
// The companion Identifier row (kind='apple', subject=<raw sub>)
// continues to be the canonical join point for the account-management
// surface — `apple_sub_hash` on the user row exists purely to keep the
// sign-in hot path O(1) (one indexed BYTEA equality) and to enforce a
// global uniqueness invariant per environment salt.
package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// FindUserByAppleSubHash returns the user whose apple_sub_hash matches
// the supplied 32-byte digest. Returns ErrNotFound when no row exists
// (i.e. first-time sign-in for this Apple sub on this deployment).
func (s *Store) FindUserByAppleSubHash(ctx context.Context, q Querier, hash []byte) (*User, error) {
	if q == nil {
		q = s.Pool
	}
	u := &User{}
	err := q.QueryRow(ctx, `
		SELECT id, primary_email, display_name, picture_url, roles,
		       created_at, updated_at, last_login_at, deleted_at,
		       preferred_landing_role
		  FROM users
		 WHERE apple_sub_hash = $1
		   AND deleted_at IS NULL`, hash).
		Scan(&u.ID, &u.PrimaryEmail, &u.DisplayName, &u.PictureURL, &u.Roles,
			&u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt, &u.DeletedAt,
			&u.PreferredLandingRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return u, nil
}

// SetUserAppleSubHash binds the hash to a user. A deleted account that still has
// it gives it up: who comes back is a new user.
func (s *Store) SetUserAppleSubHash(ctx context.Context, q Querier, id uuid.UUID, hash []byte) error {
	if q == nil {
		q = s.Pool
	}
	if _, err := q.Exec(ctx, `
		UPDATE users
		   SET apple_sub_hash = NULL
		 WHERE apple_sub_hash = $1 AND deleted_at IS NOT NULL`, hash); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `
		UPDATE users
		   SET apple_sub_hash = $2,
		       updated_at = now()
		 WHERE id = $1`, id, hash)
	return err
}
