package line

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store gives the lines their numbers and keeps when a computer was last there. The database does it and not
// a pod, so that two pods never give the same number while a new version takes over.
type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// EnsureSchema makes the table. Every pod of build-gateway and of program-gateway may call it at any time.
func (s *Store) EnsureSchema(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS program_lines (
    provider_id TEXT PRIMARY KEY,
    number      BIGINT NOT NULL,        -- of the newest line; it only grows
    key_hash    BYTEA NOT NULL,         -- SHA-256 of the key that opens the next one
    seen_at     TIMESTAMPTZ NOT NULL    -- the last sign of life that was written down
);`)
	if err != nil {
		return fmt.Errorf("line: ensure schema: %w", err)
	}
	return nil
}

// ErrKey says that a key was used before, or is not of this computer.
var ErrKey = errors.New("line: a key that opens nothing")

// Take opens a new line for a computer and returns its number and the key for the one after it. With a key the
// computer goes on where it was, and that key is spent. Without one its program has just started.
func (s *Store) Take(ctx context.Context, providerID, key string) (number uint64, next string, err error) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // it never returns an error
	next = base64.RawURLEncoding.EncodeToString(raw)
	spent, fresh := sha256.Sum256([]byte(key)), sha256.Sum256([]byte(next))
	if key == "" {
		err = s.pool.QueryRow(ctx, `INSERT INTO program_lines AS l (provider_id, number, key_hash, seen_at) VALUES ($1, 1, $2, now())
ON CONFLICT (provider_id) DO UPDATE SET number = l.number + 1, key_hash = $2, seen_at = now() RETURNING number`,
			providerID, fresh[:]).Scan(&number)
	} else {
		err = s.pool.QueryRow(ctx, `UPDATE program_lines SET number = number + 1, key_hash = $2, seen_at = now()
WHERE provider_id = $1 AND key_hash = $3 RETURNING number`, providerID, fresh[:], spent[:]).Scan(&number)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", ErrKey
	}
	if err != nil {
		return 0, "", fmt.Errorf("line: take: %w", err)
	}
	return number, next, nil
}

// Sign writes down that a line is there. It says false when a newer one is, and then this one ends.
func (s *Store) Sign(ctx context.Context, providerID string, number uint64) (newest bool, err error) {
	tag, err := s.pool.Exec(ctx, `UPDATE program_lines SET seen_at = now() WHERE provider_id = $1 AND number = $2`, providerID, number)
	if err != nil {
		return false, fmt.Errorf("line: sign: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// Seen returns when each of these computers was last there. One that never had a line is missing.
func (s *Store) Seen(ctx context.Context, providerIDs []string) (map[string]time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT provider_id, seen_at FROM program_lines WHERE provider_id = ANY($1)`, providerIDs)
	if err != nil {
		return nil, fmt.Errorf("line: seen: %w", err)
	}
	seen := map[string]time.Time{}
	var id string
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error { seen[id] = at; return nil }); err != nil {
		return nil, fmt.Errorf("line: seen: %w", err)
	}
	return seen, nil
}
