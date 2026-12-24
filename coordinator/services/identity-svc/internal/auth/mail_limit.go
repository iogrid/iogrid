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
// limit and every address, so it tells nobody who has an account.
var ErrTooManyMails = errors.New("too many sign-in links were asked for; please try again in an hour")

// CountSignInMail is asked by who sends mails with a sign-in link itself, the
// website and the admin console, before each of them. Their mails and those of
// RequestMagicLink have the same limits and the same counts; only one address at
// the console has a count of its own, so that no link asked for at the website
// keeps an administrator out.
func (s *Service) CountSignInMail(ctx context.Context, email, sourceIP string, console bool) error {
	email, err := plainAddress(email)
	if err != nil {
		return err
	}
	place := ""
	if console {
		place = "console:"
	}
	return s.limitMails(ctx, place+mailbox(email), sourceIP)
}

// limitMails counts one mail for its mailbox and for the caller. All callers
// whose address is not known have one count together. A limiter that is away
// refuses nobody.
func (s *Service) limitMails(ctx context.Context, countedAs, sourceIP string) error {
	if s.Limiter == nil {
		return nil
	}
	caller := ratelimit.Limit{Key: "ml:ip:" + server.Caller(sourceIP), Most: s.MagicLinkPerIPPerHour}
	if server.Caller(sourceIP) == "" {
		s.unknown.Seen(s.Logger, sourceIP)
		caller = ratelimit.Limit{Key: "ml:unknown-ip", Most: s.MagicLinkUnknownIPPerHour}
	}
	// A caller who hangs up is counted all the same, and nobody waits long for a
	// limiter that does not answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	ok, err := s.Limiter.Allow(ctx, time.Hour, caller,
		ratelimit.Limit{Key: "ml:email:" + countedAs, Most: s.MagicLinkPerEmailPerHour})
	if err != nil {
		s.Logger.Error("the limiter is away: mails with a sign-in link are not limited", slog.String("error", err.Error()))
		return nil
	}
	if !ok {
		return ErrTooManyMails
	}
	return nil
}

// plainAddress is the address a link goes to, and the one the person is then
// signed in with: in small letters and one Unicode form, as plainAddress of the
// website (web/src/lib/address.ts).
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
