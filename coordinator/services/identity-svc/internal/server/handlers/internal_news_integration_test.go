//go:build integration

package handlers

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/mails"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice/standin"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// newBox is an outbox that is on, and the notification service that takes its mails.
func newBox(t *testing.T, pool *pgxpool.Pool) (*mails.Box, *standin.Service) {
	t.Helper()
	office := standin.New(t)
	post, err := notice.New(office.URL, office.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	box, err := mails.New(pool, mails.Setting{Site: "https://site.example", Writes: true, Post: post}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return box, office
}

// What another service tells becomes one mail, however often it tells it, and so does the
// invitation of an operator.
func TestNews(t *testing.T) {
	const token = "the-service-token"
	ctx := context.Background()
	svc, _, _ := newCallers(t)
	svc.InvitedOnly = true
	if _, _, err := svc.Invite(ctx, "ann@example.org"); err != nil {
		t.Fatal(err)
	}
	ann, _, err := svc.SignInUser(ctx, auth.SignIn{Kind: store.KindMagicLink, Email: "ann@example.org", WebID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	box, office := newBox(t, svc.Store.Pool)
	api := New(svc, svc.Store, nil)
	r := chi.NewRouter()
	r.Post(news.Path, api.InternalNews(token, nil))
	r.Post("/invite", api.InternalInvite(token, nil))
	r.Post("/forget", api.InternalForgetWishes(token, nil))
	site := httptest.NewServer(r)
	defer site.Close()
	post := func(path, bearer, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, site.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		text, _ := io.ReadAll(res.Body)
		return res.StatusCode, strings.TrimSpace(string(text))
	}
	sent := func(what string, want ...string) {
		t.Helper()
		for {
			if some, err := box.One(ctx); err != nil {
				t.Fatal(err)
			} else if !some {
				break
			}
		}
		var got []string
		for _, m := range office.Mails() {
			got = append(got, m.To+": "+m.Subject)
		}
		if strings.Join(got, "; ") != strings.Join(want, "; ") {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}

	// A service that knows nothing of the switch asks once a minute, and nothing is kept.
	looks := 0
	computer := uuid.NewString()
	teller := func() *news.Teller {
		return news.New(site.URL, token, slog.New(slog.DiscardHandler), func(context.Context) ([]news.Event, error) {
			looks++
			return []news.Event{{Kind: news.Ready, Name: computer, About: computer, User: ann.ID, At: time.Now()}}, nil
		})
	}
	tell := teller()
	for range 2 {
		if err := tell.Round(ctx); err != nil {
			t.Error(err)
		}
	}
	sent("switched off")
	api.Mails, svc.TellInvited = box, box.Invited
	for range 2 {
		if err := tell.Round(ctx); err != nil {
			t.Error(err)
		}
	}
	if err := teller().Round(ctx); err != nil { // after a restart
		t.Error(err)
	}
	sent("told by two, and again and again", "ann@example.org: Your computer is ready")
	if looks != 5 {
		t.Errorf("it looked %d times", looks)
	}

	for name, c := range map[string]struct {
		token, body string
		want        int
	}{
		"no token":   {"", "{}", 401},
		"no JSON":    {token, "", 400},
		"no event":   {token, "{}", 400},
		"an own one": {token, `{"kind":"invited","event":"x","about":"x","user":"` + ann.ID.String() + `","at":"` + time.Now().Format(time.RFC3339) + `","facts":{}}`, 400},
	} {
		if code, text := post(news.Path, c.token, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", name, code, text, c.want)
		}
	}

	if code, text := post("/invite", token, `{"mail":"eve@example.org"}`); code != 200 || text != `{"mailed":true}` {
		t.Errorf("an invitation: %d %s", code, text)
	}
	if code, text := post("/invite", token, `{"mail":"eve@example.org"}`); code != 204 {
		t.Errorf("the same once more: %d %s", code, text)
	}
	if code, _ := post("/invite", token, `{"mail":"ann@example.org"}`); code != 204 {
		t.Errorf("who was invited before: %d", code)
	}
	sent("one for who is new", "ann@example.org: Your computer is ready", "eve@example.org: You are invited")

	// Whoever wants to be forgotten hears nothing any more.
	for _, what := range []string{"vpn", "gpu"} {
		if err := svc.Wish(ctx, "eve@example.org", what, "", "203.0.113.7"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := box.Open(ctx, "vpn", "/vpn", false); n != 1 || err != nil {
		t.Errorf("it opens for %d, %v", n, err)
	}
	if code, _ := post("/forget", token, `{"mail":"eve@example.org"}`); code != 204 {
		t.Errorf("forget: %d", code)
	}
	if n, err := box.Open(ctx, "gpu", "/", true); n != 0 || err != nil {
		t.Errorf("it opens for %d, %v", n, err)
	}
	sent("forgotten", "ann@example.org: Your computer is ready", "eve@example.org: You are invited")
}
