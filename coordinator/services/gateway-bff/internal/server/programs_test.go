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

// A signed-in person has the programs of his own workspace: every member sees them, an owner or admin starts and stops them.
// For everybody else they are not there, and build-gateway hears nothing.
func TestProgramsForASignedInCustomer(t *testing.T) {
	const me, mine, other, id = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333", "0123456789abcdef0123456789abcdef"
	const wrote = "<b>what the program wrote</b>"
	var got string
	var heard http.Header
	builds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got, heard = strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(raw)), r.Header
		if strings.HasSuffix(r.URL.Path, "/logs") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Iogrid-Next", "29")
			w.Header().Set("Iogrid-Run", "run-1")
			_, _ = io.WriteString(w, wrote)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":"programs_off","message":"ioGrid does not take programs yet."}`)
	}))
	defer builds.Close()
	const path, at = "/api/v1/customer/programs", "/internal/v1/workspaces/" + mine + "/programs"
	const in, of, one = "?workspace_id=" + mine, "?workspace_id=" + other, "/" + id
	const order = `{"image":"example/app:1","stays":true,"settings":{"A":"b"}}`
	for name, c := range map[string]struct {
		call, body string
		want       int
		to         string // what build-gateway hears, "" for nothing
	}{
		"all":                 {"GET " + path + in, "", 503, "GET " + at},
		"start":               {"POST " + path + in, order, 503, "POST " + at + " " + order},
		"one":                 {"GET " + path + one + in, "", 503, "GET " + at + one},
		"stop":                {"DELETE " + path + one + in, "", 503, "DELETE " + at + one},
		"its log":             {"GET " + path + one + "/logs" + in + "&copy=2&from=30&wait=20&x=1", "", 200, "GET " + at + one + "/logs?copy=2&from=30"},
		"its first log":       {"GET " + path + one + "/logs" + in, "", 200, "GET " + at + one + "/logs"},
		"no number":           {"GET " + path + one + "/logs" + in + "&from=-1", "", 400, ""},
		"no id":               {"GET " + path + "/%2e%2e" + in, "", 404, ""},
		"no workspace":        {"GET " + path, "", 400, ""},
		"those of others":     {"GET " + path + of, "", 404, ""},
		"start for others":    {"POST " + path + of, order, 404, ""},
		"stop theirs":         {"DELETE " + path + one + of, "", 404, ""},
		"read their log":      {"GET " + path + one + "/logs" + of, "", 404, ""},
		"a viewer looks":      {"viewer GET " + path + one + in, "", 503, "GET " + at + one},
		"a viewer starts":     {"viewer POST " + path + in, order, 403, ""},
		"a viewer stops":      {"viewer DELETE " + path + one + in, "", 403, ""},
		"nobody is signed in": {"!GET " + path + in, "", 401, ""},
		"nobody starts one":   {"!POST " + path + in, order, 401, ""},
	} {
		got, heard = "", http.Header{}
		call, viewer := strings.CutPrefix(c.call, "viewer ")
		role := identityv1.Role_ROLE_ADMIN
		if viewer {
			role = identityv1.Role_ROLE_READ_ONLY
		}
		jwt := anyJWT{}
		jwt.claims.Subject = me
		r := chi.NewRouter()
		r.Use(sharedserver.BodySize(LargerBodies))
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: membership{of: mine, role: role}, Clients: &clients.Set{
			BuildsRaw: clients.IdentityRawForwarder{BaseURL: builds.URL, ServiceToken: "s3cret", HTTPClient: builds.Client()},
		}})(r)
		call, nobody := strings.CutPrefix(call, "!")
		method, target, _ := strings.Cut(call, " ")
		req := httptest.NewRequest(method, target, strings.NewReader(c.body))
		req.Header.Set("Idempotency-Key", "once")
		req.Header.Set("X-Iogrid-User-Id", "somebody else")
		if !nobody {
			req.Header.Set("Authorization", "Bearer a login")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != c.want || got != c.to {
			t.Errorf("%s: %d, build-gateway got %q; want %d and %q", name, w.Code, got, c.want, c.to)
		}
		if c.to != "" && (heard.Get("Authorization") != "Bearer s3cret" || heard.Get("X-Iogrid-User-Id") != me || heard.Get("Idempotency-Key") != "once") {
			t.Errorf("%s: build-gateway got the headers %v", name, heard)
		}
		answer := w.Header()
		if answer.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d may be kept in a cache", name, w.Code)
		}
		switch {
		case c.want == 503 && (!strings.Contains(w.Body.String(), "programs_off") || answer.Get("Content-Type") != "application/json"):
			t.Errorf("%s: %q as %q", name, w.Body, answer.Get("Content-Type"))
		case c.want == 200 && (w.Body.String() != wrote || answer.Get("Iogrid-Next") != "29" || answer.Get("Iogrid-Run") != "run-1" ||
			!strings.HasPrefix(answer.Get("Content-Type"), "text/plain") || answer.Get("X-Content-Type-Options") != "nosniff"):
			t.Errorf("%s: %q with %v", name, w.Body, answer)
		}
	}
}
