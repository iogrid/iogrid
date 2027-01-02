//go:build integration

package handlers

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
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

// newDoor is an identity-svc that signs sessions.
func newDoor(t *testing.T) *auth.Service {
	svc, _, _ := newCallers(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	svc.Signer = tokens.NewSignerFromKeys(key, "test", "https://test.example", []string{"x"}, time.Minute)
	svc.MagicLinkPerIPPerHour = 100
	return svc
}

// The app on an iPhone asks for a code and has a session of its own with it, without the token of our services.
func TestSignInWithCode_AnAppHasItsOwnSession(t *testing.T) {
	const phone = "a-secret-that-this-copy-of-the-app-has-made-up"
	const ann, eve = "ann@example.org", "eve@example.org"
	svc := newDoor(t)
	svc.InvitedOnly = true
	if _, _, err := svc.Invite(context.Background(), ann); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Route("/v1", New(svc, svc.Store, nil).MountV1)
	post := func(what, path, body string, want int) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/auth/"+path, strings.NewReader(body))
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		svc.Wait()
		if w.Code != want {
			t.Fatalf("%s: %d %s, want %d", what, w.Code, w.Body, want)
		}
		var answer map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &answer)
		return answer
	}
	question := func(email, secret, code string) string {
		return fmt.Sprintf(`{"email":%q,"browser":%q,"code":%q}`, email, secret, code)
	}

	post("without a mail service", "code", question(ann, phone, ""), 404)
	post("without a mail service", "code/use", question(ann, phone, "123456"), 404)
	mails := &office{codes: map[string]string{}}
	svc.Notices = mails
	post("no question", "code", "", 400)
	post("no secret", "code", question(ann, "", ""), 400)
	post("she asks", "code", question(ann, phone, ""), 202)
	post("a stranger asks, and hears the same", "code", question(eve, phone, ""), 202)
	if len(mails.codes) != 1 || len(mails.codes[ann]) != 6 {
		t.Fatalf("mails: %v", mails.codes)
	}
	code := mails.codes[ann]
	post("with the code from another phone", "code/use", question(ann, phone+"-other", code), 410)
	post("a stranger guesses", "code/use", question(eve, phone, "123456"), 403)
	session := post("with the code", "code/use", question(ann, phone, code), 200)
	if session["access_token"] == "" || session["new_user"] != true {
		t.Errorf("the session is %v", session)
	}
	post("a second time", "code/use", question(ann, phone, code), 410)
	again := post("the session goes on", "refresh", fmt.Sprintf(`{"refresh_token":%q}`, session["refresh_token"]), 200)
	if again["user"].(map[string]any)["id"] != session["user"].(map[string]any)["id"] {
		t.Errorf("she is somebody else after the refresh: %v", again["user"])
	}
	post("the new token", "refresh", fmt.Sprintf(`{"refresh_token":%q}`, again["refresh_token"]), 200)
	post("the old token", "refresh", fmt.Sprintf(`{"refresh_token":%q}`, session["refresh_token"]), 401)
}

// Everybody reaches this way, so whoever says there that the browser is a known one has the limit of a stranger.
func TestAskForCode_NobodySaysHimselfThatHeIsKnown(t *testing.T) {
	svc := newDoor(t)
	svc.Notices = &office{codes: map[string]string{}}
	r := chi.NewRouter()
	r.Route("/v1", New(svc, svc.Store, nil).MountV1)
	for i, want := range []int{202, 202, 202, 202, 202, 429} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/auth/code", strings.NewReader(
			`{"email":"ann@example.org","browser":"a-secret-that-this-copy-of-the-app-has-made-up","known":true}`)))
		if w.Code != want {
			t.Errorf("question %d: %d %s, want %d", i+1, w.Code, w.Body, want)
		}
	}
	svc.Wait()
}

// Between the code and the sign-in she was put off the list: the code is right, and she stays outside.
func TestSignInWithCode_NoLongerInvited(t *testing.T) {
	const phone = "a-secret-that-this-copy-of-the-app-has-made-up"
	const ann = "ann@example.org"
	svc := newDoor(t)
	mails := &office{codes: map[string]string{}}
	svc.Notices = mails
	if err := svc.AskForCode(context.Background(), ann, phone, "203.0.113.7", false); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	svc.InvitedOnly = true
	r := chi.NewRouter()
	r.Route("/v1", New(svc, svc.Store, nil).MountV1)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/auth/code/use", strings.NewReader(
		fmt.Sprintf(`{"email":%q,"browser":%q,"code":%q}`, ann, phone, mails.codes[ann]))))
	if w.Code != 401 || strings.Contains(w.Body.String(), "access_token") {
		t.Errorf("%d %s, want 401", w.Code, w.Body)
	}
	var people int
	if err := svc.Store.Pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&people); err != nil || people != 0 {
		t.Errorf("%d users are left of it (%v)", people, err)
	}
}

// The code is used up, and then no session can be made: he is told to start again, for the code is good no more.
func TestSignInWithCode_NoSessionCanBeMade(t *testing.T) {
	const phone = "a-secret-that-this-copy-of-the-app-has-made-up"
	const ann = "ann@example.org"
	svc := newDoor(t)
	mails := &office{codes: map[string]string{}}
	svc.Notices = mails
	if err := svc.AskForCode(context.Background(), ann, phone, "203.0.113.7", false); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if _, err := svc.Store.Pool.Exec(context.Background(), `ALTER TABLE sessions RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Route("/v1", New(svc, svc.Store, nil).MountV1)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/auth/code/use", strings.NewReader(
		fmt.Sprintf(`{"email":%q,"browser":%q,"code":%q}`, ann, phone, mails.codes[ann]))))
	if w.Code != 500 || !strings.Contains(w.Body.String(), "start the sign-in again") || strings.Contains(w.Body.String(), "relation") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
