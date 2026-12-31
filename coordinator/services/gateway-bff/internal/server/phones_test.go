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

// A signed-in person has the phones of his own workspace. build-gateway hears nothing of any other workspace, and who
// makes a phone is who is signed in.
func TestPhonesForASignedInCustomer(t *testing.T) {
	const me, mine, other, phone = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333", "0123456789abcdef0123456789abcdef"
	var got string
	builds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + r.Header.Get("Authorization") + " " + string(raw))
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusConflict) // passed on as it is
		_, _ = io.WriteString(w, `{"error":"phone_deleted"}`)
	}))
	defer builds.Close()
	const path, at = "/api/v1/customer/phones", "/internal/v1/workspaces/" + mine + "/phones"
	const in, one = "?workspace_id=" + mine, "/" + phone
	for name, c := range map[string]struct {
		call, body string
		want       int
		to         string // what build-gateway hears, "" for nothing
	}{
		"all":                  {"GET " + path + in, "", 409, "GET " + at},
		"the apps":             {"GET " + path + "/apps" + in, "", 409, "GET " + at + "/apps"},
		"one":                  {"GET " + path + one + in, "", 409, "GET " + at + one},
		"delete":               {"DELETE " + path + one + in, "", 409, "DELETE " + at + one},
		"open":                 {"POST " + path + one + "/open" + in, "", 409, "POST " + at + one + `/open {"now":false,"user":"` + me + `","version":0}`},
		"open as chosen":       {"POST " + path + one + "/open" + in, `{"version":7,"now":true}`, 409, "POST " + at + one + `/open {"now":true,"user":"` + me + `","version":7}`},
		"open as another one":  {"POST " + path + one + "/open" + in, `{"user":"x"}`, 400, ""},
		"open with a mistake":  {"POST " + path + one + "/open" + in, `{"versoin":7}`, 400, ""},
		"pause":                {"POST " + path + one + "/pause" + in, "", 409, "POST " + at + one + "/pause"},
		"a mail":               {"POST " + path + one + "/tell" + in, "", 409, "POST " + at + one + `/tell {"user":"` + me + `"}`},
		"bring back":           {"POST " + path + one + "/bring-back" + in, "", 409, "POST " + at + one + "/bring-back"},
		"rename":               {"PATCH " + path + one + in, `{"name":"Emma"}`, 409, "PATCH " + at + one + ` {"name":"Emma"}`},
		"another size":         {"PATCH " + path + one + in, `{"size":"tablet"}`, 409, "PATCH " + at + one + ` {"size":"tablet"}`},
		"size and name":        {"PATCH " + path + one + in, `{"size":"large","name":"Emma"}`, 409, "PATCH " + at + one + ` {"name":"Emma","size":"large"}`},
		"add an app":           {"POST " + path + one + "/apps" + in, `{"build_id":"b","artifact":"a.apk"}`, 409, "POST " + at + one + `/apps {"build_id":"b","artifact":"a.apk"}`},
		"remove an app":        {"DELETE " + path + one + "/apps/" + phone + in, "", 409, "DELETE " + at + one + "/apps/" + phone},
		"remove by a path":     {"DELETE " + path + one + "/apps/%2e%2e" + in, "", 400, ""},
		"add for others":       {"POST " + path + one + "/apps?workspace_id=" + other, `{"build_id":"b"}`, 404, ""},
		"remove for others":    {"DELETE " + path + one + "/apps/" + phone + "?workspace_id=" + other, "", 404, ""},
		"a viewer adds":        {"viewer POST " + path + one + "/apps" + in, `{"build_id":"b"}`, 403, ""},
		"a viewer removes":     {"viewer DELETE " + path + one + "/apps/" + phone + in, "", 403, ""},
		"make":                 {"POST " + path, `{"workspace_id":"` + mine + `","build_id":"b","name":"N"}`, 409, "POST " + at + ` {"artifact":"","build_id":"b","name":"N","temporary":false,"user":"` + me + `"}`},
		"send an app":          {"POST " + path + "/apps", `{"workspace_id":"` + mine + `","file_name":"a.apk","bytes":7}`, 409, "POST " + at + `/apps {"bytes":7,"file_name":"a.apk","user":"` + me + `"}`},
		"as somebody else":     {"POST " + path, `{"workspace_id":"` + mine + `","build_id":"b","user":"x"}`, 400, ""},
		"those of others":      {"GET " + path + "?workspace_id=" + other, "", 404, ""},
		"one of others":        {"GET " + path + one + "?workspace_id=" + other, "", 404, ""},
		"apps of others":       {"GET " + path + "/apps?workspace_id=" + other, "", 404, ""},
		"open for others":      {"POST " + path + one + "/open?workspace_id=" + other, "", 404, ""},
		"delete for others":    {"DELETE " + path + one + "?workspace_id=" + other, "", 404, ""},
		"rename for others":    {"PATCH " + path + one + "?workspace_id=" + other, `{"name":"x"}`, 404, ""},
		"make without an app":  {"POST " + path, `{"workspace_id":"` + mine + `","platform":"android","name":"N"}`, 409, "POST " + at + ` {"artifact":"","build_id":"","name":"N","platform":"android","temporary":false,"user":"` + me + `"}`},
		"make a tablet":        {"POST " + path, `{"workspace_id":"` + mine + `","platform":"android","size":"tablet","name":"N"}`, 409, "POST " + at + ` {"artifact":"","build_id":"","name":"N","platform":"android","size":"tablet","temporary":false,"user":"` + me + `"}`},
		"make for others":      {"POST " + path, `{"workspace_id":"` + other + `","build_id":"b"}`, 404, ""},
		"send for others":      {"POST " + path + "/apps", `{"workspace_id":"` + other + `","file_name":"a.apk","bytes":7}`, 404, ""},
		"no workspace":         {"POST " + path + one + "/open", "", 400, ""},
		"an id as path":        {"POST " + path + "/%2e%2e/open" + in, "", 400, ""},
		"no body":              {"PATCH " + path + one + in, "", 400, ""},
		"a step nobody has":    {"POST " + path + one + "/wipe" + in, "", 404, ""},
		"a viewer looks":       {"viewer GET " + path + in, "", 409, "GET " + at},
		"a viewer sees one":    {"viewer GET " + path + one + in, "", 409, "GET " + at + one},
		"a viewer opens":       {"viewer POST " + path + one + "/open" + in, "", 403, ""},
		"a viewer pauses":      {"viewer POST " + path + one + "/pause" + in, "", 403, ""},
		"a viewer has mails":   {"viewer POST " + path + one + "/tell" + in, "", 403, ""},
		"a viewer deletes":     {"viewer DELETE " + path + one + in, "", 403, ""},
		"a viewer renames":     {"viewer PATCH " + path + one + in, `{"name":"x"}`, 403, ""},
		"a viewer resizes":     {"viewer PATCH " + path + one + in, `{"size":"large"}`, 403, ""},
		"a viewer makes":       {"viewer POST " + path, `{"workspace_id":"` + mine + `","build_id":"b"}`, 403, ""},
		"a viewer sends":       {"viewer POST " + path + "/apps", `{"workspace_id":"` + mine + `","file_name":"a.apk","bytes":7}`, 403, ""},
		"nobody is signed in":  {"!GET " + path + in, "", 401, ""},
		"nobody opens a phone": {"!POST " + path + one + "/open" + in, "", 401, ""},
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
			head, body, _ := strings.Cut(want, " {")
			want = head + " Bearer s3cret"
			if body != "" {
				want += " {" + body
			}
			if w.Header().Get("Retry-After") != "5" || !strings.Contains(w.Body.String(), "phone_deleted") {
				t.Errorf("%s: answer %q, %v", name, w.Body, w.Header())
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
