package store

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// Person is what the operators are told about an address. All of it is empty for one that is not
// known here.
type Person struct {
	User *uuid.UUID `json:"user,omitempty"`
	// Workspace is the oldest one of his own, see FirstOwnWorkspace.
	Workspace *uuid.UUID `json:"workspace,omitempty"`
	// Invited: exactly this address is on the list of the invited now.
	Invited bool `json:"invited,omitempty"`
	// Since is when his account was made, and without an account when he was invited.
	Since *time.Time `json:"since,omitempty"`
}

// FindPerson looks for exactly this address. He is who has proven it, not who has written it into
// his profile, and an account that is deleted is no account. Should two people have proven it, with
// a mail and at Google, it is who used it last, as at the sign-in.
func (s *Store) FindPerson(ctx context.Context, address string) (p Person, err error) {
	letters, ascii := mail.Forms(address)
	err = s.Pool.QueryRow(ctx, `
		SELECT u.id, i.address IS NOT NULL, COALESCE(u.created_at, i.added_at)
		  FROM (VALUES (1)) one
		  LEFT JOIN invited_addresses i ON i.address = $1::text
		  LEFT JOIN LATERAL (
			SELECT u.id, u.created_at FROM identifiers f JOIN users u ON u.id = f.user_id
			 WHERE f.email IN ($1::text::citext, $2::text::citext) AND f.verified AND u.deleted_at IS NULL
			 ORDER BY f.last_used_at DESC, f.id LIMIT 1) u ON true`, letters, ascii).Scan(&p.User, &p.Invited, &p.Since)
	if err != nil || p.User == nil {
		return p, err
	}
	first, err := s.FirstOwnWorkspace(ctx, nil, *p.User)
	if err == nil && first != uuid.Nil {
		p.Workspace = &first
	}
	return p, err
}
