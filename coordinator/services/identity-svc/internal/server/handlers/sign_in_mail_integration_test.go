//go:build integration

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// callers keeps how the callers were counted.
type callers struct {
	*ratelimit.MemoryLimiter
	mu   sync.Mutex
	seen map[string]int
}

func (l *callers) Allow(ctx context.Context, window time.Duration, limits ...ratelimit.Limit) (string, error) {
	l.mu.Lock()
	for _, limit := range limits {
		if !strings.Contains(limit.Key, ":email:") {
			l.seen[limit.Key]++
		}
	}
	l.mu.Unlock()
	return l.MemoryLimiter.Allow(ctx, window, limits...)
}

func newCallers(t *testing.T) (*auth.Service, *callers, *mail.MemorySender) {
	pool, cleanup := pgFixture(t)
	t.Cleanup(cleanup)
	l, sender := &callers{MemoryLimiter: ratelimit.NewMemory(), seen: map[string]int{}}, &mail.MemorySender{}
	return auth.New(auth.Options{Store: store.New(pool), Limiter: l, Mail: sender, MagicLinkPerIPPerHour: 2, MagicLinkUnknownIPPerHour: 3}), l, sender
}

// The caller is the address that the entry in front has added, wherever a mail is
// asked for. One who writes another address before it is counted as himself, and
// when the entry adds none, nobody gets a count of their own by inventing one.
func TestSignInMail_NoCallerCanBeInvented(t *testing.T) {
	const token = "the-service-token"
	for _, c := range []struct {
		name    string
		headers []http.Header
		want    string
	}{
		{"an address before one's own", []http.Header{
			{"X-Forwarded-For": {"198.51.100.1, 203.0.113.7"}, "X-Real-Ip": {"198.51.100.1"}},
			{"X-Forwarded-For": {"198.51.100.2, 203.0.113.7"}, "X-Real-Ip": {"198.51.100.2"}},
			{"X-Forwarded-For": {"203.0.113.7"}},
		}, "ip:203.0.113.7"},
		{"the entry adds none", []http.Header{
			{},
			{"X-Forwarded-For": {"10.42.0.1"}},
			{"X-Forwarded-For": {"198.51.100.1, 10.42.0.1"}},
			{"X-Forwarded-For": {"198.51.100.2", "fd00::1"}},
			{"X-Real-Ip": {"198.51.100.3"}, "Forwarded": {"for=198.51.100.4"}},
		}, "unknown-ip"},
	} {
		svc, l, _ := newCallers(t)
		api := New(svc, nil, nil)
		r := chi.NewRouter()
		api.Mount(r)
		r.Post("/website", api.InternalSignInMail(token, nil))
		for path, door := range map[string]string{"/v1/auth/magic-link/request": "api", "/website": "website"} {
			clear(l.seen)
			for i, header := range c.headers {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"email":"user%d@example.com"}`, i)))
				req.RemoteAddr = "10.42.0.9:4711"
				req.Header = maps.Clone(header)
				req.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				if w.Code >= 400 && w.Code != http.StatusTooManyRequests {
					t.Errorf("%s: %s: %d %s", c.name, path, w.Code, w.Body)
				}
			}
			svc.Wait()
			if want := map[string]int{"ml:" + door + ":" + c.want: len(c.headers)}; !maps.Equal(l.seen, want) {
				t.Errorf("%s: %s: callers counted: %v, want %v", c.name, path, l.seen, want)
			}
		}
	}
}

// The website asks before the link, after the answer, and says when a mail failed.
func TestSignInMail_TheWebsiteAsks(t *testing.T) {
	const token = "the-service-token"
	svc, _, _ := newCallers(t)
	api := New(svc, nil, nil)
	if _, _, err := svc.SignInUser(context.Background(), auth.SignIn{Kind: store.KindMagicLink, Email: "kate@example.org"}); err != nil {
		t.Fatal(err)
	}
	ask := func(route func(string, *workload.Receiver) http.HandlerFunc, email string, more ...string) int {
		t.Helper()
		body := fmt.Sprintf(`{"email":%q%s}`, email, strings.Join(more, ""))
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		w := httptest.NewRecorder()
		route(token, nil)(w, req)
		if w.Code == http.StatusNoContent && w.Body.Len() > 0 {
			t.Errorf("204 with a body: %s", w.Body)
		}
		return w.Code
	}
	step := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %d, want %d", what, got, want)
		}
	}
	const kate, console, counted = "kate@example.org", `,"console":true`, `,"counted":true`
	for i := range 4 { // two for the caller
		address, want := fmt.Sprintf("stranger%d@example.org", i), 204
		if i > 1 {
			want = 202
		}
		step("before a link", ask(api.InternalSignInMail, address), want)
	}
	step("no account, after the answer", ask(api.InternalSignInMailLeaves, "stranger2@example.org"), 429)
	for i := range 4 {
		want := 204
		if i == 3 {
			want = 429
		}
		step("an account, before a link", ask(api.InternalSignInMail, kate), 202)
		step("an account, after the answer", ask(api.InternalSignInMailLeaves, kate), want)
		step("the console, before a link", ask(api.InternalSignInMail, kate, console), 202)
		step("the console, after the answer", ask(api.InternalSignInMailLeaves, kate, console), want)
	}
	step("a mail failed", ask(api.InternalSignInMailFailed, kate), 204)
	step("an account, again", ask(api.InternalSignInMailLeaves, kate), 204)
	step("an account, and no more", ask(api.InternalSignInMailLeaves, kate), 429)
	step("that is not for the console", ask(api.InternalSignInMailLeaves, kate, console), 429)
	step("a mail of the console failed", ask(api.InternalSignInMailFailed, kate, console), 204)
	step("that is not for the website", ask(api.InternalSignInMailLeaves, kate), 429)
	step("the console, again", ask(api.InternalSignInMailLeaves, kate, console), 204)
	step("a counted mail failed", ask(api.InternalSignInMailFailed, "stranger0@example.org", counted), 204)
	step("another one is counted instead", ask(api.InternalSignInMail, "stranger9@example.org"), 204)
	step("and no second one", ask(api.InternalSignInMail, "stranger8@example.org"), 202)
	svc.MagicLinkPerIPPerHour = 100
	for i := range 4 {
		want := 204
		if i == 3 {
			want = 429
		}
		step("one address", ask(api.InternalSignInMail, "ben@example.org"), want)
	}
	step("no mail left for it", ask(api.InternalSignInMailFailed, "ben@example.org", counted), 204)
	step("one more", ask(api.InternalSignInMail, "ben@example.org"), 204)
	step("and no second one", ask(api.InternalSignInMail, "ben@example.org"), 429)
	for _, route := range []func(string, *workload.Receiver) http.HandlerFunc{api.InternalSignInMail, api.InternalSignInMailLeaves, api.InternalSignInMailFailed} {
		step("no address", ask(route, "kate"), 400)
	}
}

// givenUp is a limiter during whose answer the one who asked goes away.
type givenUp struct {
	*ratelimit.MemoryLimiter
	leave   atomic.Pointer[context.CancelFunc]
	request atomic.Pointer[http.Request]
}

func (l *givenUp) Allow(ctx context.Context, window time.Duration, limits ...ratelimit.Limit) (string, error) {
	if leave := l.leave.Swap(nil); leave != nil {
		request := l.request.Load()
		(*leave)()
		<-request.Context().Done()
	}
	return l.MemoryLimiter.Allow(ctx, window, limits...)
}

// A site that no longer waits for the answer makes no link, and sends no mail.
func TestSignInMail_ASiteThatHasGivenUp(t *testing.T) {
	const token = "the-service-token"
	l := &givenUp{MemoryLimiter: ratelimit.NewMemory()}
	api := New(auth.New(auth.Options{Limiter: l}), nil, nil)
	for what, c := range map[string]struct {
		route http.HandlerFunc
		body  string
	}{
		"before the link":  {api.InternalSignInMail(token, nil), `{"email":"kate@example.org"}`},
		"after the answer": {api.InternalSignInMailLeaves(token, nil), `{"email":"kate@example.org","console":true}`},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			l.request.Store(r)
			c.route(w, r)
		}))
		ask := func(givesUp bool) int {
			t.Helper()
			ctx, leave := context.WithTimeout(context.Background(), 10*time.Second)
			defer leave()
			if l.leave.Store(nil); givesUp {
				l.leave.Store(&leave)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, strings.NewReader(c.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := s.Client().Do(req)
			if err != nil {
				return 0
			}
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		for i := range 5 {
			if got := ask(true); got != 0 {
				t.Errorf("%s: ask %d: %d, and nobody waited", what, i+1, got)
			}
		}
		s.Close() // waits until all of them are over
		s = httptest.NewServer(s.Config.Handler)
		for i := range 4 {
			want := http.StatusNoContent
			if i == 3 {
				want = http.StatusTooManyRequests
			}
			if got := ask(false); got != want {
				t.Errorf("%s: ask %d after that: %d, want %d", what, i+1, got, want)
			}
		}
		s.Close()
	}
}

// Whoever is signed in and asks for another step-up mail hears when it was one too many.
func TestStepUp_OverTheLimit(t *testing.T) {
	svc, _, sender := newCallers(t)
	kate, _, err := svc.SignInUser(context.Background(), auth.SignIn{Kind: store.KindMagicLink, Email: "kate@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(authmw.WithAuthedUser(r.Context(), kate.ID)))
		})
	})
	svc.MagicLinkPerIPPerHour = 100
	New(svc, nil, nil).Mount(r)
	for i := range 5 {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/auth/step-up/request", strings.NewReader(`{"reason":"x"}`)))
		if refused := w.Code == http.StatusTooManyRequests; refused != (i > 2) || w.Code >= 400 && !refused {
			t.Errorf("ask %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	svc.Wait()
	if len(sender.Inbox) != 3 {
		t.Errorf("%d mails, want 3", len(sender.Inbox))
	}
}

// Both forms of a domain are one address at every door that writes one down.
func TestBothFormsOfADomainAtEveryDoor(t *testing.T) {
	svc, _, _ := newCallers(t)
	ctx := context.Background()
	st := svc.Store
	h := NewIdentityHandler(st)
	boss, _, err := svc.SignInUser(ctx, auth.SignIn{Kind: store.KindMagicLink, Email: "boss@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	kate, _, err := svc.SignInUser(ctx, auth.SignIn{Kind: store.KindMagicLink, Email: "kate@xn--bcher-kva.example"})
	if err != nil {
		t.Fatal(err)
	}
	as := func(id uuid.UUID) context.Context { return authmw.WithAuthedUser(ctx, id) }
	ensureRequest := func(id uuid.UUID, email string) *connect.Request[identityv1.EnsureIdentifierRequest] {
		return connect.NewRequest(&identityv1.EnsureIdentifierRequest{
			UserId: &commonv1.UUID{Value: id.String()}, Kind: identityv1.IdentifierKind_IDENTIFIER_KIND_MAGIC_LINK, VerifiedEmail: email,
		})
	}

	// The profile.
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(authmw.WithAuthedUser(r.Context(), kate.ID)))
		})
	})
	New(svc, st, nil).Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/v1/users/"+kate.ID.String(), strings.NewReader(`{"primary_email":"kate@XN--BCHER-KVA.example"}`)))
	var changed struct {
		Email string `json:"primary_email"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &changed); w.Code != http.StatusOK || err != nil || changed.Email != "kate@bücher.example" {
		t.Errorf("the profile: %d %s", w.Code, w.Body)
	}

	// An identifier: the own one is there already, somebody else's is refused.
	for _, email := range []string{"kate@xn--bcher-kva.example", "kate@bücher.example"} {
		resp, err := h.EnsureIdentifier(as(kate.ID), ensureRequest(kate.ID, email))
		if err != nil || resp.Msg.GetCreated() {
			t.Errorf("her own %s: %v, %v", email, resp, err)
		}
		if resp, err := h.EnsureIdentifier(as(boss.ID), ensureRequest(boss.ID, email)); err == nil {
			t.Errorf("somebody else's %s was taken: %v", email, resp)
		}
	}

	// The same with a row of an earlier time.
	old := &store.User{PrimaryEmail: "old@xn--bcher-kva.example"}
	if err := st.CreateUser(ctx, nil, old); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateIdentifier(ctx, nil, &store.Identifier{UserID: old.ID, Kind: store.KindMagicLink, Email: old.PrimaryEmail, Verified: true}); err != nil {
		t.Fatal(err)
	}
	if resp, err := h.EnsureIdentifier(as(old.ID), ensureRequest(old.ID, "old@bücher.example")); err != nil || resp.Msg.GetCreated() {
		t.Errorf("their own address: %v, %v", resp, err)
	}
	if resp, err := h.EnsureIdentifier(as(boss.ID), ensureRequest(boss.ID, "old@bücher.example")); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Errorf("somebody else's address in its other form: %v, %v", resp, err)
	}

	resp, err := h.EnsureIdentifier(as(boss.ID), ensureRequest(boss.ID, "boss@xn--bcher-kva.example"))
	if err != nil || !resp.Msg.GetCreated() || resp.Msg.GetIdentifier().GetVerifiedEmail() != "boss@bücher.example" {
		t.Errorf("a new one: %v, %v", resp, err)
	}
}
