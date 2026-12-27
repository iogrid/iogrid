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

// A signed-in person shows the apps of his own workspace to others: its owner or an admin makes and ends the links, whose
// visitors spend its tokens, and every member sees them. For everybody else it is not there, and build-gateway hears nothing.
func TestLinksForASignedInCustomer(t *testing.T) {
	const me, mine, other, link = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333", "0123456789abcdef0123456789abcdef"
	var got string
	builds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + r.Header.Get("Authorization") + " " + string(raw))
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"url":"https://site.example/demo#the-secret"}`)
	}))
	defer builds.Close()
	const path, at = "/api/v1/customer/links", "/internal/v1/workspaces/" + mine + "/links"
	const ordered = "/api/v1/customer/builds"
	const in, of, one = "?workspace_id=" + mine, "?workspace_id=" + other, "/" + link
	const body, plain = `{"workspace_id":"` + mine + `","build_id":"b"}`, `{"artifact":"","build_id":"b","expires_at":null,"max_minutes":0,"starts":0,"user":"` + me + `"}`
	for name, c := range map[string]struct {
		call, body string
		want       int
		to         string // what build-gateway hears, "" for nothing
	}{
		"all":                 {"GET " + path + in, "", 201, "GET " + at},
		"make":                {"POST " + path, body, 201, "POST " + at + " " + plain},
		"make with limits":    {"POST " + path, `{"workspace_id":"` + mine + `","build_id":"b","artifact":"a.apk","max_minutes":10,"starts":5,"expires_at":"2030-01-02T03:04:05Z"}`, 201, "POST " + at + ` {"artifact":"a.apk","build_id":"b","expires_at":"2030-01-02T03:04:05Z","max_minutes":10,"starts":5,"user":"` + me + `"}`},
		"make for a tablet":   {"POST " + path, `{"workspace_id":"` + mine + `","build_id":"b","size":"tablet"}`, 201, "POST " + at + ` {"artifact":"","build_id":"b","expires_at":null,"max_minutes":0,"size":"tablet","starts":0,"user":"` + me + `"}`},
		"as somebody else":    {"POST " + path, `{"workspace_id":"` + mine + `","build_id":"b","user":"x"}`, 400, ""},
		"end":                 {"DELETE " + path + one + in, "", 201, "DELETE " + at + one},
		"end a visit":         {"DELETE " + path + one + "/visits" + one + in, "", 201, "DELETE " + at + one + "/visits" + one},
		"an id as path":       {"DELETE " + path + "/%2e%2e" + in, "", 400, ""},
		"a visit as path":     {"DELETE " + path + one + "/visits/%2e%2e" + in, "", 400, ""},
		"no workspace":        {"GET " + path, "", 400, ""},
		"no body":             {"POST " + path, "", 400, ""},
		"those of others":     {"GET " + path + of, "", 404, ""},
		"make for others":     {"POST " + path, `{"workspace_id":"` + other + `","build_id":"b"}`, 404, ""},
		"end for others":      {"DELETE " + path + one + of, "", 404, ""},
		"end theirs":          {"DELETE " + path + one + "/visits" + one + of, "", 404, ""},
		"a viewer looks":      {"viewer GET " + path + in, "", 201, "GET " + at},
		"a viewer makes":      {"viewer POST " + path, body, 403, ""},
		"a viewer ends":       {"viewer DELETE " + path + one + in, "", 403, ""},
		"a viewer ends one":   {"viewer DELETE " + path + one + "/visits" + one + in, "", 403, ""},
		"nobody is signed in": {"!GET " + path + in, "", 401, ""},
		"the builds":          {"viewer GET " + ordered + in, "", 201, "GET /internal/v1/workspaces/" + mine + "/builds"},
		"the builds of them":  {"GET " + ordered + of, "", 404, ""},
		"builds for nobody":   {"!GET " + ordered + in, "", 401, ""},
		"keys for nobody":     {"!GET /api/v1/customer/api-keys" + in, "", 401, ""},
		"nobody makes one":    {"!POST " + path, body, 401, ""},
		"nobody ends one":     {"!DELETE " + path + one + in, "", 401, ""},
	} {
		got = ""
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
		if !nobody {
			req.Header.Set("Authorization", "Bearer a login")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		want := c.to
		if want != "" {
			head, sent, _ := strings.Cut(want, " {")
			want = head + " Bearer s3cret"
			if sent != "" {
				want += " {" + sent
			}
			if !strings.Contains(w.Body.String(), "#the-secret") {
				t.Errorf("%s: answer %q", name, w.Body)
			}
		}
		if w.Code != c.want || got != want {
			t.Errorf("%s: %d, build-gateway got %q; want %d and %q", name, w.Code, got, c.want, want)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d may be kept in a cache", name, w.Code)
		}
	}
}
