package server

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const (
	mySpace  = "22222222-2222-4222-8222-222222222222"
	herSpace = "33333333-3333-4333-8333-333333333333"
	person   = "11111111-1111-4111-8111-111111111111"
	aBuild   = "0123456789abcdef0123456789abcdef"
)

// buildPage is this service in front of a build-gateway of the test.
func buildPage(t *testing.T, member membership, log io.Writer, answer http.HandlerFunc) http.Handler {
	t.Helper()
	builds := httptest.NewServer(answer)
	t.Cleanup(builds.Close)
	client := builds.Client()
	client.Timeout = 200 * time.Millisecond
	jwt := anyJWT{}
	jwt.claims.Subject = person
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(LargerBodies))
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: member, Logger: slog.New(slog.NewJSONHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Clients: &clients.Set{BuildsRaw: clients.IdentityRawForwarder{BaseURL: builds.URL, ServiceToken: "s3cret", HTTPClient: client}}})(r)
	return r
}

func asked(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer a login")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// Every member sees the page of a build. An owner or admin sends its app and gives the key, and build-gateway hears who it was.
func TestTheWayToTestFlight(t *testing.T) {
	const page, key = "/api/v1/customer/builds/" + aBuild, "/api/v1/customer/apple-key"
	const at, in = "/internal/v1/workspaces/" + mySpace, "?workspace_id=" + mySpace
	const p8 = "-----BEGIN PRIVATE KEY-----\\nMIGTAgEA\\n-----END PRIVATE KEY-----"
	admin, member := membership{of: mySpace, role: identityv1.Role_ROLE_ADMIN}, membership{of: mySpace}
	for name, c := range map[string]struct {
		call, body string
		who        membership
		want       int
		heard      string // by build-gateway, "" for nothing
	}{
		"the build":                 {"GET " + page + in, "", member, 202, "GET " + at + "/builds/" + aBuild},
		"a build of others":         {"GET " + page + "?workspace_id=" + herSpace, "", member, 404, ""},
		"a build of nowhere":        {"GET " + page, "", member, 400, ""},
		"a build as path":           {"GET /api/v1/customer/builds/%2e%2e" + in, "", member, 400, ""},
		"how far it is":             {"GET " + page + "/testflight" + in, "", member, 202, "GET " + at + "/builds/" + aBuild + "/testflight"},
		"how far others are":        {"GET " + page + "/testflight?workspace_id=" + herSpace, "", member, 404, ""},
		"send":                      {"POST " + page + "/testflight", `{"workspace_id":"` + mySpace + `"}`, admin, 202, "POST " + at + "/builds/" + aBuild + `/testflight {"file":""} by ` + person},
		"send one of several":       {"POST " + page + "/testflight", `{"workspace_id":"` + mySpace + `","file":"A.ipa"}`, admin, 202, "POST " + at + "/builds/" + aBuild + `/testflight {"file":"A.ipa"} by ` + person},
		"send as a member":          {"POST " + page + "/testflight", `{"workspace_id":"` + mySpace + `"}`, member, 403, ""},
		"send that of others":       {"POST " + page + "/testflight", `{"workspace_id":"` + herSpace + `"}`, admin, 404, ""},
		"send and nobody can say":   {"POST " + page + "/testflight", `{"workspace_id":"` + mySpace + `"}`, membership{err: connect.NewError(connect.CodeUnavailable, errors.New("away"))}, 503, ""},
		"send for somebody":         {"POST " + page + "/testflight", `{"workspace_id":"` + mySpace + `","user_id":"x"}`, admin, 400, ""},
		"which key":                 {"GET " + key + in, "", member, 202, "GET " + at + "/apple-key"},
		"which key others have":     {"GET " + key + "?workspace_id=" + herSpace, "", member, 404, ""},
		"delete the key":            {"DELETE " + key + in, "", admin, 202, "DELETE " + at + "/apple-key"},
		"delete the key, a member":  {"DELETE " + key + in, "", member, 403, ""},
		"delete the key of others":  {"DELETE " + key + "?workspace_id=" + herSpace, "", admin, 404, ""},
		"give a key":                {"PUT " + key, `{"workspace_id":"` + mySpace + `","key_id":"ABCDE12345","issuer_id":"i","private_key":"` + p8 + `"}`, admin, 202, "PUT " + at + `/apple-key {"issuer_id":"i","key_id":"ABCDE12345","private_key":"` + p8 + `"} by ` + person},
		"give a key, a member":      {"PUT " + key, `{"workspace_id":"` + mySpace + `","private_key":"` + p8 + `"}`, member, 403, ""},
		"give a key to others":      {"PUT " + key, `{"workspace_id":"` + herSpace + `","private_key":"` + p8 + `"}`, admin, 404, ""},
		"give a key in a wrong way": {"PUT " + key, `{"workspace_id":"` + mySpace + `","p8":"` + p8 + `"}`, admin, 400, ""},
		"give half a key":           {"PUT " + key, `{"workspace_id":"` + mySpace + `","private_key":"` + p8, admin, 400, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var heard []string
			var log strings.Builder
			h := buildPage(t, c.who, &log, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				line := strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(raw))
				if by := r.Header.Get("X-Iogrid-User-Id"); by != "" {
					line += " by " + by
				}
				if r.Header.Get("Authorization") != "Bearer s3cret" {
					line += " without the token"
				}
				heard = append(heard, line)
				w.Header().Set("Retry-After", "30")
				w.WriteHeader(http.StatusAccepted) // passed on as it is
				_, _ = io.WriteString(w, `{"an":"answer"}`)
			})
			method, path, _ := strings.Cut(c.call, " ")
			w := asked(h, method, path, c.body, map[string]string{"X-Iogrid-User-Id": "somebody else"})
			if w.Code != c.want || strings.Join(heard, "\n") != c.heard {
				t.Errorf("%d, build-gateway heard %q; want %d and %q", w.Code, heard, c.want, c.heard)
			}
			if c.heard != "" && (w.Body.String() != `{"an":"answer"}` || w.Header().Get("Retry-After") != "30") {
				t.Errorf("the answer: %s, %v", w.Body, w.Header())
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("it may be kept in a cache")
			}
			if strings.Contains(w.Body.String()+log.String(), "MIGTAgEA") {
				t.Errorf("the key is in the answer or in the log: %s %s", w.Body, log.String())
			}
		})
	}
}

// A film goes on as the browser asks for it, and nothing that a build has made can become a page of the website.
func TestAFilmIsPassedOn(t *testing.T) {
	const film = "/api/v1/customer/builds/" + aBuild + "/shown/tests.mp4?workspace_id=" + mySpace
	member := membership{of: mySpace}
	var heard *http.Request
	kind, status := "video/mp4", http.StatusPartialContent
	h := buildPage(t, member, io.Discard, func(w http.ResponseWriter, r *http.Request) {
		heard = r
		for k, v := range map[string]string{"Content-Type": kind, "Content-Range": "bytes 4-6/10", "Accept-Ranges": "bytes", "ETag": `"abc"`, "Set-Cookie": "a=b", "X-Iogrid-Sha256": "abc"} {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		if status == http.StatusNotModified {
			return
		}
		_, _ = io.WriteString(w, "4")
		w.(http.Flusher).Flush()
		time.Sleep(400 * time.Millisecond) // longer than an answer of a few lines may take
		_, _ = io.WriteString(w, "56")
	})
	w := asked(h, "GET", film, "", map[string]string{"Range": "bytes=4-6", "If-Range": `"abc"`, "Cookie": "session=x"})
	if w.Code != 206 || w.Body.String() != "456" {
		t.Fatalf("%d %q", w.Code, w.Body)
	}
	for name, want := range map[string]string{"Content-Type": "video/mp4", "Content-Range": "bytes 4-6/10", "Accept-Ranges": "bytes", "ETag": `"abc"`, "Cache-Control": "private, no-cache",
		"X-Content-Type-Options": "nosniff", "Set-Cookie": ""} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if heard.URL.Path != "/internal/v1/workspaces/"+mySpace+"/builds/"+aBuild+"/shown/tests.mp4" || heard.Header.Get("Range") != "bytes=4-6" || heard.Header.Get("If-Range") != `"abc"` ||
		heard.Header.Get("Cookie") != "" || heard.Header.Get("Authorization") != "Bearer s3cret" {
		t.Errorf("build-gateway heard %s %v", heard.URL, heard.Header)
	}
	if w := asked(h, "GET", strings.Replace(film, "tests.mp4", "a%2Bb.mp4", 1), "", nil); w.Code != 206 || !strings.HasSuffix(heard.URL.Path, "/a+b.mp4") {
		t.Errorf("a name with a plus: %d, %s", w.Code, heard.URL)
	}

	status = http.StatusNotModified
	if w := asked(h, "GET", film, "", map[string]string{"If-None-Match": `"abc"`}); w.Code != 304 || heard.Header.Get("If-None-Match") != `"abc"` {
		t.Errorf("it is known: %d, %v", w.Code, heard.Header)
	}
	kind, status = "text/html", http.StatusOK
	if w := asked(h, "GET", film, "", nil); w.Code != http.StatusBadGateway || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Errorf("a page: %d, %v", w.Code, w.Header())
	}
	kind, status = "application/json", http.StatusNotFound
	if w := asked(h, "GET", film, "", nil); w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") != "" {
		t.Errorf("none: %d, %v", w.Code, w.Header())
	}

	heard = nil
	for what, path := range map[string]string{
		"of others":       strings.Replace(film, mySpace, herSpace, 1),
		"up the path":     strings.Replace(film, "tests.mp4", "%2e%2e", 1),
		"another path":    strings.Replace(film, "tests.mp4", "..%2f..%2fapple-key", 1),
		"with a question": strings.Replace(film, "tests.mp4", "a.mp4%3fx", 1),
	} {
		if w := asked(h, "GET", path, "", nil); w.Code != 404 || heard != nil {
			t.Errorf("%s: %d, build-gateway heard %v", what, w.Code, heard)
		}
	}
}
