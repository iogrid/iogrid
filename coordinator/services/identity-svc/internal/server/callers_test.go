package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"crypto/rand"
	"crypto/rsa"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/handlers"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// noMail is a mail service that nobody asks.
type noMail struct{ auth.Notices }

// The table of docs/adr/0004-paying-for-builds.md, section 8.
func TestWhoCallsIsCounted(t *testing.T) {
	const user = "11111111-1111-4111-8111-111111111111"
	t.Setenv("IOGRID_SERVICE_TOKEN", "s3cret")
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.IdentitySvc)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	MountFunc(MountConfig{
		API: handlers.New(auth.New(auth.Options{Notices: noMail{}}), nil, nil), ServiceToken: "s3cret",
		Signer:    tokens.NewSignerFromKeys(key, "k1", "https://identity.test", []string{"x"}, time.Minute),
		Workspace: handlers.NewWorkspaceHandler(nil),
		Callers:   workload.NewReceiver(workload.IdentitySvc, slog.New(slog.DiscardHandler)),
	})(r)
	call := func(method, path, body string, header ...string) func() *http.Request {
		return func() *http.Request {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer s3cret")
			for i := 0; i+1 < len(header); i += 2 {
				req.Header.Set(header[i], header[i+1])
			}
			return req
		}
	}

	// Refused for what is in the body, so there is no database here.
	const unnamed = `{"name":""}`
	cluster.Door(t, workload.IdentitySvc, r, call("POST", "/v1/workspaces", unnamed, "X-Iogrid-User-Id", user), "Authorization",
		workload.Web, workload.GatewayBFF)
	cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/users/sign-in", ""), "Authorization", workload.Web)
	cluster.Door(t, workload.IdentitySvc, r, call("GET", "/internal/v1/users/nobody/mailbox", ""), "Authorization", workload.BillingSvc)
	cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/invited", ""), "Authorization", workload.Web, workload.Admin)
	const noAddress = `{"email":"nobody"}`
	for _, path := range []string{"", "/leaves", "/failed"} {
		cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/sign-in-mails"+path, noAddress), "Authorization", workload.Web, workload.Admin)
	}

	cluster.Door(t, workload.IdentitySvc, r, call("GET", "/internal/v1/sign-in-codes", ""), "Authorization", workload.Web, workload.Admin)
	for _, path := range []string{"", "/use"} {
		cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/sign-in-codes"+path, noAddress), "Authorization", workload.Web, workload.Admin)
	}

	for _, path := range []string{"wishes", "wishes/mine", "wishes/take-back", "wishes/invite", "wishes/forget", "people/find", "misuse"} {
		cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/"+path, ""), "Authorization", workload.GatewayBFF)
	}

	for _, path := range []string{"users/" + user + "/leaving", "leavings/" + user + "/hold"} {
		cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/"+path, ""), "Authorization", workload.GatewayBFF)
	}
	cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/people/unknown", ""), "Authorization", workload.Web)
	cluster.Door(t, workload.IdentitySvc, r, call("POST", "/internal/v1/keys", ""), "Authorization", workload.GatewayBFF, workload.BuildGateway)
	cluster.Door(t, workload.IdentitySvc, r, call("GET", "/internal/v1/keys/to-end?workspace=x", ""), "Authorization", workload.GatewayBFF)

	for name, c := range map[string]func() *http.Request{
		"nobody is named": call("GET", "/v1/workspaces", ""),
		"no user id":      call("GET", "/v1/workspaces", "", "X-Iogrid-User-Id", "root"),
		"from outside":    call("GET", "/v1/workspaces", "", "X-Iogrid-User-Id", user, svcauth.OutsideHeader, "1"),
		"no login":        call("GET", "/v1/workspaces", "", "Authorization", ""),
		"the public keys": call("GET", "/v1/.well-known/jwks.json", "", "Authorization", ""),
	} {
		t.Run(name, func(t *testing.T) { cluster.NoDoor(t, workload.IdentitySvc, r, c) })
	}
}
