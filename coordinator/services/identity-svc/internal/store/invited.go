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

// Invite puts a plain address on the list and reports whether it is new there. It stays there from
// now on, also when a team that has asked it in takes that back.
func (s *Store) Invite(ctx context.Context, address string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `
		WITH ours AS (UPDATE workspace_invites SET opened_door = FALSE WHERE invitee_email = $1::text::citext AND opened_door)
		INSERT INTO invited_addresses (address) VALUES ($1) ON CONFLICT DO NOTHING`, address)
	return tag.RowsAffected() > 0, err
}

// Uninvite takes a plain address off the list and reports whether it was there.
func (s *Store) Uninvite(ctx context.Context, address string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM invited_addresses WHERE address = $1`, address)
	return tag.RowsAffected() > 0, err
}

// ListInvited returns the list, the oldest invitation first.
func (s *Store) ListInvited(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT address FROM invited_addresses ORDER BY added_at, address`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
