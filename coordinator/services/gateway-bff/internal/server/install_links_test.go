package server

import (
	"context"
	"errors"
	"io"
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
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/handlers"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// membership knows the one workspace that the caller is in.
type membership struct {
	handlers.WorkspaceClient
	of   string
	err  error
	role identityv1.Role
}

func (m membership) GetWorkspace(_ context.Context, r *identityv1.GetWorkspaceRequest) (*identityv1.GetWorkspaceResponse, error) {
	if m.err != nil {
		return nil, m.err
	}
	if r.GetId().GetValue() != m.of {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("no"))
	}
	return &identityv1.GetWorkspaceResponse{CallerRole: m.role}, nil
}

// A signed-in person gets a link for the builds of their own workspace, and build-gateway
// hears nothing of any other.
func TestInstallLinksForASignedInCustomer(t *testing.T) {
	const mine, other, build = "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333", "0123456789abcdef0123456789abcdef"
	const link = `{"link":"https://example.org/install/b#secret"}`
	var got []string
	builds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(strings.Join([]string{r.Method, r.URL.RequestURI(), r.Header.Get("Authorization"), string(raw)}, " ")))
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusAccepted) // passed on as it is
		_, _ = io.WriteString(w, link)
	}))
	defer builds.Close()
	const path = "/api/v1/customer/builds/" + build + "/install-links"
	const at = "/internal/v1/workspaces/" + mine + "/builds/" + build + "/install-links"
	const balance = "/api/v1/customer/credit"
	const in, one = "?workspace_id=" + mine, "/fedcba9876543210fedcba9876543210"
	for name, c := range map[string]struct {
		path, bearer, body string // the method stands in front of the path, if it is not POST
		member             membership
		want               int
		to                 string // what build-gateway hears, "" for nothing; of a POST the body
	}{
		"the links":               {"GET " + path + in, "a login", "", membership{of: mine}, 202, "GET " + at + " Bearer s3cret"},
		"the credit":              {"GET " + balance + in, "a login", "", membership{of: mine}, 202, "GET /internal/v1/workspaces/" + mine + "/credit Bearer s3cret"},
		"the credit of others":    {"GET " + balance + "?workspace_id=" + other, "a login", "", membership{of: mine}, 403, ""},
		"the credit for nobody":   {"GET " + balance + in, "", "", membership{of: mine}, 401, ""},
		"the credit of nowhere":   {"GET " + balance, "a login", "", membership{of: mine}, 400, ""},
		"take all back":           {"DELETE " + path + in, "a login", "", membership{of: mine}, 202, "DELETE " + at + " Bearer s3cret"},
		"take one file back":      {"DELETE " + path + in + "&file=A%26b.ipa", "a login", "", membership{of: mine}, 202, "DELETE " + at + "?file=A%26b.ipa Bearer s3cret"},
		"a slip in the word":      {"DELETE " + path + in + "&flie=A.ipa", "a login", "", membership{of: mine}, 202, "DELETE " + at + "?flie=A.ipa Bearer s3cret"},
		"no name":                 {"DELETE " + path + in + "&file=", "a login", "", membership{of: mine}, 202, "DELETE " + at + "?file= Bearer s3cret"},
		"two names":               {"DELETE " + path + in + "&file=A.ipa&file=B.ipa", "a login", "", membership{of: mine}, 202, "DELETE " + at + "?file=A.ipa&file=B.ipa Bearer s3cret"},
		"no query at all":         {"DELETE " + path + in + "&file=%zz", "a login", "", membership{of: mine}, 400, ""},
		"take one link back":      {"DELETE " + path + one + in, "a login", "", membership{of: mine}, 202, "DELETE " + at + one + " Bearer s3cret"},
		"the links of others":     {"GET " + path + "?workspace_id=" + other, "a login", "", membership{of: mine}, 403, ""},
		"take back from others":   {"DELETE " + path + "?workspace_id=" + other, "a login", "", membership{of: mine}, 403, ""},
		"take a link from others": {"DELETE " + path + one + "?workspace_id=" + other, "a login", "", membership{of: mine}, 403, ""},
		"take back as nobody":     {"DELETE " + path + one + in, "", "", membership{of: mine}, 401, ""},
		"take back from nowhere":  {"DELETE " + path + one, "a login", "", membership{of: mine}, 400, ""},
		"a link as path":          {"DELETE " + path + "/%2e%2e" + in, "a login", "", membership{of: mine}, 400, ""},
		"no such method":          {"PUT " + path + in, "a login", "", membership{of: mine}, 405, ""},
		"mine":                    {path, "a login", `{"workspace_id":"` + mine + `"}`, membership{of: mine}, 202, `{"file":""}`},
		"one of several":          {path, "a login", `{"workspace_id":"` + mine + `","file":"A.ipa"}`, membership{of: mine}, 202, `{"file":"A.ipa"}`},
		"nobody":                  {path, "", `{"workspace_id":"` + mine + `"}`, membership{of: mine}, 401, ""},
		"of others":               {path, "a login", `{"workspace_id":"` + other + `"}`, membership{of: mine}, 403, ""},
		"nobody can say":          {path, "a login", `{"workspace_id":"` + mine + `"}`, membership{err: connect.NewError(connect.CodeUnavailable, errors.New("away"))}, 503, ""},
		"no workspace":            {path, "a login", `{}`, membership{of: mine}, 400, ""},
		"a workspace as path":     {path, "a login", `{"workspace_id":"../x"}`, membership{of: mine}, 400, ""},
		"no body":                 {path, "a login", ``, membership{of: mine}, 400, ""},
		"very long":               {path, "a login", `{"file":"` + strings.Repeat("x", 64<<10) + `"}`, membership{of: mine}, 413, ""},
		"a field nobody knows":    {path, "a login", `{"workspace_id":"` + mine + `","user":"x"}`, membership{of: mine}, 400, ""},
		"a build as path":         {"/api/v1/customer/builds/%2e%2e/install-links", "a login", `{"workspace_id":"` + mine + `"}`, membership{of: mine}, 400, ""},
	} {
		got = nil
		jwt := anyJWT{}
		jwt.claims.Subject = "11111111-1111-4111-8111-111111111111"
		r := chi.NewRouter()
		r.Use(sharedserver.BodySize(LargerBodies))
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: c.member, Clients: &clients.Set{
			BuildsRaw: clients.IdentityRawForwarder{BaseURL: builds.URL, ServiceToken: "s3cret", HTTPClient: builds.Client()},
		}})(r)
		method, path, other := strings.Cut(c.path, " ")
		if !other {
			method, path = http.MethodPost, c.path
		}
		req := httptest.NewRequest(method, path, strings.NewReader(c.body))
		if c.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+c.bearer)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		want := c.to
		if c.to != "" {
			if !other {
				want = "POST " + at + " Bearer s3cret " + c.to
			}
			if w.Body.String() != link || w.Header().Get("Retry-After") != "5" {
				t.Errorf("%s: answer %q, %v", name, w.Body, w.Header())
			}
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d may be kept in a cache", name, w.Code)
		}
		if w.Code != c.want || strings.Join(got, "\n") != want {
			t.Errorf("%s: %d, build-gateway got %q; want %d and %q", name, w.Code, got, c.want, want)
		}
	}
}

// A body that comes too late is not one in a wrong form.
func TestInstallLinks_TheBodyIsLate(t *testing.T) {
	jwt := anyJWT{}
	jwt.claims.Subject = "11111111-1111-4111-8111-111111111111"
	r := chi.NewRouter()
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: membership{}, Clients: &clients.Set{}})(r)
	ts := httptest.NewServer(sharedserver.BodyWithin(200 * time.Millisecond)(r))
	defer ts.Close()
	body, in := io.Pipe()
	defer func() { _ = in.Close() }()
	go func() { _, _ = io.WriteString(in, `{"workspace_id":`) }()
	defer time.AfterFunc(10*time.Second, func() { _ = in.Close() }).Stop()
	req, err := http.NewRequest("POST", ts.URL+"/api/v1/customer/builds/0123456789abcdef0123456789abcdef/install-links", body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 100
	req.Header.Set("Authorization", "Bearer a login")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusRequestTimeout || !strings.Contains(string(raw), "late_body") ||
		!strings.Contains(string(raw), "the body of the request did not arrive in time") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("%s %s %v", resp.Status, raw, resp.Header)
	}
}
