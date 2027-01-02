package auth

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// ErrTooManyMails refuses a mail with a sign-in link. It is the same for every
// address, so it tells nobody who has an account or is invited.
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
	DoorCode    Door = "code" // at the website: only its callers are counted here, the rest in the database
	DoorWish    Door = "wish" // no mail at all: somebody leaves his address (wishes.go)
)

// CountMail is asked before a link is made. Who asks sees when it refuses, so
// nothing here depends on whether the address has an account. It refuses only
// when this very address has had its mails of the hour at this door; while the
// installation is closed, when the caller has asked too often, for whomever.
//
// A mail that it has counted leaves, for every address, or comes back with
// MailFailed. It does not count one when the caller, or the mailbox behind
// another spelling, has had its mails: MailLeaves then decides, once the person
// has the answer.
func (s *Service) CountMail(ctx context.Context, door Door, email, sourceIP string) (counted bool, err error) {
	email, err = plainAddress(email)
	if err != nil {
		return false, err
	}
	if door == DoorConsole {
		return false, nil // it mails only to its administrators, and nobody is to see to whom
	}
	if s.InvitedOnly { // only to the invited, and MailLeaves asks for them
		if s.reached(ctx, s.perCaller(door, sourceIP)) != "" {
			return false, ErrTooManyMails
		}
		return false, nil
	}
	limits := s.beforeTheAnswer(door, email, sourceIP)
	switch s.reached(ctx, limits...) {
	case "":
		return true, nil
	case limits[0].Key:
		return false, ErrTooManyMails
	}
	return false, nil
}

// MailLeaves decides about a mail that CountMail has not counted, once the person
// has the answer. It leaves only to an address with an account (while the
// installation is closed, to one that is invited), or from the console, which asks
// only for its administrators: they get a link however many others somebody has
// asked for. A count of its own for this very address limits these. The person is
// not told when a mail stays here.
func (s *Service) MailLeaves(ctx context.Context, door Door, email string) (bool, error) {
	email, err := plainAddress(email)
	if err != nil {
		return false, err
	}
	known := door == DoorConsole
	if !known {
		hasOne := s.Store.HasAccount
		if s.InvitedOnly {
			hasOne = s.Store.Invited
		}
		if known, err = hasOne(ctx, nil, email); err != nil {
			return false, err
		}
	}
	if known && s.reached(ctx, s.afterTheAnswer(door, email)) == "" {
		return true, nil
	}
	s.Logger.Warn("a sign-in link stays here: a limit is reached, or the address is not known", slog.String("door", string(door)))
	return false, nil
}

// MailFailed gives back what was counted for a mail that has not left: counted
// says whether by CountMail, or by MailLeaves.
func (s *Service) MailFailed(ctx context.Context, door Door, email, sourceIP string, counted bool) error {
	email, err := plainAddress(email)
	if err != nil {
		return err
	}
	if counted {
		s.giveBack(ctx, s.beforeTheAnswer(door, email, sourceIP)...)
	} else {
		s.giveBack(ctx, s.afterTheAnswer(door, email))
	}
	return nil
}

// beforeTheAnswer are the counts of CountMail, first the one for this very
// address: another spelling is another person, who cannot use hers up.
func (s *Service) beforeTheAnswer(door Door, email, sourceIP string) []ratelimit.Limit {
	key := "ml:" + string(door) + ":"
	limits := []ratelimit.Limit{{Key: key + "email:" + email, Most: s.MagicLinkPerEmailPerHour}}
	if box := mailbox(email); box != email {
		limits = append(limits, ratelimit.Limit{Key: key + "mailbox:" + box, Most: s.MagicLinkPerEmailPerHour})
	}
	return append(limits, s.perCaller(door, sourceIP))
}

func (s *Service) afterTheAnswer(door Door, email string) ratelimit.Limit {
	return ratelimit.Limit{Key: "ml:" + string(door) + ":account:" + email, Most: s.MagicLinkPerEmailPerHour}
}

// perCaller counts every mail, also those to addresses with an account, or its
// state would say who has one. Only the others wait for it; while the installation
// is closed it counts every question, and everybody waits.
func (s *Service) perCaller(door Door, sourceIP string) ratelimit.Limit {
	key := "ml:" + string(door) + ":"
	if caller := server.Caller(sourceIP); caller != "" {
		return ratelimit.Limit{Key: key + "ip:" + caller, Most: s.MagicLinkPerIPPerHour}
	}
	s.unknown.Seen(s.Logger, sourceIP)
	return ratelimit.Limit{Key: key + "unknown-ip", Most: s.MagicLinkUnknownIPPerHour}
}

// reached counts one mail in all of these limits, or in none and names the first
// that is reached. A limiter that is away refuses nobody.
func (s *Service) reached(ctx context.Context, limits ...ratelimit.Limit) string {
	if s.Limiter == nil {
		return ""
	}
	ctx, cancel := forLimiter(ctx)
	defer cancel()
	reached, err := s.Limiter.Allow(ctx, time.Hour, limits...)
	if err != nil {
		s.Logger.Error("the limiter is away: mails with a sign-in link are not limited", slog.String("error", err.Error()))
		return ""
	}
	return reached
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

// PlainAddress is the address that somebody typed, as every list and every code here has it.
func PlainAddress(typed string) (string, error) { return plainAddress(typed) }

// plainAddress is the address a link goes to: in small letters and one Unicode
// form, as plainAddress of the website (web/src/lib/address.ts), and with the
// letters of a domain that came as xn--.
func plainAddress(typed string) (string, error) {
	return mail.Address(strings.ToLower(norm.NFKC.String(typed)))
}

// MailboxMark is a one-way fingerprint of the mailbox that a person signs in with, for what is given once for each. It is
// of an address that they have proven: the one on the profile everybody writes as they like. Empty: they have none, as
// somebody with only a wallet.
func (s *Service) MailboxMark(ctx context.Context, person uuid.UUID) (string, error) {
	all, err := s.Store.ListIdentifiersForUser(ctx, nil, person)
	if err != nil {
		return "", err
	}
	for _, way := range all { // the oldest comes first
		if !way.Verified || way.Email == "" {
			continue
		}
		address, err := plainAddress(way.Email)
		if err != nil {
			return "", err
		}
		return tokens.SHA256Hex("mailbox " + mailbox(address)), nil
	}
	return "", nil
}

// mailbox names the mailbox behind a plain address, so that nobody floods it with
// ever new spellings. For the sign-in, and for the count of the address itself,
// each spelling is its own person. What follows a "+" is a tag that Gmail,
// Outlook, iCloud and many mail servers deliver to the address without it. A dot
// makes another mailbox, but not at Gmail.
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
