package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// ErrNotInvited refuses a person while the installation is closed. Only who has
// just proven an address reads it, and only about that address.
var ErrNotInvited = Refusal{errors.New("auth: only invited people can sign in for now, and this address is not invited")}

// mayEnter is the lock of a closed installation (docs/adr/0010-invited-only.md).
// Every way to sign in ends in issueBundleTx or SignInUser, and every session goes
// on through Refresh: these three ask here, and nobody else decides.
//
// It asks about the address that a provider has proven, or had proven for this
// session, and about nothing that a person can write or have written: not
// users.primary_email, not another address of the same account. So neither a
// changed profile nor a second way to sign in opens the door. Who has proven no
// address stays outside, and so does everybody when the list cannot be read.
func (s *Service) mayEnter(ctx context.Context, q store.Querier, proven string) error {
	if !s.InvitedOnly {
		return nil
	}
	invited, err := s.Store.Invited(ctx, q, proven)
	if err != nil {
		return fmt.Errorf("auth: read the list of the invited: %w", err)
	}
	if !invited {
		return ErrNotInvited
	}
	return nil
}

// Invite puts an address on the list, as a link to it would be addressed.
func (s *Service) Invite(ctx context.Context, typed string) (address string, isNew bool, err error) {
	if address, err = plainAddress(typed); err != nil {
		return "", false, err
	}
	isNew, err = s.Store.Invite(ctx, address)
	return address, isNew, err
}

// InviteAndWrite is Invite for an operator at the website of the operators: whoever is new on the
// list gets a mail that says so, where the installation writes such mails.
func (s *Service) InviteAndWrite(ctx context.Context, typed string) (isNew bool, err error) {
	address, err := plainAddress(typed)
	if err != nil {
		return false, err
	}
	if s.TellInvited == nil {
		return s.Store.Invite(ctx, address)
	}
	return s.Store.InviteAnd(ctx, address, s.TellInvited)
}

// FindPerson says who is behind an address and whether it is invited, for the operators. It looks
// for exactly this one, as a link to it would be addressed.
func (s *Service) FindPerson(ctx context.Context, typed string) (store.Person, error) {
	address, err := plainAddress(typed)
	if err != nil {
		return store.Person{}, err
	}
	return s.Store.FindPerson(ctx, address)
}

// Uninvite takes an address off the list. A session that was opened with it ends
// with its access token, within ACCESS_TOKEN_TTL; one of the website within a minute.
func (s *Service) Uninvite(ctx context.Context, typed string) (address string, was bool, err error) {
	if address, err = plainAddress(typed); err != nil {
		return "", false, err
	}
	was, err = s.Store.Uninvite(ctx, address)
	return address, was, err
}
