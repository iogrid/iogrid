// Package auth — Apple sign-in completer.
//
// Wires the AppleValidator + JWKS cache + store into a single
// transactional sign-in flow:
//
//   1. Validate the JWT (signature, iss, aud, nonce, exp). On failure,
//      surface ErrAppleTokenInvalid.
//   2. Compute SHA-256(apple_sub + APPLE_SUB_SALT). The salt is held in
//      the Service as a byte slice; sourced from env APPLE_SUB_SALT by
//      the bootstrap.
//   3. Find user by apple_sub_hash. On miss, find or create the user as every
//      other sign-in does (userForSignIn): the website signs people in with
//      Apple too, and one person is one user.
//   4. Remember the hash at the user; the canonical `identifiers` row
//      (kind='apple', subject=<raw sub>) is what the website looks for.
//   5. Issue the standard AuthBundle (access JWT + refresh token).
//
// Email handling: Apple may return a real address, an Apple
// private-relay address, or no email at all. The sub decides who somebody is;
// an address only joins a new sub to a user who has proven the same address, and
// only when Apple says that it is verified. One that is not is left out.

package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	sharedmail "github.com/iogrid/iogrid/coordinator/shared/mail"
)

// ErrAppleNotConfigured means that this installation has no sign-in with Apple.
var ErrAppleNotConfigured = errors.New("auth: apple sign-in not configured")

// AppleSignInResult is what the handler returns up. Mirrors the proto
// AppleSignInResponse but keeps store.User as the canonical user
// reference (handler converts to JSON).
type AppleSignInResult struct {
	Bundle         *Bundle
	NewUser        bool
	WalletAddress  string
	NonceValidated bool
}

// hashAppleSub computes SHA-256(rawSub + salt). Returns a fixed-size
// 32-byte slice (matching the BYTEA column width on users.apple_sub_hash).
func hashAppleSub(rawSub string, salt []byte) []byte {
	h := sha256.New()
	h.Write([]byte(rawSub))
	h.Write(salt)
	return h.Sum(nil)
}

// CompleteAppleSignIn validates the supplied identity token, finds or
// creates the user, mints a bundle, and returns the result.
//
// Concurrency: the find-or-create runs inside a Serializable tx so two
// concurrent first-launch attempts from the same Apple sub return the
// same user (the loser of the unique-violation race re-reads).
func (s *Service) CompleteAppleSignIn(ctx context.Context, idToken, clientNonce, fullName string, req *http.Request) (*AppleSignInResult, error) {
	if s.Apple == nil || s.AppleSubSalt == nil {
		return nil, ErrAppleNotConfigured
	}
	claims, err := s.Apple.Validate(ctx, idToken, clientNonce)
	if errors.Is(err, ErrAppleTokenInvalid) {
		return nil, Refusal{err}
	}
	if err != nil {
		return nil, err
	}
	if said := claims.EmailVerified; said != true && said != "true" {
		claims.Email = "" // nobody has proven it, so it says nothing about who this is
	}
	claims.Email, _ = sharedmail.Forms(claims.Email)
	hash := hashAppleSub(claims.Subject, s.AppleSubSalt)

	result := AppleSignInResult{NonceValidated: clientNonce != ""}
	var found signedIn
	err = s.Store.WithTx(ctx, func(tx pgx.Tx) error {
		// 1. Fast path: existing apple_sub_hash row.
		user, err := s.Store.FindUserByAppleSubHash(ctx, tx, hash)
		found = signedIn{user: user}
		switch {
		case err == nil:
			if err := s.ensureAppleIdentifierTx(ctx, tx, user.ID, claims.Subject, claims.Email); err != nil {
				return err
			}
		case !errors.Is(err, store.ErrNotFound):
			return fmt.Errorf("find user by apple_sub_hash: %w", err)
		default:
			// 2. New at the app. The website may know this person already, by the
			// same sub or by the same address.
			found, err = s.userForSignIn(ctx, tx, SignIn{Kind: store.KindApple, Subject: claims.Subject, Email: claims.Email, Name: fullName})
			if err != nil {
				return fmt.Errorf("apple: find or create the user: %w", err)
			}
			if err := s.Store.SetUserAppleSubHash(ctx, tx, found.user.ID, hash); err != nil {
				return fmt.Errorf("apple: remember the sub: %w", retryRace(err))
			}
		}
		if result.Bundle, err = s.issueBundleTx(ctx, tx, found.user, claims.Email, req, found.created, false); err != nil {
			return err
		}
		if result.WalletAddress, err = s.firstSolanaAddressTx(ctx, tx, found.user.ID); err != nil {
			return fmt.Errorf("apple: first solana address: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.NewUser = found.created
	s.notifyJoined(found, claims.Email)
	return &result, nil
}

// ensureAppleIdentifierTx makes sure the (kind=apple, subject=sub) row
// exists for the user. Idempotent across SEQUENTIAL re-bindings, but
// CONCURRENT races (two devices hitting first-launch at the same time)
// need to bubble through WithTx — see the inline note for the 23505
// branch below.
func (s *Service) ensureAppleIdentifierTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, sub, email string) error {
	existing, err := s.Store.FindIdentifierBySubject(ctx, tx, store.KindApple, sub)
	if err == nil && existing != nil {
		// Propagate the TouchIdentifier error: under Serializable
		// isolation a SQLSTATE 40001 here would otherwise silently
		// abort the rest of the transaction (every later statement
		// would then surface as 25P02 "current transaction is
		// aborted"). Bubbling lets WithTx see the 40001 and retry.
		if err := s.Store.TouchIdentifier(ctx, tx, existing.ID); err != nil {
			return fmt.Errorf("touch apple identifier: %w", err)
		}
		return nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("find apple identifier: %w", err)
	}
	ident := &store.Identifier{
		UserID:   userID,
		Kind:     store.KindApple,
		Subject:  sub,
		Email:    email,
		Verified: true,
	}
	if err := s.Store.CreateIdentifier(ctx, tx, ident); err != nil {
		if isUniqueViolation(err) {
			// A concurrent goroutine inserted the row between our
			// FindIdentifierBySubject and CreateIdentifier calls. The
			// 23505 has aborted this transaction at the Postgres level
			// (any further statement would return 25P02), so we cannot
			// just `return nil` — bounce back through WithTx and let
			// the next attempt hit the FindIdentifierBySubject fast
			// path. See #620.
			return fmt.Errorf("apple race lost on identifier ensure: %w", store.ErrRetryTx)
		}
		return fmt.Errorf("create apple identifier: %w", err)
	}
	return nil
}

// firstSolanaAddressTx fetches the first base58 Solana address bound to
// the user, or "" if none. Used to populate AppleSignInResponse.wallet_address.
//
// Returns the error from the underlying ListIdentifiersForUser so the
// caller can propagate SQLSTATE 40001 back through WithTx for retry.
// (Swallowing it silently would let the transaction continue in an
// aborted state and surface every later statement as 25P02 "current
// transaction is aborted".)
func (s *Service) firstSolanaAddressTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (string, error) {
	idents, err := s.Store.ListIdentifiersForUser(ctx, tx, userID)
	if err != nil {
		return "", err
	}
	for _, i := range idents {
		if i.Kind == store.KindSolana && i.Subject != "" {
			return i.Subject, nil
		}
	}
	return "", nil
}
