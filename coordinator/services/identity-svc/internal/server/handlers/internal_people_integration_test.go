//go:build integration

package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// An operator finds who is behind an address, by exactly this one, and no log has it.
func TestFindPerson(t *testing.T) {
	const token = "the-service-token"
	svc, _, _ := newCallers(t)
	var log bytes.Buffer
	svc.Logger = slog.New(slog.NewTextHandler(&log, nil))
	st, ctx := svc.Store, t.Context()
	r := chi.NewRouter()
	r.Post("/internal/v1/people/find", New(svc, st, nil).InternalFindPerson(token, nil))
	ask := func(mail, token string) (int, string) {
		req := httptest.NewRequest("POST", "/internal/v1/people/find", strings.NewReader(fmt.Sprintf(`{"mail":%q,"by":"an operator"}`, mail)))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	// found answers "<user> <workspace> <invited>", each "-" when it is not there.
	found := func(mail string) string {
		t.Helper()
		code, body := ask(mail, token)
		var p store.Person
		if err := json.Unmarshal([]byte(body), &p); code != 200 || err != nil {
			t.Fatalf("%s: %d %s, %v", mail, code, body, err)
		}
		if known := p.User != nil || p.Invited; known != (p.Since != nil) || known != (body != "{}") {
			t.Errorf("%s: %s", mail, body)
		}
		say := func(id *uuid.UUID) string {
			if id == nil {
				return "-"
			}
			return id.String()
		}
		return fmt.Sprint(say(p.User), " ", say(p.Workspace), " ", p.Invited)
	}
	signIn := func(mail string) uuid.UUID {
		t.Helper()
		user, _, err := svc.SignInUser(ctx, auth.SignIn{Kind: store.KindMagicLink, Email: mail})
		if err != nil {
			t.Fatal(err)
		}
		return user.ID
	}
	is := func(when, mail, want string) {
		t.Helper()
		if got := found(mail); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	const nobody = "- - false"

	is("nobody knows it", "ann@example.org", nobody)
	if _, _, err := svc.Invite(ctx, "ann@example.org"); err != nil {
		t.Fatal(err)
	}
	is("invited, and not here yet", "Ann@Example.org", "- - true")

	ann := signIn("ann@example.org")
	hers := &store.Workspace{OwnerUserID: ann, Name: "hers"}
	if err := st.CreateWorkspace(ctx, nil, hers); err != nil {
		t.Fatal(err)
	}
	first, err := st.FirstOwnWorkspace(ctx, nil, ann)
	if err != nil || first == uuid.Nil {
		t.Fatal(first, err)
	}
	want := fmt.Sprint(ann, " ", first, " true")
	is("she is here", "ann@example.org", want)
	is("in big letters, with a space", " ANN@example.ORG ", want)
	if _, _, err := svc.Uninvite(ctx, "ann@example.org"); err != nil {
		t.Fatal(err)
	}
	is("taken off the list", "ann@example.org", strings.Replace(want, "true", "false", 1))

	for _, part := range []string{"an@example.org", strings.TrimSuffix("ann@example.org", "g"), "nn@example.org", "ann+x@example.org", "ann%@example.org", "___@example.org"} {
		is("no part of an address: "+part, part, nobody)
	}
	for _, no := range []string{"", "ann", "@example.org", "ann@example.org,bob@example.org", "%"} {
		if code, body := ask(no, token); code != 400 {
			t.Errorf("%q is not one address: %d %s", no, code, body)
		}
	}

	// Whoever writes an address into his profile has not proven it.
	bob := signIn("bob@example.org")
	if _, err := st.UpdateUserProfile(ctx, nil, bob, "Bob", "eve@example.org", ""); err != nil {
		t.Fatal(err)
	}
	is("not proven", "eve@example.org", nobody)
	if got := found("bob@example.org"); !strings.HasPrefix(got, bob.String()+" ") {
		t.Errorf("his own: %s", got)
	}
	if _, err := st.Pool.Exec(ctx, `UPDATE users SET deleted_at = now() WHERE id = $1`, bob); err != nil {
		t.Fatal(err)
	}
	is("a deleted account", "bob@example.org", nobody)

	if code, body := ask("ann@example.org", "another"); code != 401 || strings.Contains(body, ann.String()) {
		t.Errorf("without the token of the services: %d %s", code, body)
	}
	if text := log.String(); strings.Contains(strings.ToLower(text), "example.") || !strings.Contains(text, `by="an operator" found=true`) {
		t.Errorf("the log: %s", text)
	}
}
