package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	sharedmail "github.com/iogrid/iogrid/coordinator/shared/mail"
)

// SignIn is a person whom a provider has just identified. The provider has
// proven that Email and OtherEmails belong to this person.
type SignIn struct {
	Kind         store.IdentifierKind // KindMagicLink, KindGoogle or KindApple
	Email        string
	OtherEmails  []string
	Subject      string // the provider's own id of the person; none for an e-mail link
	HostedDomain string
	Name         string
	Picture      string
	// WebID is the id that the website's own database has for this person. It
	// becomes the user's id here when the person is new here, so that what was
	// registered under it stays theirs.
	WebID uuid.UUID
}

// ErrInvalidSignIn is a SignIn that names no person.
var ErrInvalidSignIn = errors.New("auth: a sign-in needs a kind and an e-mail address in small letters, without spaces around it")

// ErrAddressTaken is a Google account whose address came from another Google
// account before, or an Apple account with one of another Apple account. Google
// gives an address of a closed account to a new one, so this need not be the
// same person.
var ErrAddressTaken = Refusal{errors.New("auth: this address belongs to another account of the same provider; sign in by e-mail")}

// ErrRemoved is an account at a provider that this user has removed. Its address is
// still his, but he has said that nobody signs in with it any more.
var ErrRemoved = Refusal{errors.New("auth: this account was removed from the user; sign in by e-mail")}

// signedIn is the user of a sign-in.
type signedIn struct {
	user    *store.User
	created bool
	// joinedBy is the address by which a sign-in of a new kind found a user who
	// was there already; empty in every other case.
	joinedBy string
}

// SignInUser finds or creates the user of a person whom the website has signed
// in. It issues no token: the website keeps its own session.
func (s *Service) SignInUser(ctx context.Context, in SignIn) (*store.User, bool, error) {
	// The website has proven this very address. Changed into another one, it
	// would sign in the owner of that one.
	if in.Email != strings.ToLower(strings.TrimSpace(in.Email)) {
		return nil, false, ErrInvalidSignIn
	}
	named := in.Kind == store.KindMagicLink || (byAccount(in.Kind) && in.Subject != "")
	if !strings.Contains(in.Email, "@") || !named {
		return nil, false, ErrInvalidSignIn
	}
	var found signedIn
	err := s.Store.WithTx(ctx, func(tx pgx.Tx) (err error) {
		if err := s.mayEnter(ctx, tx, in.Email); err != nil {
			return err
		}
		if found, err = s.userForSignIn(ctx, tx, in); err != nil {
			return err
		}
		return s.Store.UpdateLastLogin(ctx, tx, found.user.ID)
	})
	if err != nil {
		return nil, false, err
	}
	if in.WebID != uuid.Nil && in.WebID != found.user.ID {
		// Nothing of the other id is lost, but the person does not see it:
		// docs/runbooks/join-user-ids.md.
		s.Logger.Warn("the website has another id for this user", "user_id", found.user.ID, "web_id", in.WebID)
	}
	s.notifyJoined(found, in.Email)
	return found.user, found.created, nil
}

// byAccount reports whether somebody of this kind has an account at a provider,
// who has an id for him that never changes and says which address he has proven.
func byAccount(kind store.IdentifierKind) bool {
	return kind == store.KindGoogle || kind == store.KindApple
}

// userForSignIn finds or creates the user of a sign-in. Every way to sign in
// ends here, on the API and on the website, so that one proven address is one
// user. It never looks at users.primary_email: a person can write any address
// there. A domain with letters outside ASCII is written down with these letters,
// and found in both of its forms. Where both have a user from an earlier time, it
// is the one who signed in last, for both.
func (s *Service) userForSignIn(ctx context.Context, tx pgx.Tx, in SignIn) (signedIn, error) {
	in.Email, _ = sharedmail.Forms(in.Email)
	if in.Subject != "" {
		known, err := s.Store.FindIdentifierBySubject(ctx, tx, in.Kind, in.Subject)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return signedIn{}, err
		}
		if known != nil {
			user, err := s.liveUser(ctx, tx, known)
			if err != nil {
				return signedIn{}, err
			}
			if user != nil {
				return signedIn{user: user}, s.Store.TouchIdentifier(ctx, tx, known.ID)
			}
		}
	}

	var user *store.User
	var joinedBy string
	for _, email := range append([]string{in.Email}, in.OtherEmails...) {
		email, _ = sharedmail.Forms(email)
		identifiers, err := s.Store.FindIdentifiersByEmail(ctx, tx, email)
		if err != nil {
			return signedIn{}, err
		}
		for i := range identifiers {
			known := &identifiers[i]
			if !known.Verified || (known.Kind != store.KindMagicLink && !byAccount(known.Kind)) {
				continue
			}
			owner, err := s.liveUser(ctx, tx, known)
			if err != nil {
				return signedIn{}, err
			}
			switch {
			case owner == nil:
			case in.Kind == store.KindMagicLink && known.Kind == store.KindMagicLink:
				return signedIn{user: owner}, s.Store.TouchIdentifier(ctx, tx, known.ID)
			case in.Kind == known.Kind:
				if email == in.Email {
					return signedIn{}, ErrAddressTaken
				}
			case user == nil:
				user, joinedBy = owner, email
			}
		}
		if user != nil {
			break
		}
	}

	newUser := &store.User{PrimaryEmail: in.Email, DisplayName: in.Name, PictureURL: in.Picture}
	if user == nil && in.WebID != uuid.Nil {
		byID, err := s.Store.GetUser(ctx, tx, in.WebID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			newUser.ID = in.WebID
		case err != nil:
			return signedIn{}, err
		case byID.DeletedAt == nil:
			identifiers, err := s.Store.ListIdentifiersForUser(ctx, tx, byID.ID)
			if err != nil {
				return signedIn{}, err
			}
			// A user who can sign in another way, also only with a wallet, may
			// have given this address up. Whoever owns it now is somebody else.
			if len(identifiers) == 0 {
				user = byID
			}
		}
	}

	created := user == nil
	if !created {
		removed, err := s.Store.WasRemoved(ctx, tx, user.ID, in.Kind, in.Subject)
		if err != nil {
			return signedIn{}, err
		}
		if removed {
			return signedIn{}, ErrRemoved
		}
	}
	if created {
		user = newUser
		if err := s.Store.CreateUser(ctx, tx, user); err != nil {
			return signedIn{}, retryRace(err)
		}
	}
	if err := s.Store.CreateIdentifier(ctx, tx, &store.Identifier{
		UserID:       user.ID,
		Kind:         in.Kind,
		Subject:      in.Subject,
		Email:        in.Email,
		Verified:     true,
		HostedDomain: in.HostedDomain,
	}); err != nil {
		return signedIn{}, retryRace(err)
	}
	if joinedBy != "" {
		return signedIn{user: user, joinedBy: joinedBy}, s.Store.InsertMergeAudit(ctx, tx, &store.MergeAudit{
			PrimaryUserID: user.ID,
			Reason:        string(in.Kind) + "_sign_in_joined",
			MatchedEmail:  joinedBy,
			MatchedVia:    "verified_identifier_email",
		})
	}
	// In the same transaction, so that no user is ever without a workspace.
	if _, err := s.Store.EnsurePersonalWorkspace(ctx, tx, user); err != nil {
		return signedIn{}, fmt.Errorf("auth: ensure personal workspace: %w", err)
	}
	if _, err := s.Store.ConsumeInvitesForEmail(ctx, tx, in.Email, user.ID); err != nil {
		return signedIn{}, fmt.Errorf("auth: consume invites: %w", err)
	}
	return signedIn{user: user, created: created}, nil
}

// liveUser returns the user of an identifier. When the account was deleted it
// returns nil and removes the identifier, which frees the address.
func (s *Service) liveUser(ctx context.Context, tx pgx.Tx, i *store.Identifier) (*store.User, error) {
	user, err := s.Store.GetUser(ctx, tx, i.UserID)
	if err != nil {
		return nil, err
	}
	if user.DeletedAt != nil {
		return nil, s.Store.DeleteIdentifier(ctx, tx, i.ID)
	}
	return user, nil
}

// retryRace makes WithTx start again when another sign-in of the same person
// was faster: Postgres has aborted this transaction, and the next attempt finds
// the rows of the winner.
func retryRace(err error) error {
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: %w", store.ErrRetryTx, err)
	}
	return err
}
