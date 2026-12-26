//go:build integration

package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
)

// office stands in for the notification service.
type office struct {
	away  error
	codes map[string]string
}

func (o *office) Ready(context.Context) error { return o.away }
func (o *office) SendCode(_ context.Context, to, code string, _ time.Duration) error {
	o.codes[to] = code
	return nil
}

// What the website hears, for a guest and for a stranger while it is closed.
func TestSignInCodes_TheAnswers(t *testing.T) {
	const token, browser = "the-service-token", "the-secret-in-the-cookie-of-a-browser"
	const ann, eve = "ann@example.org", "eve@example.org"
	svc, _, _ := newCallers(t)
	svc.MagicLinkPerIPPerHour = 100
	svc.InvitedOnly = true
	if _, _, err := svc.Invite(context.Background(), ann); err != nil {
		t.Fatal(err)
	}
	api := New(svc, svc.Store, nil)
	r := chi.NewRouter()
	r.Get("/codes", api.InternalSignInCodes(token, nil))
	r.Post("/codes", api.InternalAskForCode(token, nil))
	r.Post("/codes/use", api.InternalUseCode(token, nil))
	call := func(method, path, authorization, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", authorization)
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		svc.Wait()
		return w.Code, w.Body.String()
	}
	step := func(what, method, path, body string, want int) string {
		t.Helper()
		got, text := call(method, path, "Bearer "+token, body)
		if got != want {
			t.Errorf("%s: %d %s, want %d", what, got, text, want)
		}
		return text
	}
	question := func(email, code string) string {
		return fmt.Sprintf(`{"email":%q,"browser":%q,"code":%q}`, email, browser, code)
	}

	for _, route := range []string{"GET /codes", "POST /codes", "POST /codes/use"} {
		method, path, _ := strings.Cut(route, " ")
		step("without a mail service: "+route, method, path, question(ann, "123456"), 404)
	}
	mails := &office{codes: map[string]string{}}
	svc.Notices = mails
	for _, route := range []string{"GET /codes", "POST /codes", "POST /codes/use"} {
		method, path, _ := strings.Cut(route, " ")
		for _, authorization := range []string{"", "Bearer other"} {
			if got, _ := call(method, path, authorization, question(ann, "123456")); got != 401 {
				t.Errorf("%s with %q: %d, want 401", route, authorization, got)
			}
		}
	}
	step("there are codes", "GET", "/codes", "", 204)
	for _, path := range []string{"/codes", "/codes/use"} {
		step("no question", "POST", path, "", 400)
		step("no address", "POST", path, question("nobody", "123456"), 400)
		step("no browser", "POST", path, `{"email":"ann@example.org","code":"123456"}`, 400)
	}

	same := func(what, path string, want int, body func(email string) string) {
		t.Helper()
		hers, his := step("she: "+what, "POST", path, body(ann), want), step("he: "+what, "POST", path, body(eve), want)
		if hers != his {
			t.Errorf("%s: she reads %s, he %s", what, hers, his)
		}
	}
	nothing := func(email string) string { return question(email, "") }
	mails.away = errors.New("connection refused by 192.0.2.7")
	if text := step("no mail can leave", "POST", "/codes", question(ann, ""), 503); strings.Contains(text, "192.0.2.7") {
		t.Errorf("he reads where our mail service is: %s", text)
	}
	mails.away = nil
	same("before a question", "/codes/use", 410, nothing)
	same("a question", "/codes", 202, nothing)
	if len(mails.codes) != 1 || len(mails.codes[ann]) != 6 {
		t.Fatalf("mails: %v", mails.codes)
	}
	for range 4 {
		same("a wrong code", "/codes/use", 403, nothing)
	}
	same("the fifth", "/codes/use", 429, nothing)
	for range 4 {
		same("more questions", "/codes", 202, nothing)
	}
	same("too many questions", "/codes", 429, nothing)
	step("the newest code", "POST", "/codes/use", question(ann, mails.codes[ann]), 204)
	step("once more", "POST", "/codes/use", question(ann, mails.codes[ann]), 410)
}

var _ auth.Notices = (*office)(nil)
