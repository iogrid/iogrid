//go:build integration
// +build integration

// Apple sign-in integration tests — full Postgres + JWKS roundtrip
// against a fake Apple JWKS server. Mirrors the magic-link / Google
// integration_test.go pattern so the same `go test -tags=integration`
// invocation runs both suites.

package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// newTestServiceWithApple wires the standard test service plus the
// AppleValidator pointed at a fake JWKS server.
func newTestServiceWithApple(t *testing.T) (*Service, *fakeJWKSServer, func()) {
	t.Helper()
	pool, cleanup := pgFixture(t)
	svc, _ := newTestService(t, pool)

	f := newFakeJWKSServer(t)
	cache := NewJWKSCache(f.url(), 24*time.Hour, http.DefaultClient)
	svc.Apple = NewAppleValidator(cache)
	svc.AppleSubSalt = []byte("integration-test-salt")
	return svc, f, cleanup
}

func TestApple_NewUser_CreatesUserAndBundle(t *testing.T) {
	svc, f, cleanup := newTestServiceWithApple(t)
	defer cleanup()

	claims := freshClaims("apple-sub-int-1", AppleAudience, AppleIssuer, "n-int-1", time.Now().Add(5*time.Minute))
	claims.Email = "alice.apple@example.com"
	tok := f.sign(t, "", claims)

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	res, err := svc.CompleteAppleSignIn(context.Background(), tok, "n-int-1", "Alice Apple", req)
	if err != nil {
		t.Fatalf("CompleteAppleSignIn: %v", err)
	}
	if !res.NewUser {
		t.Errorf("expected NewUser=true")
	}
	if res.Bundle == nil || res.Bundle.AccessToken == "" || res.Bundle.RefreshToken == "" {
		t.Fatalf("missing bundle tokens")
	}
	if res.Bundle.User.PrimaryEmail != "alice.apple@example.com" {
		t.Errorf("PrimaryEmail: %s", res.Bundle.User.PrimaryEmail)
	}
	if res.Bundle.User.DisplayName != "Alice Apple" {
		t.Errorf("DisplayName: %s", res.Bundle.User.DisplayName)
	}
	if !res.NonceValidated {
		t.Errorf("expected NonceValidated=true")
	}
	if res.WalletAddress != "" {
		t.Errorf("expected empty wallet on new user, got %q", res.WalletAddress)
	}
}

func TestApple_ExistingUser_ReturnsSameUser(t *testing.T) {
	svc, f, cleanup := newTestServiceWithApple(t)
	defer cleanup()

	claims := freshClaims("apple-sub-int-2", AppleAudience, AppleIssuer, "", time.Now().Add(5*time.Minute))
	claims.Email = "bob.apple@xn--bcher-kva.example"

	tok1 := f.sign(t, "", claims)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	res1, err := svc.CompleteAppleSignIn(context.Background(), tok1, "", "Bob", req)
	if err != nil {
		t.Fatalf("first sign-in: %v", err)
	}
	if !res1.NewUser {
		t.Errorf("first sign-in should be NewUser=true")
	}
	if email := res1.Bundle.User.PrimaryEmail; email != "bob.apple@bücher.example" {
		t.Errorf("the address was written down as %s", email)
	}

	// Second sign-in with a brand-new token (different jti but same sub).
	tok2 := f.sign(t, "", claims)
	res2, err := svc.CompleteAppleSignIn(context.Background(), tok2, "", "", req)
	if err != nil {
		t.Fatalf("second sign-in: %v", err)
	}
	if res2.NewUser {
		t.Errorf("second sign-in should be NewUser=false")
	}
	if res1.Bundle.User.ID != res2.Bundle.User.ID {
		t.Errorf("user id changed across sign-ins: %s → %s", res1.Bundle.User.ID, res2.Bundle.User.ID)
	}
}

func TestApple_InvalidToken_Rejects(t *testing.T) {
	svc, _, cleanup := newTestServiceWithApple(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	_, err := svc.CompleteAppleSignIn(context.Background(), "not-a-jwt", "", "", req)
	if err == nil {
		t.Fatal("expected error for garbage token")
	}
}

func TestApple_NotConfigured_ReturnsError(t *testing.T) {
	pool, cleanup := pgFixture(t)
	defer cleanup()
	svc, _ := newTestService(t, pool)
	// svc.Apple is nil — flow must reject rather than panic.
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	_, err := svc.CompleteAppleSignIn(context.Background(), "anything", "", "", req)
	if err == nil {
		t.Fatal("expected 'not configured' error")
	}
}

// TestApple_WrongAudience_Rejects ensures the bundle id check actually
// fires inside the service layer (it's also covered by the validator
// unit test but we want the e2e wiring to confirm).
func TestApple_WrongAudience_Rejects(t *testing.T) {
	svc, f, cleanup := newTestServiceWithApple(t)
	defer cleanup()

	claims := freshClaims("apple-sub-int-3", "io.someone.app", AppleIssuer, "", time.Now().Add(5*time.Minute))
	tok := f.sign(t, "", claims)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	_, err := svc.CompleteAppleSignIn(context.Background(), tok, "", "", req)
	if err == nil {
		t.Fatal("expected aud-mismatch error")
	}
}

// webApple is somebody who signs in with Apple at the website.
func webApple(subject, email string) SignIn {
	return SignIn{Kind: store.KindApple, Subject: subject, Email: email, WebID: uuid.New()}
}

// appPeople also signs in at the iPhone app, with a token of the made-up Apple.
func appPeople(t *testing.T) (people, func(subject, email string, verified any) (*AppleSignInResult, error)) {
	p := newPeople(t)
	f := newFakeJWKSServer(t)
	p.svc.Apple = NewAppleValidator(NewJWKSCache(f.url(), 24*time.Hour, http.DefaultClient))
	p.svc.AppleSubSalt = []byte("integration-test-salt")
	return p, func(subject, email string, verified any) (*AppleSignInResult, error) {
		claims := freshClaims(subject, AppleAudience, AppleIssuer, "", time.Now().Add(5*time.Minute))
		claims.Email, claims.EmailVerified = email, verified
		return p.svc.CompleteAppleSignIn(context.Background(), f.sign(t, "", claims), "", "", request())
	}
}

// One person is one user at the website and in the app, whichever comes first.
func TestApple_WebsiteAndAppAreOnePerson(t *testing.T) {
	p, app := appPeople(t)
	atApp := func(what string, want *store.User, subject, email string, verified any) {
		t.Helper()
		res, err := app(subject, email, verified)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if res.NewUser {
			t.Errorf("%s: a new user", what)
		}
		p.same(what, want, res.Bundle.User)
	}

	const relay = "kate@relay.example.org"
	kate := p.web(webApple("kate", relay))
	p.same("again at the website", kate, p.web(webApple("kate", relay)))
	atApp("the website, then the app", kate, "kate", relay, "true")
	atApp("again in the app", kate, "kate", relay, true)
	p.same("the same account with another address", kate, p.web(webApple("kate", "kate.new@example.org")))
	atApp("without any address", kate, "kate", "", nil)

	ben, err := app("ben", "ben@example.org", "true")
	if err != nil || !ben.NewUser {
		t.Fatalf("the first time in the app: %+v, %v", ben, err)
	}
	p.same("the app, then the website", ben.Bundle.User, p.web(webApple("ben", "ben@example.org")))

	sue := p.webLink("sue@example.org")
	atApp("a code at the website, then the app", sue, "sue", "sue@example.org", "true")
	atApp("again", sue, "sue", "sue@example.org", "true")

	// Who deletes the account and comes back is somebody new, also in the app.
	if err := p.svc.Store.SoftDeleteUser(context.Background(), nil, sue.ID); err != nil {
		t.Fatal(err)
	}
	back, err := app("sue", "sue@example.org", "true")
	if err != nil || !back.NewUser || back.Bundle.User.ID == sue.ID {
		t.Errorf("after the account was deleted: %+v, %v", back, err)
	}
}

// An address joins ways to sign in only when it is proven, and one account of Apple
// never gets what belongs to another one.
func TestApple_JoinsByAProvenAddressAlone(t *testing.T) {
	p, app := appPeople(t)
	ctx := context.Background()

	ann := p.webLink("ann@example.org")
	p.same("a code, then Apple", ann, p.web(webApple("ann", "ann@example.org")))
	p.same("then Google", ann, p.web(SignIn{Kind: store.KindGoogle, Subject: "ann", Email: "ann@example.org"}))
	joe := p.web(webApple("joe", "joe@example.org"))
	p.same("Apple, then a code", joe, p.webLink("joe@example.org"))
	pam := p.web(webApple("pam", "pam@example.org"))
	p.same("Apple, then Google", pam, p.web(SignIn{Kind: store.KindGoogle, Subject: "pam", Email: "pam@example.org"}))

	for _, verified := range []any{nil, false, "false"} {
		thief, err := app("thief", "ann@example.org", verified)
		if err != nil {
			t.Fatal(err)
		}
		if thief.Bundle.User.ID == ann.ID {
			t.Errorf("verified %v: in the account of whoever has the address", verified)
		}
	}
	if n := p.count(`SELECT count(*) FROM identifiers WHERE subject = 'thief' AND email IS NOT NULL`); n != 0 {
		t.Error("an address that nobody has proven was written down")
	}

	if _, _, err := p.svc.SignInUser(ctx, webApple("another", "ann@example.org")); !errors.Is(err, ErrAddressTaken) {
		t.Errorf("another account of Apple with this address: %v, want ErrAddressTaken", err)
	}
	if _, _, err := p.svc.SignInUser(ctx, SignIn{Kind: store.KindApple, Email: "ann@example.org"}); !errors.Is(err, ErrInvalidSignIn) {
		t.Errorf("Apple without an account: %v, want ErrInvalidSignIn", err)
	}
}

// An account at Google or Apple that somebody has removed brings his address, and
// still does not come back to him.
func TestRemovedAccountStaysRemoved(t *testing.T) {
	p, app := appPeople(t)
	ctx := context.Background()
	const email = "lea@example.org"
	lea := p.webLink(email)
	google := SignIn{Kind: store.KindGoogle, Subject: "lea", Email: email}
	p.same("Google", lea, p.web(google))
	res, err := app("lea", email, "true")
	if err != nil {
		t.Fatal(err)
	}
	p.same("the app", lea, res.Bundle.User)

	ways, err := p.svc.Store.ListIdentifiersForUser(ctx, nil, lea.ID)
	if err != nil || len(ways) != 3 {
		t.Fatalf("%d ways to sign in, %v; want 3", len(ways), err)
	}
	for _, way := range ways {
		if way.Kind == store.KindMagicLink {
			continue
		}
		if err := p.svc.Store.WithTx(ctx, func(tx pgx.Tx) error {
			return p.svc.Store.RemoveIdentifier(ctx, tx, way.ID, lea.ID)
		}); err != nil {
			t.Fatal(err)
		}
	}
	for what, attempt := range map[string]func() error{
		"Google":               p.atWebsite(google),
		"Apple at the website": p.atWebsite(webApple("lea", email)),
		"Apple in the app":     func() error { _, err := app("lea", email, "true"); return err },
	} {
		if err := attempt(); !errors.Is(err, ErrRemoved) {
			t.Errorf("%s: %v, want ErrRemoved", what, err)
		}
	}
	p.same("a code", lea, p.webLink(email))
	if n := p.count(`SELECT count(*) FROM identifiers WHERE user_id = $1`, lea.ID); n != 1 {
		t.Errorf("%d ways to sign in, want the code alone", n)
	}

	// The account is not locked, only this user is closed to it: with an address of its own it
	// is somebody else.
	google.Email = "lea.new@example.org"
	if u := p.web(google); u.ID == lea.ID {
		t.Error("with a new address in the account that it was removed from")
	}
}

// The way back to an identity-svc that does not know the kind apple: it finds people by their
// rows of the kinds google and magic_link alone. The runbook has the SQL.
func TestApple_WayBack(t *testing.T) {
	p, app := appPeople(t)
	book, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	sql := regexp.MustCompile(`(?s)INSERT INTO identifiers .*?ON CONFLICT DO NOTHING`).Find(book)
	if sql == nil {
		t.Fatal("docs/RUNBOOKS.md does not say how to go back")
	}
	kim := p.web(webApple("kim", "kim@example.org"))
	both := p.webLink("both@example.org")
	p.same("a code, then Apple", both, p.web(webApple("both", "both@example.org")))
	if _, err := app("unproven", "nobody@example.org", "false"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := p.db.Exec(context.Background(), string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	for email, user := range map[string]*store.User{"kim@example.org": kim, "both@example.org": both} {
		if n := p.count(`SELECT count(*) FROM identifiers WHERE kind = 'magic_link' AND verified AND email = $1 AND user_id = $2`, email, user.ID); n != 1 {
			t.Errorf("an older identity-svc finds %d users for %s, want the one", n, email)
		}
	}
	if n := p.count(`SELECT count(*) FROM identifiers WHERE kind = 'magic_link'`); n != 2 {
		t.Errorf("%d rows of the kind magic_link, want 2", n)
	}
}

func TestApple_ClosedAsksForTheInvitedAddress(t *testing.T) {
	p, app := appPeople(t)
	p.svc.InvitedOnly = true
	p.invite(ann)
	atApp := func(verified any, email string) func() error {
		return func() error { _, err := app("ann", email, verified); return err }
	}
	p.staysOutside("a stranger", p.atWebsite(webApple("stranger", "stranger@example.org")))
	p.staysOutside("a hidden address", p.atWebsite(webApple("ann", "x@relay.example.org")))
	p.staysOutside("a hidden address in the app", atApp("true", "x@relay.example.org"))
	p.staysOutside("an address that is not proven", atApp("false", ann))
	p.same("the invited address", p.web(webApple("ann", ann)), p.webLink(ann))
	p.staysOutside("a known account with an address that nobody has invited", p.atWebsite(webApple("ann", "moved@example.org")))
}

// The first sign-in with Apple at the website and in the app, at the same moment.
func TestApple_ManyFirstSignInsAtOnce(t *testing.T) {
	p, app := appPeople(t)
	const n = 8
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			if i%2 == 0 {
				var u *store.User
				if u, _, errs[i] = p.svc.SignInUser(context.Background(), webApple("eve", "eve@example.org")); errs[i] == nil {
					ids[i] = u.ID
				}
				return
			}
			var res *AppleSignInResult
			if res, errs[i] = app("eve", "eve@example.org", "true"); errs[i] == nil {
				ids[i] = res.Bundle.User.ID
			}
		})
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
}

// Reference the jwt import so the build tag still resolves correctly
// if test gets pruned.
var _ = jwt.SigningMethodRS256
