package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// What stays open ends with the key, and with nothing else.
func TestEnded(t *testing.T) {
	var says error
	h := Middleware(validator(func(string) error { return says }), nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		for _, now := range []struct {
			says  error
			ended bool
		}{{nil, false}, {cannotTell{errors.New("billing-svc is away")}, false}, {ErrInvalidKey, true}} {
			says = now.says
			if got := Ended(r.Context()); got != now.ended {
				t.Errorf("%v: ended is %v", now.says, got)
			}
		}
	}))
	r := httptest.NewRequest("GET", "/v1/builds/b/logs", nil)
	r.Header.Set("X-Iogrid-Api-Key", "ada")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if says == nil {
		t.Error("the key was not let in")
	}
	if Ended(t.Context()) {
		t.Error("ended without a key")
	}
}

type validator func(key string) error

func (v validator) Validate(_ context.Context, key string) (Identity, error) {
	return Identity{WorkspaceID: "ws"}, v(key)
}

// A key that is remembered ends with its workspace, and while nobody can say whether a workspace
// is closed, its keys do nothing.
func TestMiddleware_ClosedWorkspace(t *testing.T) {
	keys := NewStaticValidator()
	keys.Add("ada", Identity{WorkspaceID: "ws-ada"})
	keys.Add("bob", Identity{WorkspaceID: "ws-bob"})
	closed, away := map[string]bool{}, error(nil)
	asked, passed := 0, 0
	h := Middleware(WhileOpen(NewCachingValidator(keys, 0), func(ctx context.Context, workspace string) (bool, error) {
		asked++
		return closed[workspace], errors.Join(away, ctx.Err())
	}), func(w http.ResponseWriter, status int, code, _ string) {
		w.Header().Set("X-Code", code)
		w.WriteHeader(status)
	})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { passed++ }))
	ctx := t.Context()
	wants := func(what, key string, status int, code string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/builds", nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		before := passed
		h.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("X-Code") != code || (passed > before) != (status == 200) {
			t.Errorf("%s: %d %q, passed: %v", what, w.Code, w.Header().Get("X-Code"), passed > before)
		}
		if status != 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: a cache may keep the refusal", what)
		}
		if (w.Header().Get("Retry-After") != "") != (status == 503) {
			t.Errorf("%s: Retry-After %q", what, w.Header().Get("Retry-After"))
		}
	}
	wants("an open workspace", "ada", 200, "")
	closed["ws-ada"] = true
	wants("the next request after it was closed", "ada", 401, "invalid_api_key")
	wants("somebody else", "bob", 200, "")
	keys.Add("cleo", Identity{WorkspaceID: "ws-bob", UserID: "CLEO"}) // as somebody has written it into the settings
	wants("a colleague", "cleo", 200, "")
	closed["cleo"] = true
	wants("a colleague who has deleted the account", "cleo", 401, "invalid_api_key")
	wants("and the others in that team go on", "bob", 200, "")
	before := asked
	wants("a key that nobody has", "eve", 401, "invalid_api_key")
	if asked != before {
		t.Error("asked for the workspace of an unknown key")
	}
	over, stop := context.WithCancel(ctx)
	stop()
	ctx = over
	wants("a request whose body is late is its handler's to answer", "bob", 200, "")
	wants("and not for an ended key", "ada", 401, "invalid_api_key")
	ctx = t.Context()
	away = fault.Away("the database is away")
	wants("nobody can say", "bob", 503, "unavailable")
	away = errors.New("a fault of ours")
	wants("nobody can say, and will not in a moment", "bob", 500, "internal_error")
}
