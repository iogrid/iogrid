//go:build integration

package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// What the routes answer while the installation is closed.
func TestClosed_TheAnswers(t *testing.T) {
	const token = "the-service-token"
	svc, _, sender := newCallers(t)
	api := New(svc, svc.Store, nil)
	r := chi.NewRouter()
	api.Mount(r)
	r.Post("/invited", api.InternalInvited(token, nil))
	r.Post("/sign-in", api.InternalSignIn(token, nil))
	r.Post("/mail", api.InternalSignInMail(token, nil))
	r.Post("/leaves", api.InternalSignInMailLeaves(token, nil))
	ask := func(path, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	person := func(email string) string {
		return fmt.Sprintf(`{"kind":"magic_link","email_verified":true,"email":%q}`, email)
	}
	step := func(what, path, email string, want int) {
		t.Helper()
		if got, body := ask(path, person(email)); got != want {
			t.Errorf("%s: %d %s, want %d", what, got, body, want)
		}
	}
	const ann, stranger = "ann@example.org", "stranger@example.org"
	if _, _, err := svc.Invite(context.Background(), ann); err != nil {
		t.Fatal(err)
	}

	// The list is the same, whether this service is closed or open.
	for _, closed := range []bool{false, true} {
		svc.InvitedOnly = closed
		step("the list", "/invited", ann, 204)
		step("not on the list", "/invited", stranger, 403)
		step("a capital is another address", "/invited", "Ann@example.org", 403)
		step("no address", "/invited", "", 403)
	}
	if got, _ := ask("/invited", ""); got != 400 {
		t.Errorf("no question: %d, want 400", got)
	}

	step("the website signs her in", "/sign-in", ann, 200)
	step("the website signs a stranger in", "/sign-in", stranger, 403)
	for _, email := range []string{ann, stranger} {
		step("before a link", "/mail", email, 202)
	}
	step("her mail", "/leaves", ann, 204)
	step("no mail for a stranger", "/leaves", stranger, 429)

	// At the API both hear the same words.
	sender.Inbox = nil
	mine, first := ask("/v1/auth/magic-link/request", person(ann))
	theirs, second := ask("/v1/auth/magic-link/request", person(stranger))
	if mine != 200 || theirs != 200 || first != second {
		t.Errorf("the API says %d %s and %d %s", mine, first, theirs, second)
	}
	svc.Wait()
	if len(sender.Inbox) != 1 || sender.Inbox[0].To != ann {
		t.Errorf("%d mails: %+v", len(sender.Inbox), sender.Inbox)
	}

	// Without the list nobody can say, and that is no "no".
	if _, err := svc.Store.Pool.Exec(context.Background(), `ALTER TABLE invited_addresses RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	step("without the list", "/invited", ann, 500)
	step("nor does anybody sign in", "/sign-in", ann, 500)
}

// A session of the API ends when the person is taken off the list.
func TestClosed_TheSessionOfTheAPI(t *testing.T) {
	svc, _, _ := newCallers(t)
	r := chi.NewRouter()
	New(svc, svc.Store, nil).Mount(r)
	user, _, err := svc.SignInUser(context.Background(), auth.SignIn{Kind: store.KindMagicLink, Email: "ann@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	svc.InvitedOnly = true
	const hash = "2bb80d537b1da3e38bd30361aa855686bde0eacd7162fef6a25fe97bf527a25b" // of "secret"
	if err := svc.Store.CreateSession(context.Background(), nil, &store.Session{UserID: user.ID, RefreshTokenHash: hash, ExpiresAt: user.CreatedAt.AddDate(0, 0, 30), Address: "ann@example.org"}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/auth/refresh", strings.NewReader(`{"refresh_token":"secret"}`)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("%d %s, want 401", w.Code, w.Body)
	}
}
