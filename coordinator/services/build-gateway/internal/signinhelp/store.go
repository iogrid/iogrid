package signinhelp

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store keeps the iPhones that came with a ticket or a pass. It has no key, no ticket, no seat and no place, only their
// SHA-256.
type Store struct {
	pool *pgxpool.Pool
	// turn is for the one that may wait for the lock of inARow. Speech and lines use the same few connections, and each
	// one that waits for that lock holds one.
	turn chan struct{}
}

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool, turn: make(chan struct{}, 1)} }

// EnsureSchema makes the tables. Every pod may call it at any time.
func (s *Store) EnsureSchema(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS sign_in_help_phones (
    phone_hash  BYTEA PRIMARY KEY,                  -- SHA-256 of the public key of an iPhone
    ticket_hash BYTEA,                              -- of the ticket with which it came. None: it came with a pass
    place_hash  BYTEA,                              -- of the place of the Mac where it was last
    came_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- Once, for the table from before the passes: it needs the table alone, and behind it all wait for whoever reads it, as a
-- dump does for long.
DO $$ BEGIN
    IF EXISTS (SELECT FROM pg_attribute WHERE attrelid = 'sign_in_help_phones'::regclass AND attname = 'ticket_hash' AND attnotnull) THEN
        ALTER TABLE sign_in_help_phones ALTER COLUMN ticket_hash DROP NOT NULL;
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS sign_in_help_phones_ticket ON sign_in_help_phones (ticket_hash);
-- A seat stays the same for months, so it shows which sign-ins are of one iPhone. It stands here for seatStays, and
-- nowhere else: also not beside a phone in the table above, whose rows stay.
CREATE TABLE IF NOT EXISTS sign_in_help_seats (
    seat_hash  BYTEA NOT NULL,                      -- SHA-256 of the seat of a pass
    phone_hash BYTEA NOT NULL,                      -- of an iPhone that came with it
    is_new     BOOLEAN NOT NULL,                    -- no other row had this seat
    came_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (seat_hash, phone_hash)
);
CREATE INDEX IF NOT EXISTS sign_in_help_seats_came ON sign_in_help_seats (came_at);
-- Written by hand (docs/operator/passes-for-a-mac.md).
CREATE TABLE IF NOT EXISTS sign_in_help_locked_seats (seat_hash BYTEA PRIMARY KEY);`)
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

// inARow runs one after the other: of two that come at the same moment the second one counts the first.
func (s *Store) inARow(ctx context.Context, do func(tx pgx.Tx) error) error {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sign-in-help-tickets', 0))`); err != nil {
			return err
		}
		return do(tx)
	})
}

// Add implements Phones.
func (s *Store) Add(ctx context.Context, phone, ticket Hash, most int) (is bool, err error) {
	err = s.inARow(ctx, func(tx pgx.Tx) error {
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

// newSeats counts those of the last 24 hours, and not of the calendar day: so midnight does not let twice as many in.
const newSeats = `(SELECT count(*) FROM sign_in_help_seats WHERE is_new AND came_at > now() - interval '24 hours')`

// Sit implements Phones. The iPhone and its seat are written down together or not at all. An iPhone that is on the list
// already takes nothing, so a question that comes again after a lost answer, or twice at the same moment, counts once.
func (s *Store) Sit(ctx context.Context, phone, seat Hash, newInADay int) (step string, err error) {
	err = s.inARow(ctx, func(tx pgx.Tx) error {
		var known, isNew bool
		if err := tx.QueryRow(ctx, `
SELECT known, others + again = 0, CASE
    WHEN known THEN '`+good+`'
    WHEN EXISTS (SELECT FROM sign_in_help_locked_seats WHERE seat_hash = $2) THEN '`+seatLocked+`'
    WHEN others >= $3 OR today > 0 THEN '`+seatFull+`'
    WHEN others + again = 0 AND `+newSeats+` >= $4 THEN '`+dayFull+`'
    ELSE '`+good+`' END
FROM (SELECT EXISTS (SELECT FROM sign_in_help_phones WHERE phone_hash = $1) AS known,
             count(*) FILTER (WHERE phone_hash <> $1) AS others, count(*) FILTER (WHERE phone_hash = $1) AS again,
             count(*) FILTER (WHERE phone_hash <> $1 AND came_at > now() - interval '24 hours') AS today
      FROM sign_in_help_seats WHERE seat_hash = $2 AND came_at > now() - $5::interval) AS its`,
			phone[:], seat[:], phonesOfASeat, newInADay, seatStays).Scan(&known, &isNew, &step); err != nil || known || step != good {
			return err
		}
		// It may stand beside its seat still, when somebody has taken it off the list by hand. A new seat stays one then.
		if _, err := tx.Exec(ctx, `
INSERT INTO sign_in_help_seats (seat_hash, phone_hash, is_new) VALUES ($1, $2, $3)
ON CONFLICT (seat_hash, phone_hash) DO UPDATE SET came_at = now(), is_new = excluded.is_new OR sign_in_help_seats.is_new`, seat[:], phone[:], isNew); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO sign_in_help_phones (phone_hash) VALUES ($1)`, phone[:])
		return err
	})
	return step, err
}

// Was implements Phones.
func (s *Store) Was(ctx context.Context, phone, place Hash) error {
	_, err := s.pool.Exec(ctx, `UPDATE sign_in_help_phones SET place_hash = $2 WHERE phone_hash = $1`, phone[:], place[:])
	return err
}
