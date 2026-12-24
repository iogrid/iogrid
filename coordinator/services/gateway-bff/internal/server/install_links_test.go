package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/handlers"
)

// membership knows the one workspace that the caller is in.
type membership struct {
	handlers.WorkspaceClient
	of  string
	err error
}

func (m membership) GetWorkspace(_ context.Context, r *identityv1.GetWorkspaceRequest) (*identityv1.GetWorkspaceResponse, error) {
	if m.err != nil {
		return nil, m.err
	}
	if r.GetId().GetValue() != m.of {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("no"))
	}
	return &identityv1.GetWorkspaceResponse{}, nil
}

// A signed-in person gets a link for the builds of their own workspace, and build-gateway
// hears nothing of any other.
func TestInstallLinksForASignedInCustomer(t *testing.T) {
	const mine, other, build = "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333", "0123456789abcdef0123456789abcdef"
	const link = `{"link":"https://example.org/install/b#secret"}`
	var got []string
	builds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = append(got, strings.Join([]string{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(raw)}, " "))
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusAccepted) // passed on as it is
		_, _ = io.WriteString(w, link)
	}))
	defer builds.Close()
	const path = "/api/v1/customer/builds/" + build + "/install-links"
	for name, c := range map[string]struct {
		path, bearer, body string
		member             membership
		want               int
		to                 string // the body at build-gateway, "" when it must hear nothing
	}{
		"mine":                 {path, "a login", `{"workspace_id":"` + mine + `"}`, membership{of: mine}, 202, `{"file":""}`},
		"one of several":       {path, "a login", `{"workspace_id":"` + mine + `","file":"A.ipa"}`, membership{of: mine}, 202, `{"file":"A.ipa"}`},
		"nobody":               {path, "", `{"workspace_id":"` + mine + `"}`, membership{of: mine}, 401, ""},
		"of others":            {path, "a login", `{"workspace_id":"` + other + `"}`, membership{of: mine}, 403, ""},
		"nobody can say":       {path, "a login", `{"workspace_id":"` + mine + `"}`, membership{err: errors.New("away")}, 503, ""},
		"no workspace":         {path, "a login", `{}`, membership{of: mine}, 400, ""},
		"a workspace as path":  {path, "a login", `{"workspace_id":"../x"}`, membership{of: mine}, 400, ""},
		"no body":              {path, "a login", ``, membership{of: mine}, 400, ""},
		"very long":            {path, "a login", `{"file":"` + strings.Repeat("x", 5000) + `"}`, membership{of: mine}, 400, ""},
		"a field nobody knows": {path, "a login", `{"workspace_id":"` + mine + `","user":"x"}`, membership{of: mine}, 400, ""},
		"a build as path":      {"/api/v1/customer/builds/%2e%2e/install-links", "a login", `{"workspace_id":"` + mine + `"}`, membership{of: mine}, 400, ""},
	} {
		got = nil
		jwt := anyJWT{}
		jwt.claims.Subject = "11111111-1111-4111-8111-111111111111"
		r := chi.NewRouter()
		Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Verifier: jwt, Workspaces: c.member, Clients: &clients.Set{
			BuildsRaw: clients.IdentityRawForwarder{BaseURL: builds.URL, ServiceToken: "s3cret", HTTPClient: builds.Client()},
		}})(r)
		req := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(c.body))
		if c.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+c.bearer)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		want := ""
		if c.to != "" {
			want = "POST /internal/v1/workspaces/" + mine + "/builds/" + build + "/install-links Bearer s3cret " + c.to
			if w.Body.String() != link || w.Header().Get("Retry-After") != "5" || w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s: answer %q, %v", name, w.Body, w.Header())
			}
		}
		if w.Code != c.want || strings.Join(got, "\n") != want {
			t.Errorf("%s: %d, build-gateway got %q; want %d and %q", name, w.Code, got, c.want, want)
		}
	}
}
