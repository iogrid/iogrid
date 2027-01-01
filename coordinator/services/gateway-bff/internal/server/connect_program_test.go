package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// A person answers a program that wants a key. Only an owner or admin says yes for a workspace, and build-gateway
// hears who it was from us, whatever the page says.
func TestAPersonAnswersAProgram(t *testing.T) {
	const me, mine, other = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	var got string
	builds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.RequestURI() + " " + string(raw)
		switch {
		case r.Header.Get("Authorization") != "Bearer s3cret":
			w.WriteHeader(http.StatusUnauthorized)
		case strings.Contains(string(raw), "ZZZZ-ZZZZ"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"code":"code_unknown","message":"nobody waits with this code"}`)
		case strings.Contains(string(raw), "XXXX-XXXX"):
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"code":"programs_off","message":"no programs are taken from this workspace"}`)
		case strings.HasSuffix(r.URL.Path, "/look"):
			_, _ = io.WriteString(w, `{"name":"Agenity","scope":"programs","code":"WDJB-MJHT","until":"2030-01-02T03:04:05Z","grid_a_day":"70","more":"for us alone"}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer builds.Close()
	mount := func(role identityv1.Role) http.Handler {
		jwt := anyJWT{}
		jwt.claims.Subject = me
		r := chi.NewRouter()
		r.Use(sharedserver.BodySize(LargerBodies))
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: membership{of: mine, role: role}, Clients: &clients.Set{
			BuildsRaw: clients.IdentityRawForwarder{BaseURL: builds.URL, ServiceToken: "s3cret", HTTPClient: builds.Client()},
		}})(r)
		return r
	}
	call := func(to http.Handler, path, body string, signedIn bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/customer/connect"+path, strings.NewReader(body))
		if signedIn {
			req.Header.Set("Authorization", "Bearer a login")
		}
		w := httptest.NewRecorder()
		to.ServeHTTP(w, req)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d may be kept in a cache", path, w.Code)
		}
		return w
	}
	const answer = "POST /internal/v1/device/answer "
	for name, c := range map[string]struct {
		path, body string
		role       identityv1.Role
		nobody     bool
		want       int
		to, says   string
	}{
		"look":              {path: "/look", body: `{"code":"WDJB-MJHT"}`, want: 200, to: `POST /internal/v1/device/look {"code":"WDJB-MJHT"}`, says: `"until":"2030-01-02T03:04:05Z","grid_a_day":"70"`},
		"look, no such":     {path: "/look", body: `{"code":"ZZZZ-ZZZZ"}`, want: 404, to: `POST /internal/v1/device/look {"code":"ZZZZ-ZZZZ"}`, says: "code_unknown"},
		"look, no login":    {path: "/look", body: `{"code":"WDJB-MJHT"}`, nobody: true, want: 401},
		"yes":               {body: `{"code":"WDJB-MJHT","yes":true,"workspace_id":"` + mine + `","user_id":"` + other + `"}`, want: 400}, // nobody names a person
		"yes, as an owner":  {body: `{"code":"WDJB-MJHT","yes":true,"workspace_id":"` + mine + `"}`, want: 204, to: answer + `{"code":"WDJB-MJHT","user_id":"` + me + `","workspace_id":"` + mine + `","yes":true}`},
		"yes, as a viewer":  {body: `{"code":"WDJB-MJHT","yes":true,"workspace_id":"` + mine + `"}`, role: identityv1.Role_ROLE_READ_ONLY, want: 403},
		"yes, for others":   {body: `{"code":"WDJB-MJHT","yes":true,"workspace_id":"` + other + `"}`, want: 403},
		"yes, for nobody":   {body: `{"code":"WDJB-MJHT","yes":true}`, want: 400},
		"yes, no such":      {body: `{"code":"ZZZZ-ZZZZ","yes":true,"workspace_id":"` + mine + `"}`, want: 404, to: answer + `{"code":"ZZZZ-ZZZZ","user_id":"` + me + `","workspace_id":"` + mine + `","yes":true}`, says: "code_unknown"},
		"yes, none taken":   {body: `{"code":"XXXX-XXXX","yes":true,"workspace_id":"` + mine + `"}`, want: 409, to: answer + `{"code":"XXXX-XXXX","user_id":"` + me + `","workspace_id":"` + mine + `","yes":true}`, says: "programs_off"},
		"no":                {body: `{"code":"WDJB-MJHT","yes":false}`, role: identityv1.Role_ROLE_READ_ONLY, want: 204, to: answer + `{"code":"WDJB-MJHT","yes":false}`},
		"neither":           {body: `{"code":"WDJB-MJHT","workspace_id":"` + mine + `"}`, want: 400},
		"nobody signed in":  {body: `{"code":"WDJB-MJHT","yes":false}`, nobody: true, want: 401},
		"something, no doc": {body: `yes`, want: 400, says: `{"code":"bad_request","message":"the body is not valid JSON: it breaks at byte 1"}`},
		"look, broken":      {path: "/look", body: `{broken`, want: 400, says: `{"code":"bad_request","message":"the body is not valid JSON: it breaks at byte 2"}`},
	} {
		got = ""
		if c.role == identityv1.Role_ROLE_UNSPECIFIED {
			c.role = identityv1.Role_ROLE_ADMIN
		}
		w := call(mount(c.role), c.path, c.body, !c.nobody)
		if w.Code != c.want || got != c.to || !strings.Contains(w.Body.String(), c.says) || strings.Contains(w.Body.String(), "for us alone") {
			t.Errorf("%s: %d %s, build-gateway got %q; want %d and %q", name, w.Code, w.Body, got, c.want, c.to)
		}
	}

	// Whoever guesses has twenty tries.
	one, refused := mount(identityv1.Role_ROLE_ADMIN), 0
	for range 25 {
		if call(one, "/look", `{"code":"ZZZZ-ZZZZ"}`, true).Code == http.StatusTooManyRequests {
			refused++
		}
	}
	if refused != 5 {
		t.Errorf("%d of 25 guesses were refused, want 5", refused)
	}
}
