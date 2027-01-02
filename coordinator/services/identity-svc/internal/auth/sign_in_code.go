package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// Notices mails a sign-in code.
type Notices interface {
	// Ready says whether a mail can leave now, without one.
	Ready(ctx context.Context) error
	SendCode(ctx context.Context, to, code string, goodFor time.Duration) error
}

// The rules of a sign-in code (docs/adr/0010-invited-only.md). InAll is for everybody together: below the 1,800 that the
// mail service takes, and so high that nobody locks all others out with invented addresses.
var (
	codesAnHour = store.CodesAnHour{Mailbox: 5, MailboxAll: 20, InAll: 1000}
	codeTries   = store.CodeTries{GoodFor: CodeGoodFor, Wrong: 5, ADay: 25}
)

const (
	CodeGoodFor   = 10 * time.Minute
	browserSecret = 32 // characters at least

	// ErrNoMail: no mail can leave now, for whomever.
	ErrNoMail = fault.Away("auth: a sign-in code cannot be mailed just now")
)

// ErrNoBrowser refuses a question that does not say which browser asks.
var ErrNoBrowser = errors.New("auth: a sign-in code belongs to a browser, and none is named")

// SendsCodes says whether somebody can sign in with a code.
func (s *Service) SendsCodes() bool { return s.Notices != nil }

// AskForCode is somebody at the website who wants a code by mail. secret is what the
// cookie of the browser has: the code is good only together with it.
//
// Nothing that she hears depends on whether the address has an account or is
// invited: that is asked after the answer, and then the mail leaves or stays. A mail
// service that is away, and a limit, show for every address.
//
// known: the caller, a service of ours, has seen that this browser signed in with this
// address before.
func (s *Service) AskForCode(ctx context.Context, email, secret, sourceIP string, known bool) error {
	email, err := plainAddress(email)
	if err != nil {
		return err
	}
	if len(secret) < browserSecret {
		return ErrNoBrowser
	}
	if limit := s.perCaller(DoorCode, sourceIP); s.reached(ctx, limit) != "" {
		// Where nobody has an address of his own this shuts the door for everybody.
		s.Logger.Warn("a sign-in code is refused: one caller, or all without an address of their own together, asked too often",
			slog.Int("in_an_hour", limit.Most))
		return store.ErrTooManyCodes
	}
	if err := s.Notices.Ready(ctx); err != nil {
		return fmt.Errorf("%w: %w", ErrNoMail, err)
	}
	id, err := s.Store.CountCodeQuestion(ctx, store.CodeQuestion{
		Address: email, Mailbox: mailbox(email), Browser: tokens.SHA256Hex(secret), Known: known,
	}, codesAnHour)
	if err != nil {
		return err
	}
	s.mails.Go(func() { s.mailCode(context.WithoutCancel(ctx), id, email, secret) })
	return nil
}

// mailCode makes the code of a question and has it mailed, if one may leave.
func (s *Service) mailCode(ctx context.Context, id int64, email, secret string) {
	ctx, cancel := context.WithTimeout(ctx, lastMail)
	defer cancel()
	err := s.mayEnter(ctx, nil, email)
	if errors.Is(err, ErrNotInvited) {
		s.Logger.Warn("a sign-in code stays here: the address is not invited")
		return
	}
	var code string
	if err == nil {
		code, err = newCode()
	}
	if err == nil {
		err = s.Store.SetCode(ctx, id, codeHash(secret, email, code), codesAnHour.InAll)
	}
	if err == nil {
		err = s.Notices.SendCode(ctx, email, code, CodeGoodFor)
	}
	if err != nil {
		s.Logger.Error("a sign-in code was not sent", slog.String("error", err.Error()))
	}
}

// UseCode uses up the code of this address and this browser. It proves the address
// as a link does; whether the person comes in is asked after it, where every sign-in
// of the website ends (SignInUser). The other answers are ErrCodeWrong, ErrCodeOld
// and ErrCodeTries of the store, the same for an address that has got no mail.
func (s *Service) UseCode(ctx context.Context, email, secret, code string) error {
	_, err := s.proveByCode(ctx, email, secret, code)
	return err
}

// proveByCode is UseCode, and returns the address in the form that the code has proven.
func (s *Service) proveByCode(ctx context.Context, typed, secret, code string) (string, error) {
	email, err := plainAddress(typed)
	if err != nil {
		return "", err
	}
	if len(secret) < browserSecret {
		return "", ErrNoBrowser
	}
	return email, s.Store.UseCode(ctx, email, tokens.SHA256Hex(secret), codeHash(secret, email, code), codeTries)
}

// SignInWithCode is UseCode for a program of ours that keeps its own session, as the app on an
// iPhone does: whoever proves the address and may come in gets what a link gives. secret is
// one that this copy of the program has made up.
func (s *Service) SignInWithCode(ctx context.Context, email, secret, code string, req *http.Request) (*Bundle, error) {
	email, err := s.proveByCode(ctx, email, secret, code)
	if err != nil {
		return nil, err
	}
	var bundle *Bundle
	var found signedIn
	err = s.Store.WithTx(ctx, func(tx pgx.Tx) error {
		var err error
		if found, err = s.userForSignIn(ctx, tx, SignIn{Kind: store.KindMagicLink, Email: email}); err != nil {
			return err
		}
		bundle, err = s.issueBundleTx(ctx, tx, found.user, email, req, found.created, found.joinedBy != "")
		return err
	})
	if err != nil {
		return nil, err
	}
	s.notifyJoined(found, email)
	return bundle, nil
}

// newCode returns six digits, each of the million as likely as the others.
func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n), nil
}

// codeHash is keyed with the secret of the browser, which is stored nowhere: a
// million codes are tried in a moment by whoever reads the table.
func codeHash(secret, email, code string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(email + "\n" + code))
	return hex.EncodeToString(h.Sum(nil))
}
