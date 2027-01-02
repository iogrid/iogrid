//go:build integration

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// Whoever asks learns whether two people have one mailbox, and no address.
func TestTheMailboxOfAPerson(t *testing.T) {
	const token = "the-service-token"
	svc, _, _ := newCallers(t)
	st, ctx := svc.Store, t.Context()
	r := chi.NewRouter()
	r.Get("/internal/v1/users/{id}/mailbox", New(svc, st, nil).InternalMailbox(token, nil))
	ask := func(user, token string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/internal/v1/users/"+user+"/mailbox", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	person := func(profile string, ways ...store.Identifier) string {
		t.Helper()
		u := &store.User{PrimaryEmail: profile}
		if err := st.CreateUser(ctx, nil, u); err != nil {
			t.Fatal(err)
		}
		for _, way := range ways {
			way.UserID, way.Subject = u.ID, uuid.NewString()
			if err := st.CreateIdentifier(ctx, nil, &way); err != nil {
				t.Fatal(err)
			}
		}
		code, body := ask(u.ID.String(), token)
		var is struct{ Mailbox *string }
		if err := json.Unmarshal([]byte(body), &is); err != nil || code != 200 || is.Mailbox == nil {
			t.Fatalf("%s: %d %s", profile, code, body)
		}
		if strings.Contains(strings.ToLower(body), "kate") || strings.Contains(body, "example") {
			t.Errorf("%s: the answer names the address: %s", profile, body)
		}
		return *is.Mailbox
	}
	by := func(address string) store.Identifier {
		return store.Identifier{Kind: store.KindMagicLink, Email: address, Verified: true}
	}
	kate := person("kate@example.org", by("kate@example.org"))
	if kate == "" {
		t.Error("somebody with an address has no mailbox")
	}
	// The profile says what its owner likes, and a second address comes after the first.
	if other := person("new@example.net", by("kate+2@example.org"), by("new@example.net")); other != kate {
		t.Error("another spelling is another mailbox")
	}
	if other := person("kat@example.org", by("kat@example.org")); other == kate || other == "" {
		t.Error("another address is the same mailbox, or none")
	}
	if none := person("kate@example.com", store.Identifier{Kind: store.KindSolana, Verified: true},
		store.Identifier{Kind: store.KindGoogle, Email: "kate@example.com"}); none != "" {
		t.Error("somebody who has proven no address has a mailbox")
	}

	if code, body := ask("kate", token); code != 400 {
		t.Errorf("no user id: %d %s", code, body)
	}
	if code, body := ask(uuid.NewString(), "another"); code != 401 || strings.Contains(body, "mailbox") {
		t.Errorf("without the token of the services: %d %s", code, body)
	}
}
