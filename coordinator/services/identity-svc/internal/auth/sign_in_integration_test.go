//go:build integration

package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/oauth/google"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// people signs persons in at the website and at the API.
type people struct {
	*testing.T
	svc    *Service
	sender *mail.MemorySender
	db     *pgxpool.Pool
}

// delete marks somebody as deleted, as it is while the account goes.
func (p people) delete(user uuid.UUID) error {
	_, err := p.db.Exec(p.Context(), `UPDATE users SET deleted_at = now() WHERE id = $1`, user)
	return err
}

func newPeople(t *testing.T) people {
	pool, cleanup := pgFixture(t)
	t.Cleanup(cleanup)
	svc, sender := newTestService(t, pool)
	return people{t, svc, sender, pool}
}

func (p people) web(in SignIn) *store.User {
	p.Helper()
	u, _, err := p.svc.SignInUser(context.Background(), in)
	if err != nil {
		p.Fatalf("sign-in of %+v at the website: %v", in, err)
	}
	return u
}

func (p people) webLink(email string) *store.User {
	p.Helper()
	return p.web(SignIn{Kind: store.KindMagicLink, Email: email, WebID: uuid.New()})
}

func (p people) apiLink(email string) *store.User {
	p.Helper()
	p.svc.Wait() // the notice of an earlier join
	p.sender.Inbox = nil
	if _, err := p.svc.RequestMagicLink(context.Background(), email, "", "", store.IntentSignIn); err != nil {
		p.Fatal(err)
	}
	p.svc.Wait()
	b, err := p.svc.CompleteMagicLink(context.Background(), extractTokenFromLink(p.T, p.sender.Inbox[0].TextBody), httptest.NewRequest(http.MethodPost, "/", nil))
	if err != nil {
		p.Fatalf("sign-in of %s at the API: %v", email, err)
	}
	return b.User
}

func (p people) apiGoogle(subject, email string) *store.User {
	p.Helper()
	b, err := p.svc.signInWithGoogle(context.Background(), &google.Identity{Subject: subject, Email: email, EmailVerified: true}, httptest.NewRequest(http.MethodPost, "/", nil))
	if err != nil {
		p.Fatalf("Google sign-in of %s at the API: %v", email, err)
	}
	return b.User
}

func (p people) count(sql string, args ...any) (n int) {
	p.Helper()
	if err := p.db.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		p.Fatal(err)
	}
	return n
}

func (p people) same(what string, want, got *store.User) {
	p.Helper()
	if want.ID != got.ID {
		p.Errorf("%s: user %s, want %s", what, got.ID, want.ID)
	}
}

// One address is one user, wherever and however the person signs in.
func TestOnePersonIsOneUser(t *testing.T) {
	p := newPeople(t)
	first := p.webLink("ann.example@example.org")
	p.same("again at the website", first, p.webLink("ann.example@example.org"))
	p.same("at the API", first, p.apiLink("ANN.example@example.org"))
	p.same("Google at the website", first, p.web(SignIn{Kind: store.KindGoogle, Subject: "ann", Email: "ann.example@example.org"}))
	p.same("Google at the API", first, p.apiGoogle("ann", "ann.example@example.org"))
	p.same("Google after a new address there", first, p.apiGoogle("ann", "ann.new@example.org"))
	if n := p.count(`SELECT count(*) FROM workspaces WHERE owner_user_id = $1`, first.ID); n != 1 {
		t.Errorf("%d workspaces, want the personal one", n)
	}
	if n := p.count(`SELECT count(*) FROM merge_audit WHERE primary_user_id = $1`, first.ID); n != 1 {
		t.Errorf("%d rows in merge_audit, want 1 for Google", n)
	}

	// The other way round: Google first, then a link.
	ben := p.apiGoogle("ben", "ben@example.org")
	p.same("a link after Google", ben, p.webLink("ben@example.org"))
	if ben.ID == first.ID {
		t.Error("two persons are one user")
	}
}

// The website's own id of a person becomes the user's id when it is free, so
// that machines and payouts registered under it stay theirs.
func TestWebIDIsKept(t *testing.T) {
	p := newPeople(t)
	id := uuid.New()
	if u := p.web(SignIn{Kind: store.KindMagicLink, Email: "a@example.org", WebID: id}); u.ID != id {
		t.Errorf("user %s, want the website's id %s", u.ID, id)
	}

	// Somebody wrote this user into the database and gave it no address.
	bare := &store.User{ID: uuid.New(), PrimaryEmail: "b@example.org"}
	if err := p.svc.Store.CreateUser(context.Background(), nil, bare); err != nil {
		t.Fatal(err)
	}
	p.same("a user without an address", bare, p.web(SignIn{Kind: store.KindMagicLink, Email: "b@example.org", WebID: bare.ID}))

	// In both with different ids: the user of identity-svc is the one.
	known := p.apiLink("c@example.org")
	p.same("a user with another id at the website", known, p.webLink("c@example.org"))
}

// An address leads to a user only while a provider has proven it for that user.
func TestNobodyTakesOverAnAccount(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	victim := p.webLink("victim@example.org")

	// Written by its owner, proven by nobody.
	attacker := p.webLink("attacker@example.org")
	if _, err := p.svc.Store.UpdateUserProfile(ctx, nil, attacker.ID, "", "later@example.org", ""); err != nil {
		t.Fatal(err)
	}
	if u := p.webLink("later@example.org"); u.ID == attacker.ID {
		t.Error("a new person got the account of somebody who only wrote down the address")
	}

	// The victim gives the address up; whoever has it next is somebody else,
	// also when the website still has the victim's id for it.
	p.web(SignIn{Kind: store.KindGoogle, Subject: "victim", Email: "victim@example.org"})
	if _, err := p.db.Exec(ctx, `UPDATE identifiers SET email = 'new@example.org' WHERE user_id = $1 AND kind = 'google'`, victim.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.db.Exec(ctx, `DELETE FROM identifiers WHERE user_id = $1 AND kind = 'magic_link'`, victim.ID); err != nil {
		t.Fatal(err)
	}
	if u := p.web(SignIn{Kind: store.KindMagicLink, Email: "victim@example.org", WebID: victim.ID}); u.ID == victim.ID {
		t.Error("the next owner of an address got the account of the last one")
	}

	// The same with nothing left but a wallet.
	saver := p.webLink("saver@example.org")
	if _, err := p.db.Exec(ctx, `UPDATE identifiers SET kind = 'solana', subject = 'wallet', email = NULL WHERE user_id = $1`, saver.ID); err != nil {
		t.Fatal(err)
	}
	if u := p.web(SignIn{Kind: store.KindMagicLink, Email: "saver@example.org", WebID: saver.ID}); u.ID == saver.ID {
		t.Error("the next owner of an address got the account and the wallet of the last one")
	}

	// Google gives an address of a closed account to a new one.
	p.apiGoogle("first", "reused@example.org")
	_, _, err := p.svc.SignInUser(ctx, SignIn{Kind: store.KindGoogle, Subject: "second", Email: "reused@example.org"})
	if !errors.Is(err, ErrAddressTaken) {
		t.Errorf("another Google account with a known address: %v, want ErrAddressTaken", err)
	}

	for _, in := range []SignIn{
		{Kind: store.KindMagicLink},
		{Kind: store.KindMagicLink, Email: "no address"},
		{Kind: store.KindGoogle, Email: "a@example.org"},
		{Kind: store.KindSolana, Email: "a@example.org", Subject: "x"},
		// The website mailed the link to exactly this address, which is another
		// one than victim@example.org. Go cuts U+0085 off, JavaScript does not.
		{Kind: store.KindMagicLink, Email: "\u0085victim@example.org"},
		{Kind: store.KindMagicLink, Email: "victim@example.org "},
		{Kind: store.KindMagicLink, Email: "Victim@example.org"},
	} {
		if _, _, err := p.svc.SignInUser(ctx, in); !errors.Is(err, ErrInvalidSignIn) {
			t.Errorf("%+v: %v, want ErrInvalidSignIn", in, err)
		}
	}
}

// The name of the personal workspace is made of the person's name, and has at
// most 100 characters.
func TestLongNames(t *testing.T) {
	p := newPeople(t)
	for i, name := range []string{strings.Repeat("я", 120), "n" + strings.Repeat("я", 120), strings.Repeat("n", 120), strings.Repeat("n", 90)} {
		subject := fmt.Sprintf("long-%d", i)
		u := p.web(SignIn{Kind: store.KindGoogle, Subject: subject, Email: subject + "@example.org", Name: name})
		if n := p.count(`SELECT count(*) FROM workspaces WHERE owner_user_id = $1 AND length(name) = 100`, u.ID); n != 1 {
			t.Errorf("%s: %d workspaces with a name of 100 characters, want 1", name, n)
		}
	}
}

// Who deletes the account and comes back is a new person without the old things.
func TestDeletedAccountStaysDeleted(t *testing.T) {
	p := newPeople(t)
	gone := p.webLink("gone@example.org")
	if err := p.delete(gone.ID); err != nil {
		t.Fatal(err)
	}
	back := p.web(SignIn{Kind: store.KindMagicLink, Email: "gone@example.org", WebID: gone.ID})
	if back.ID == gone.ID {
		t.Fatal("the deleted user was signed in")
	}
	p.same("at the API", back, p.apiLink("gone@example.org"))
}

func TestInvitesOfANewUser(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	owner := p.webLink("owner@example.org")
	var workspace uuid.UUID
	if err := p.db.QueryRow(ctx, `SELECT id FROM workspaces WHERE owner_user_id = $1`, owner.ID).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	// This user is in the workspace already, and was invited by address too.
	bare := &store.User{PrimaryEmail: "guest@example.org"}
	if err := p.svc.Store.CreateUser(ctx, nil, bare); err != nil {
		t.Fatal(err)
	}
	if err := p.svc.Store.AddMember(ctx, nil, &store.WorkspaceMember{WorkspaceID: workspace, UserID: bare.ID, Role: store.RoleReadOnly}); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"guest@example.org", "new@example.org"} {
		if err := p.svc.Store.CreateInvite(ctx, nil, &store.WorkspaceInvite{WorkspaceID: workspace, InviteeEmail: email, Role: store.RoleAdmin, InvitedBy: owner.ID}); err != nil {
			t.Fatal(err)
		}
	}
	p.web(SignIn{Kind: store.KindMagicLink, Email: "guest@example.org", WebID: bare.ID})
	p.webLink("new@example.org")
	if n := p.count(`SELECT count(*) FROM workspace_members WHERE workspace_id = $1`, workspace); n != 3 {
		t.Errorf("%d members, want the owner and both guests", n)
	}
}

// The same person signs in for the first time in many places at once.
func TestManyFirstSignInsAtOnce(t *testing.T) {
	p := newPeople(t)
	const n = 12
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			in := SignIn{Kind: store.KindMagicLink, Email: "eve@example.org", WebID: uuid.New()}
			if i%2 == 1 {
				in = SignIn{Kind: store.KindGoogle, Email: "eve@example.org", Subject: "eve"}
			}
			<-start
			u, _, err := p.svc.SignInUser(context.Background(), in)
			if errs[i] = err; err == nil {
				ids[i] = u.ID
			}
		}()
	}
	close(start)
	wg.Wait()
	for i := range n {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Errorf("sign-in %d: user %s, error %v; the first got %s", i, ids[i], errs[i], ids[0])
		}
	}
	if got := p.count(`SELECT count(*) FROM users`); got != 1 {
		t.Errorf("%d users, want 1", got)
	}
	if got := p.count(`SELECT count(*) FROM workspaces`); got != 1 {
		t.Errorf("%d workspaces, want 1", got)
	}
}

// Whoever has proven an address signs in with it, however it is written. We send
// mails only to what Address reads.
func TestAnOddAddressSignsInAndGetsNoMail(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	for _, email := range []string{"kate.@example.org", "ann..b@example.org", "kate@xn--a.example"} {
		first := p.webLink(email)
		if again := p.webLink(email); again.ID != first.ID {
			t.Errorf("%s: another user by link", email)
		}
		google := SignIn{Kind: store.KindGoogle, Subject: email, Email: email}
		if again := p.web(google); again.ID != first.ID {
			t.Errorf("%s: another user by Google", email)
		}
		if again := p.web(google); again.ID != first.ID {
			t.Errorf("%s: another user by Google the second time", email)
		}
		if _, err := p.svc.RequestMagicLink(ctx, email, "", "203.0.113.7", store.IntentSignIn); !errors.Is(err, mail.ErrNotOneAddress) {
			t.Errorf("%s asks for a link: %v", email, err)
		}
		if err := p.svc.RequestStepUp(ctx, first.ID, "203.0.113.7"); !errors.Is(err, mail.ErrNotOneAddress) {
			t.Errorf("%s asks for a step-up: %v", email, err)
		}
	}
	p.svc.Wait()
	if n := p.count(`SELECT count(*) FROM magic_link_tokens`); n != 0 || len(p.sender.Inbox) != 0 {
		t.Errorf("%d links and %d mails, want none", n, len(p.sender.Inbox))
	}
}

// A domain with letters outside ASCII comes in two forms, and both are one person
// at every door: Chromium sends xn-- for what somebody types, Firefox the letters.
func TestTwoFormsOfADomainAreOnePerson(t *testing.T) {
	const letters, ascii = "@bücher.example", "@xn--bcher-kva.example"
	for _, form := range [][2]string{{ascii, letters}, {letters, ascii}} {
		p := newPeople(t)
		ctx := context.Background()
		first, second := form[0], form[1]
		boss := p.webLink("boss@example.org")
		lab := &store.Workspace{Name: "Lab", OwnerUserID: boss.ID}
		if err := p.svc.Store.WithTx(ctx, func(tx pgx.Tx) error { return p.svc.Store.CreateWorkspace(ctx, tx, lab) }); err != nil {
			t.Fatal(err)
		}
		if err := p.svc.Store.CreateInvite(ctx, nil, &store.WorkspaceInvite{WorkspaceID: lab.ID, InviteeEmail: "kate" + second, Role: store.RoleReadOnly, InvitedBy: boss.ID}); err != nil {
			t.Fatal(err)
		}

		kate := p.webLink("kate" + first)
		p.same("the website, the other form", kate, p.webLink("kate"+second))
		p.same("the API, the first form", kate, p.apiLink("kate"+first))
		if to := p.sender.LastTo(); to != "kate"+letters {
			t.Errorf("the mail for %s went to %s", first, to)
		}
		p.same("the API, the other form", kate, p.apiLink("kate"+second))
		p.same("Google, the other form", kate, p.web(SignIn{Kind: store.KindGoogle, Subject: "kate", Email: "kate" + second}))
		if _, _, err := p.svc.SignInUser(ctx, SignIn{Kind: store.KindGoogle, Subject: "another", Email: "kate" + first}); !errors.Is(err, ErrAddressTaken) {
			t.Errorf("another Google account with this address: %v", err)
		}
		p.same("Google knows it as a second address", kate, p.web(SignIn{Kind: store.KindGoogle, Subject: "kate", Email: "k@example.org", OtherEmails: []string{"kate" + first}}))
		if n := p.count(`SELECT count(*) FROM identifiers WHERE email = 'kate@bücher.example'`); n != 2 || kate.PrimaryEmail != "kate"+letters {
			t.Errorf("%d identifiers with the letters, want 2; primary address %s", n, kate.PrimaryEmail)
		}
		if n := p.count(`SELECT count(*) FROM identifiers WHERE email LIKE '%xn--%'`); n != 0 {
			t.Errorf("%d identifiers as xn--", n)
		}
		if n := p.count(`SELECT count(*) FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, lab.ID, kate.ID); n != 1 {
			t.Error("the invitation in the other form was not found")
		}
	}
}

// Rows of an earlier time have an address as it came. Whoever was a person then is
// the same one now, also when somebody became two.
func TestTwoFormsOfADomain_UsersOfAnEarlierTime(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	before := func(email, usedAgo string) *store.User {
		t.Helper()
		u := &store.User{PrimaryEmail: email}
		if err := p.svc.Store.CreateUser(ctx, nil, u); err != nil {
			t.Fatal(err)
		}
		if _, err := p.db.Exec(ctx, `INSERT INTO identifiers (user_id, kind, email, verified, last_used_at) VALUES ($1, 'magic_link', $2, true, now() - $3::interval)`, u.ID, email, usedAgo); err != nil {
			t.Fatal(err)
		}
		return u
	}
	one := before("one@xn--bcher-kva.example", "1 day")
	p.same("a user with xn--, by the letters", one, p.webLink("one@bücher.example"))
	p.same("a user with xn--, by xn--", one, p.webLink("one@xn--bcher-kva.example"))
	for _, email := range []string{"one@xn--bcher-kva.example", "one@bücher.example"} {
		if has, err := p.svc.Store.HasAccount(ctx, nil, email); !has || err != nil {
			t.Errorf("%s has an account: %v, %v", email, has, err)
		}
	}
	p.same("a user with xn--, by Google", one, p.web(SignIn{Kind: store.KindGoogle, Subject: "one", Email: "one@bücher.example"}))
	if err := p.svc.RequestStepUp(ctx, one.ID, "203.0.113.7"); err != nil {
		t.Error(err)
	}
	p.svc.Wait()
	if to := p.sender.LastTo(); to != "one@bücher.example" {
		t.Errorf("the step-up went to %q", to)
	}

	for name, used := range map[string][2]string{"two": {"9 days", "1 day"}, "three": {"1 day", "9 days"}} {
		ascii, letters := before(name+"@xn--bcher-kva.example", used[0]), before(name+"@bücher.example", used[1])
		want := letters
		if name == "three" {
			want = ascii
		}
		for range 2 {
			p.same(name+" by xn--", want, p.webLink(name+"@xn--bcher-kva.example"))
			p.same(name+" by the letters", want, p.webLink(name+"@bücher.example"))
			p.same(name+" at the API", want, p.apiLink(name+"@bücher.example"))
			p.same(name+" by Google", want, p.web(SignIn{Kind: store.KindGoogle, Subject: name, Email: name + "@bücher.example"}))
		}
	}

	four := before("four@bücher.example", "1 day")
	p.same("by a second address with xn--", four, p.web(SignIn{Kind: store.KindGoogle, Subject: "four", Email: "four@example.org", OtherEmails: []string{"four@xn--bcher-kva.example"}}))
	if n := p.count(`SELECT count(*) FROM merge_audit WHERE primary_user_id = $1 AND matched_email = 'four@bücher.example'`, four.ID); n != 1 {
		t.Error("the join was not written down with the letters")
	}
}
