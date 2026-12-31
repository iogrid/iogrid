package signinhelp

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store keeps the iPhones that came with a ticket. It has no key, no ticket and no place, only their SHA-256.
type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// EnsureSchema makes the table. Every pod may call it at any time.
func (s *Store) EnsureSchema(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS sign_in_help_phones (
    phone_hash  BYTEA PRIMARY KEY,                  -- SHA-256 of the public key of an iPhone
    ticket_hash BYTEA NOT NULL,                     -- of the ticket with which it came
    place_hash  BYTEA,                              -- of the place of the Mac where it was last
    came_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sign_in_help_phones_ticket ON sign_in_help_phones (ticket_hash);`)
	if err != nil {
		return fmt.Errorf("signinhelp: ensure schema: %w", err)
	}
	return nil
}

// Mac implements Phones.
func (s *Store) Mac(ctx context.Context, phone Hash) (known bool, place []byte, err error) {
	err = s.pool.QueryRow(ctx, `SELECT place_hash FROM sign_in_help_phones WHERE phone_hash = $1`, phone[:]).Scan(&place)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil
	}
	return err == nil, place, err
}

// Add implements Phones. One after the other: of two that come at the same moment the second one counts the first.
func (s *Store) Add(ctx context.Context, phone, ticket Hash, most int) (is bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sign-in-help-tickets', 0))`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO sign_in_help_phones (phone_hash, ticket_hash)
SELECT $1, $2 WHERE (SELECT count(*) FROM sign_in_help_phones WHERE ticket_hash = $2) < $3
ON CONFLICT (phone_hash) DO NOTHING`, phone[:], ticket[:], most); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM sign_in_help_phones WHERE phone_hash = $1)`, phone[:]).Scan(&is)
	})
	return is, err
}

// Was implements Phones.
func (s *Store) Was(ctx context.Context, phone, place Hash) error {
	_, err := s.pool.Exec(ctx, `UPDATE sign_in_help_phones SET place_hash = $2 WHERE phone_hash = $1`, phone[:], place[:])
	return err
}
