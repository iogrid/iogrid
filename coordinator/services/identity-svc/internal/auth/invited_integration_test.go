//go:build integration

package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/oauth/google"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
)

const ann = "ann@example.org"

// invite and uninvite are what the command of the operator does.
func (p people) invite(typed string) {
	p.Helper()
	if _, _, err := p.svc.Invite(context.Background(), typed); err != nil {
		p.Fatal(err)
	}
}

func (p people) uninvite(typed string) {
	p.Helper()
	if _, was, err := p.svc.Uninvite(context.Background(), typed); err != nil || !was {
		p.Fatalf("take %s off the list: %v, %v", typed, was, err)
	}
}

// staysOutside runs one attempt to come in, and looks what it has left behind.
func (p people) staysOutside(what string, attempt func() error) {
	p.Helper()
	const rows = `SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM identifiers) + (SELECT count(*) FROM sessions) + (SELECT count(*) FROM workspaces)`
	before := p.count(rows)
	if err := attempt(); !errors.Is(err, ErrNotInvited) {
		p.Errorf("%s: %v, want ErrNotInvited", what, err)
	}
	if after := p.count(rows); after != before {
		p.Errorf("%s: %d new rows", what, after-before)
	}
}

func (p people) atWebsite(in SignIn) func() error {
	return func() error {
		_, _, err := p.svc.SignInUser(context.Background(), in)
		return err
	}
}

func (p people) withGoogle(subject, email string) func() error {
	return func() error {
		_, err := p.svc.signInWithGoogle(context.Background(), &google.Identity{Subject: subject, Email: email, EmailVerified: true, VerifiedSecondaries: []string{ann}}, request())
		return err
	}
}

func (p people) refresh(token string) func() error {
	return func() error {
		_, err := p.svc.Refresh(context.Background(), token, request())
		return err
	}
}

func request() *http.Request { return httptest.NewRequest(http.MethodPost, "/", nil) }

// mailTo asks for a link at the API and returns its token, or "" without a mail.
func (p people) mailTo(email string) string {
	p.Helper()
	p.svc.Wait()
	p.sender.Inbox = nil
	answer, err := p.svc.RequestMagicLink(context.Background(), email, "", "", store.IntentSignIn)
	if err != nil || !answer.Accepted {
		p.Fatalf("%s hears %v, %v", email, answer, err)
	}
	p.svc.Wait()
	if len(p.sender.Inbox) == 0 {
		return ""
	}
	return extractTokenFromLink(p.T, p.sender.Inbox[0].TextBody)
}

// The person has proven the address, whichever way, and it is not on the list.
func TestClosed_OnlyExactlyTheInvitedAddress(t *testing.T) {
	p := newPeople(t)
	p.svc.InvitedOnly = true
	p.invite("Ann@Example.org")
	p.invite("kate@xn--bcher-kva.example")

	for _, email := range []string{
		"stranger@example.org",
		"ann+x@example.org", "an.n@example.org", "ann.@example.org", "aann@example.org",
		"ann@example.org.evil.example", "ann@mail.example.org", "ann@example.com", "ann@example.org@evil.example",
		"\u0430nn@example.org",               // a Cyrillic a
		"a\u0301nn@example.org",              // an accent
		"ann@ex\u0430mple.org",               // and in the domain
		"an\u200bn@example.org",              // nothing to see
		"%nn@example.org", "_nn@example.org", // signs with a meaning for LIKE
		"kate@bucher.example",
	} {
		p.staysOutside(email, p.atWebsite(SignIn{Kind: store.KindMagicLink, Email: email, WebID: uuid.New()}))
		p.staysOutside(email+" with Google", p.withGoogle("g-"+email, email))
		if token := p.mailTo(plainOr(email, "stranger@example.org")); token != "" {
			t.Errorf("%s got a link", email)
		}
	}

	p.webLink(ann)
	p.webLink("kate@bücher.example")
	p.same("the other form of the domain", p.webLink("kate@bücher.example"), p.webLink("kate@xn--bcher-kva.example"))
}

// plainOr is the address, or another one where it is none that a mail goes to.
func plainOr(email, other string) string {
	if _, err := plainAddress(email); err != nil {
		return other
	}
	return email
}

// An invited person comes in every way, and has one workspace, also when she asks
// several times at once.
func TestClosed_AnInvitedPersonComesIn(t *testing.T) {
	p := newPeople(t)
	p.svc.InvitedOnly = true
	p.invite(ann)

	var at sync.WaitGroup
	for range 8 {
		at.Go(func() {
			if err := p.atWebsite(SignIn{Kind: store.KindMagicLink, Email: ann, WebID: uuid.New()})(); err != nil {
				t.Error(err)
			}
		})
	}
	at.Wait()
	first := p.webLink(ann)
	if n := p.count(`SELECT count(*) FROM users`); n != 1 {
		t.Errorf("%d users, want 1", n)
	}
	p.same("at the API", first, p.apiLink("ANN@example.org"))
	p.same("Google", first, p.apiGoogle("ann", ann))
	if n := p.count(`SELECT count(*) FROM workspaces WHERE owner_user_id = $1`, first.ID); n != 1 {
		t.Errorf("%d workspaces, want 1", n)
	}
}

// Who asks for a link hears the same, invited or not, in the first question and
// however often; only the mail is missing.
func TestClosed_NobodyLearnsWhoIsInvited(t *testing.T) {
	p := newPeople(t)
	p.webLink("before@example.org") // has an account, and is not invited
	p.svc.InvitedOnly = true
	p.invite(ann)
	for _, c := range []struct {
		email string
		mails int
	}{{"stranger@example.org", 0}, {"before@example.org", 0}, {ann, 3}} {
		mails := 0
		for range 9 {
			if p.mailTo(c.email) != "" {
				mails++
			}
			counted, err := p.svc.CountMail(context.Background(), DoorWebsite, c.email, "203.0.113.7")
			if counted || err != nil {
				t.Errorf("%s at the website: %v, %v", c.email, counted, err)
			}
		}
		if mails != c.mails {
			t.Errorf("%d mails to %s, want %d", mails, c.email, c.mails)
		}
	}
	for email, want := range map[string]bool{"stranger@example.org": false, "before@example.org": false, ann: true} {
		if leaves, err := p.svc.MailLeaves(context.Background(), DoorWebsite, email); err != nil || leaves != want {
			t.Errorf("a mail of the website to %s: %v, %v", email, leaves, err)
		}
	}
	// The console has a list of its own.
	if leaves, err := p.svc.MailLeaves(context.Background(), DoorConsole, "administrator@example.org"); err != nil || !leaves {
		t.Errorf("a mail of the console: %v, %v", leaves, err)
	}
}

// Who is taken off the list is out: with a new sign-in, with a link from before,
// and with the session that is open. Back on the list, nothing is lost.
func TestClosed_ARemovedPerson(t *testing.T) {
	p := newPeople(t)
	p.svc.InvitedOnly = true
	p.invite(ann)
	complete := func(token string) (*Bundle, error) {
		return p.svc.CompleteMagicLink(context.Background(), token, request())
	}
	open, err := complete(p.mailTo(ann))
	if err != nil {
		t.Fatal(err)
	}
	link := p.mailTo(ann)
	p.uninvite("ANN@example.org")

	p.staysOutside("a new sign-in", p.atWebsite(SignIn{Kind: store.KindMagicLink, Email: ann}))
	p.staysOutside("a link from before", func() error { _, err := complete(link); return err })
	p.staysOutside("the open session", p.refresh(open.RefreshToken))
	if p.mailTo(ann) != "" {
		t.Error("she got a new link")
	}

	p.invite(ann)
	if open, err = p.svc.Refresh(context.Background(), open.RefreshToken, request()); err != nil {
		t.Errorf("the session of a person who is back: %v", err)
	}
	back, err := complete(link)
	if err != nil {
		t.Fatalf("her link: %v", err)
	}
	p.same("back again", open.User, back.User)
	if _, err := complete(link); err == nil || errors.Is(err, ErrNotInvited) {
		t.Errorf("the link works twice: %v", err)
	}
}

// Nothing that a person can write or have written opens the door.
func TestClosed_AnotherWayRound(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()

	// While everybody could come in.
	stranger := p.webLink("stranger@example.org")
	session, err := p.svc.CompleteMagicLink(ctx, p.mailTo("stranger@example.org"), request())
	if err != nil {
		t.Fatal(err)
	}
	link := p.mailTo("stranger@example.org")
	p.apiGoogle("moves", "moves@example.org")
	owner := p.webLink(ann)
	if err := p.svc.Store.CreateIdentifier(ctx, nil, &store.Identifier{UserID: owner.ID, Kind: store.KindMagicLink, Email: "second@example.org", Verified: true}); err != nil {
		t.Fatal(err)
	}
	// What the version before writes, which runs beside this one while it is rolled out.
	if _, err := p.db.Exec(ctx, `INSERT INTO sessions (user_id, refresh_token_hash, expires_at) VALUES ($1, $2, now() + interval '1 day')`, owner.ID, tokens.SHA256Hex("old")); err != nil {
		t.Fatal(err)
	}

	p.svc.InvitedOnly = true
	p.invite(ann)
	if _, err := p.svc.Store.UpdateUserProfile(ctx, nil, stranger.ID, "", ann, ""); err != nil {
		t.Fatal(err)
	}
	p.staysOutside("a session from before", p.refresh(session.RefreshToken))
	p.staysOutside("a link from before", func() error { _, err := p.svc.CompleteMagicLink(ctx, link, request()); return err })
	p.staysOutside("a session that names no address", p.refresh("old"))
	p.staysOutside("an invited address in the profile", p.atWebsite(SignIn{Kind: store.KindMagicLink, Email: "stranger@example.org", WebID: stranger.ID}))
	p.staysOutside("the id of an invited person", p.atWebsite(SignIn{Kind: store.KindMagicLink, Email: "third@example.org", WebID: owner.ID}))
	p.staysOutside("the second address of an invited person", p.atWebsite(SignIn{Kind: store.KindMagicLink, Email: "second@example.org"}))
	p.staysOutside("an invited address that Google knows too", p.withGoogle("moves", "moves@example.org"))
	p.staysOutside("a Google account that is known, with a new address", p.withGoogle("moves", "moved@example.org"))
	if user := p.apiGoogle("moves", ann); user.PrimaryEmail != "moves@example.org" {
		t.Errorf("a Google account with an invited address now: %+v", user)
	}
}

func TestClosed_Apple(t *testing.T) {
	svc, f, cleanup := newTestServiceWithApple(t)
	defer cleanup()
	p := people{t, svc, nil, svc.Store.Pool}
	svc.InvitedOnly = true
	p.invite(ann)
	with := func(subject, email string) func() error {
		return func() error {
			claims := freshClaims(subject, AppleAudience, AppleIssuer, "n", time.Now().Add(5*time.Minute))
			claims.Email = email
			_, err := svc.CompleteAppleSignIn(context.Background(), f.sign(t, "", claims), "n", "", request())
			return err
		}
	}
	p.staysOutside("a stranger", with("1", "stranger@example.org"))
	p.staysOutside("somebody without an address", with("2", ""))
	if err := with("3", ann)(); err != nil {
		t.Error(err)
	}
	p.staysOutside("a known person whose token has another address now", with("3", "moved@example.org"))
	p.uninvite(ann)
	p.staysOutside("a removed person", with("3", ann))
}

func TestClosed_AWallet(t *testing.T) {
	p := newPeople(t)
	p.svc.InvitedOnly = true
	key, address := freshWallet(t)
	p.staysOutside("a wallet", func() error {
		start, err := p.svc.StartSiwsBinding(context.Background(), uuid.Nil, address)
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.svc.CompleteSiwsBinding(context.Background(), uuid.Nil, address, signChallenge(key, start.Challenge), true, request())
		return err
	})
}

// A list that cannot be read lets in nobody, and is no answer about the person.
func TestClosed_WithoutTheList(t *testing.T) {
	p := newPeople(t)
	p.svc.InvitedOnly = true
	p.invite(ann)
	link := p.mailTo(ann)
	if _, err := p.db.Exec(context.Background(), `ALTER TABLE invited_addresses RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	for what, attempt := range map[string]func() error{
		"at the website": p.atWebsite(SignIn{Kind: store.KindMagicLink, Email: ann}),
		"at the API":     func() error { _, err := p.svc.CompleteMagicLink(context.Background(), link, request()); return err },
	} {
		if _, refusal := errors.AsType[Refusal](attempt()); refusal || attempt() == nil {
			t.Errorf("%s: %v, want a fault", what, attempt())
		}
	}
	if p.mailTo(ann) != "" {
		t.Error("a mail left")
	}
}

// An open installation asks for no list.
func TestOpen_EverybodyComesIn(t *testing.T) {
	p := newPeople(t)
	for i := range 3 {
		p.webLink(fmt.Sprintf("person%d@example.org", i))
	}
	bundle, err := p.svc.CompleteMagicLink(context.Background(), p.mailTo("person@example.org"), request())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.refresh(bundle.RefreshToken)(); err != nil {
		t.Error(err)
	}
}
