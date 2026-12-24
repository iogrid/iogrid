//go:build integration

package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// The mails of the website and those of the API are counted together, and a step-up
// is one of them.
func TestMailsHaveOneCount(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	const email, home = "kate@example.org", "203.0.113.7"
	kate := p.webLink(email)
	api := func() error {
		_, err := p.svc.RequestMagicLink(ctx, email, "", home, store.IntentSignIn)
		return err
	}
	website := func() error { return p.svc.CountSignInMail(ctx, "Kate@Example.org ", home, false) }
	stepUp := func() error { return p.svc.RequestStepUp(ctx, kate.ID, home) }

	for i, ask := range []func() error{website, api, stepUp} {
		if err := ask(); err != nil {
			t.Fatalf("mail %d: %v", i+1, err)
		}
	}
	for i, ask := range []func() error{website, api, stepUp} {
		if err := ask(); !errors.Is(err, ErrTooManyMails) {
			t.Errorf("one mail more, way %d: %v, want ErrTooManyMails", i+1, err)
		}
	}
	if n := len(p.sender.Inbox); n != 2 {
		t.Errorf("%d mails of identity-svc, want 2", n)
	}
	// Nobody has an account with this address, and the answer is the same.
	for range 3 {
		_ = p.svc.CountSignInMail(ctx, "nobody@example.org", home, false)
	}
	if _, err := p.svc.RequestMagicLink(ctx, "nobody@example.org", "", home, store.IntentSignIn); !errors.Is(err, ErrTooManyMails) {
		t.Errorf("an address without an account: %v, want ErrTooManyMails", err)
	}
}

// mailbag gives each mail on as it is sent.
type mailbag chan string

func (b mailbag) Send(_ context.Context, m mail.Message) error {
	b <- m.To
	return nil
}

func TestTheNoticeOfAJoinGoesToProvenAddresses(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	mails := make(mailbag, 10)
	p.svc.Mail = mails
	arrived := func(n int) (to []string) {
		t.Helper()
		for range n {
			select {
			case address := <-mails:
				to = append(to, address)
			case <-time.After(10 * time.Second):
				t.Fatalf("mails to %v, want %d", to, n)
			}
		}
		select {
		case address := <-mails:
			t.Errorf("one more mail, to %s", address)
		case <-time.After(300 * time.Millisecond):
		}
		slices.Sort(to)
		return to
	}
	join := func(name string, primary string) {
		t.Helper()
		user := p.webLink(name + "@example.org")
		if _, err := p.svc.Store.UpdateUserProfile(ctx, nil, user.ID, "", primary, ""); err != nil {
			t.Fatal(err)
		}
		p.web(SignIn{Kind: store.KindGoogle, Subject: name, Email: name + ".new@example.org", OtherEmails: []string{name + "@example.org"}})
	}

	// Written there by the person, proven by nobody.
	join("ann", "somebody.else@example.org")
	if to := arrived(2); !slices.Equal(to, []string{"ann.new@example.org", "ann@example.org"}) {
		t.Errorf("the notice went to %v", to)
	}

	// Proven by another sign-in of the same person.
	ben := p.webLink("ben@example.org")
	if _, err := p.db.Exec(ctx, `INSERT INTO identifiers (id, user_id, kind, subject, email, verified) VALUES ($1, $2, 'magic_link', 'ben.first@example.org', 'ben.first@example.org', true)`, uuid.New(), ben.ID); err != nil {
		t.Fatal(err)
	}
	join("ben", "Ben.First@example.org")
	if to := arrived(3); !slices.Equal(to, []string{"Ben.First@example.org", "ben.new@example.org", "ben@example.org"}) {
		t.Errorf("the notice went to %v", to)
	}
}
