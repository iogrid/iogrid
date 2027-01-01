package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrTooManyWishes: in the last hour so many were written down that something is wrong.
var ErrTooManyWishes = errors.New("store: too many wishes were left in the last hour; please try again in an hour")

// Wish is what somebody has left with an address: he wants to come in, or to hear when
// something opens.
type Wish struct {
	Address string    `json:"mail"`
	What    string    `json:"what"`
	Wants   string    `json:"wants,omitempty"`
	AskedAt time.Time `json:"asked_at"`
	// Invited: the address is on the list of the invited now.
	Invited bool `json:"invited"`
	// Account: somebody has signed in with the address before. Without an invitation he was taken
	// off the list, or was never on it.
	Account bool `json:"account"`
}

// AddWish writes a wish down once: whoever asks again keeps his place, and only what he
// wants is written anew, when he says it. The limit counts for everybody, also for who has a row already:
// so nobody learns from the answer whether there is one.
func (s *Store) AddWish(ctx context.Context, w Wish, inAnHour int) error {
	tag, err := s.Pool.Exec(ctx, `INSERT INTO wishes (address, what, wants)
		SELECT $1, $2, $3 WHERE (SELECT count(*) FROM wishes WHERE asked_at > now() - interval '1 hour') < $4
		ON CONFLICT (address, what) DO UPDATE SET wants = COALESCE(NULLIF(EXCLUDED.wants, ''), wishes.wants)`, w.Address, w.What, w.Wants, inAnHour)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrTooManyWishes
	}
	return err
}

// Wishes returns at most so many, and how many there are: first those of people who are not
// invited, and of these the newest. So whoever asks after a flood of addresses is seen.
func (s *Store) Wishes(ctx context.Context, most int) (wishes []Wish, all int, err error) {
	rows, err := s.Pool.Query(ctx, `SELECT w.address, w.what, w.wants, w.asked_at, i.address IS NOT NULL,
			EXISTS (SELECT 1 FROM identifiers a JOIN users u ON u.id = a.user_id
				WHERE a.email = w.address::citext AND a.verified AND u.deleted_at IS NULL)
		FROM wishes w LEFT JOIN invited_addresses i ON i.address = w.address
		ORDER BY i.address IS NOT NULL, w.asked_at DESC, w.address, w.what LIMIT $1`, most)
	if err != nil {
		return nil, 0, err
	}
	if wishes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Wish]); err != nil {
		return nil, 0, err
	}
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM wishes`).Scan(&all)
	return wishes, all, err
}

// ForgetWishes deletes all that was left with an address, also the mails about it (package mails), and
// reports whether there was something.
func (s *Store) ForgetWishes(ctx context.Context, address string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `WITH m AS (DELETE FROM mails WHERE address = $1 AND kind = 'opened') DELETE FROM wishes WHERE address = $1`, address)
	return tag.RowsAffected() > 0, err
}

// WaitsFor names the things that we tell an address of on the day they open: not an invitation, and
// nothing that it was told of already.
func (s *Store) WaitsFor(ctx context.Context, address string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT what FROM wishes WHERE address = $1 AND what <> 'invitation' AND told_at IS NULL ORDER BY what`, address)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// TakeWishBack deletes one wish of an address, and a mail about it that still waits.
func (s *Store) TakeWishBack(ctx context.Context, address, what string) error {
	_, err := s.Pool.Exec(ctx, `WITH m AS (DELETE FROM mails WHERE address = $1 AND kind = 'opened' AND about = $2)
		DELETE FROM wishes WHERE address = $1 AND what = $2`, address, what)
	return err
}
