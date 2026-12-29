package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// Invited reports whether exactly this address is on the list of the invited. A
// domain with letters outside ASCII is found in both of its forms; nothing else
// about the address is changed for the comparison.
func (s *Store) Invited(ctx context.Context, q Querier, address string) (is bool, err error) {
	if q == nil {
		q = s.Pool
	}
	letters, _ := mail.Forms(address)
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM invited_addresses WHERE address = $1)`, letters).Scan(&is)
	return is, err
}

// Invite puts a plain address on the list and reports whether it is new there. ioGrid itself invites:
// the address stays there from now on, also when a team that has asked it in takes that back, and its
// person may let others in.
func (s *Store) Invite(ctx context.Context, address string) (bool, error) {
	return s.InviteAnd(ctx, address, func(context.Context, pgx.Tx, string) error { return nil })
}

// InviteAnd is Invite, and does what follows from a new invitation in the same transaction.
func (s *Store) InviteAnd(ctx context.Context, address string, then func(context.Context, pgx.Tx, string) error) (isNew bool, err error) {
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// A row that this statement has made has no xmax. One that is there is locked, so a team that takes
		// its invitation back in this moment sees afterwards whose the address is.
		if err := tx.QueryRow(ctx, `INSERT INTO invited_addresses (address) VALUES ($1)
			ON CONFLICT (address) DO UPDATE SET by_team = FALSE RETURNING xmax = 0`, address).Scan(&isNew); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workspace_invites SET opened_door = FALSE WHERE invitee_email = $1::text::citext AND opened_door`, address); err != nil {
			return err
		}
		if !isNew {
			return nil
		}
		return then(ctx, tx, address)
	})
	return isNew && err == nil, err
}

// Uninvite takes a plain address off the list and reports whether it was there. A mail that says "you
// are invited" and has not left goes with it. One that the mail server has got already cannot be called back.
func (s *Store) Uninvite(ctx context.Context, address string) (was bool, err error) {
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM invited_addresses WHERE address = $1`, address)
		if err != nil {
			return err
		}
		was = tag.RowsAffected() > 0
		_, err = tx.Exec(ctx, `DELETE FROM mails WHERE address = $1 AND kind = 'invited' AND state = 'waiting' AND handed_at IS NULL`, address)
		return err
	})
	return was && err == nil, err
}

// ListInvited returns the list, the oldest invitation first.
func (s *Store) ListInvited(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT address FROM invited_addresses ORDER BY added_at, address`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
