package auth

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// ErrTooManyMails refuses a mail with a sign-in link. It is the same for every
// address, so it tells nobody who has an account.
var ErrTooManyMails = errors.New("too many sign-in links were asked for; please try again in an hour")

// Door is a place where somebody asks for a mail with a sign-in link. Each has
// its own counts: who asks at one door uses up nothing at another. That matters
// because a link leads back to its own door, one from the API signs nobody in at
// the website.
type Door string

const (
	DoorAPI     Door = "api"
	DoorStepUp  Door = "step-up"
	DoorWebsite Door = "website"
	DoorConsole Door = "console"
)

// CountMail counts a mail with a sign-in link for its mailbox, before the link is
// made. Who asks sees this answer and nothing else. It does not look whether the
// address has an account.
func (s *Service) CountMail(ctx context.Context, door Door, email string) error {
	email, err := plainAddress(email)
	if err != nil {
		return err
	}
	if !s.within(ctx, s.perMailbox(door, email)) {
		return ErrTooManyMails
	}
	return nil
}

// MailLeaves decides about a counted mail once the person has the answer. A mail
// to an address with an account always leaves. Any other address is counted for
// the caller, and all callers whose address is not known have one count together:
// however many mails they ask for, nobody who has an account waits for that. The
// person is not told when a mail stays here, because only an address without an
// account can have that.
func (s *Service) MailLeaves(ctx context.Context, door Door, email, sourceIP string) (bool, error) {
	email, err := plainAddress(email)
	if err != nil {
		return false, err
	}
	known, err := s.Store.HasAccount(ctx, nil, email)
	if err != nil {
		s.giveBack(ctx, s.perMailbox(door, email))
		return false, err
	}
	if known || s.within(ctx, s.perCaller(door, sourceIP)) {
		return true, nil
	}
	s.Logger.Warn("a sign-in link stays here: the limit for new addresses is reached", slog.String("door", string(door)))
	return false, nil
}

// LinkFailed gives back what CountMail has counted, for a mail that nobody has
// tried to send: the database or the mail server was away, for every address.
func (s *Service) LinkFailed(ctx context.Context, door Door, email string) error {
	email, err := plainAddress(email)
	if err == nil {
		s.giveBack(ctx, s.perMailbox(door, email))
	}
	return err
}

// MailFailed gives back what was counted for a mail that has left and that the
// mail server did not take.
func (s *Service) MailFailed(ctx context.Context, door Door, email, sourceIP string) error {
	email, err := plainAddress(email)
	if err != nil {
		return err
	}
	known, err := s.Store.HasAccount(ctx, nil, email)
	if err != nil {
		return err
	}
	// The mail to an address with an account was not counted for the caller. When
	// the caller has no mails left, nothing is given back for it either: no other
	// address could get something back now, so that would tell who has an account.
	caller := s.perCaller(door, sourceIP)
	if known && !s.within(ctx, caller) {
		return nil
	}
	s.giveBack(ctx, s.perMailbox(door, email), caller)
	return nil
}

func (s *Service) perMailbox(door Door, email string) ratelimit.Limit {
	return ratelimit.Limit{Key: "ml:" + string(door) + ":email:" + mailbox(email), Most: s.MagicLinkPerEmailPerHour}
}

func (s *Service) perCaller(door Door, sourceIP string) ratelimit.Limit {
	key := "ml:" + string(door) + ":"
	if caller := server.Caller(sourceIP); caller != "" {
		return ratelimit.Limit{Key: key + "ip:" + caller, Most: s.MagicLinkPerIPPerHour}
	}
	s.unknown.Seen(s.Logger, sourceIP)
	return ratelimit.Limit{Key: key + "unknown-ip", Most: s.MagicLinkUnknownIPPerHour}
}

// within counts one mail in this limit, or says that it is reached. A limiter
// that is away refuses nobody.
func (s *Service) within(ctx context.Context, limit ratelimit.Limit) bool {
	if s.Limiter == nil {
		return true
	}
	ctx, cancel := forLimiter(ctx)
	defer cancel()
	ok, err := s.Limiter.Allow(ctx, time.Hour, limit)
	if err != nil {
		s.Logger.Error("the limiter is away: mails with a sign-in link are not limited", slog.String("error", err.Error()))
		return true
	}
	return ok
}

func (s *Service) giveBack(ctx context.Context, limits ...ratelimit.Limit) {
	if s.Limiter == nil {
		return
	}
	ctx, cancel := forLimiter(ctx)
	defer cancel()
	if err := s.Limiter.GiveBack(ctx, limits...); err != nil {
		s.Logger.Error("the limiter is away: a mail that did not leave stays counted", slog.String("error", err.Error()))
	}
}

// forLimiter: a caller who hangs up is counted all the same, and nobody waits
// long for a limiter that does not answer.
func forLimiter(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
}

// plainAddress is the address a link goes to: in small letters and one Unicode
// form, as plainAddress of the website (web/src/lib/address.ts), and with the
// letters of a domain that came as xn--.
func plainAddress(typed string) (string, error) {
	return mail.Address(strings.ToLower(norm.NFKC.String(typed)))
}

// mailbox names the mailbox behind a plain address, only to count its mails:
// for the sign-in every address stays its own person. What follows a "+" is a
// tag that Gmail, Outlook, iCloud and many mail servers deliver to the address
// without it. A dot makes another mailbox, but not at Gmail.
func mailbox(address string) string {
	local, domain, _ := strings.Cut(address, "@")
	local = cases.Fold().String(local) // a domain has one spelling already
	if name, _, tagged := strings.Cut(local, "+"); tagged && name != "" {
		local = name
	}
	if domain == "gmail.com" || domain == "googlemail.com" {
		local, domain = strings.ReplaceAll(local, ".", ""), "gmail.com"
	}
	return local + "@" + domain
}
