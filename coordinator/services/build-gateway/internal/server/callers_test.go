package server_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// The table of docs/adr/0004-paying-for-builds.md, section 8.
func TestWhoCallsIsCounted(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.BuildGateway)
	log := slog.New(slog.DiscardHandler)
	keys := auth.NewStaticValidator()
	keys.Add("customer-key", auth.Identity{WorkspaceID: "ws"})
	const id = "0123456789abcdef0123456789abcdef"
	st, files := store.NewInMemory(nil), s3artifact.NewInMemory()
	if err := errors.Join(files.Put(t.Context(), "film", "", strings.NewReader("film")), st.Create(t.Context(), &builds.Build{ID: id, WorkspaceID: "ws", Status: builds.StatusFailed,
		Job: builds.Job{ArtifactsOnFailure: []builds.Artifact{{Name: "tests.mp4", Key: "film", SizeBytes: 4}}}}, 1)); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	server.New(server.Deps{
		Validator: keys, DispatchToken: "dispatch", ServiceToken: "s3cret", Logger: log, Callers: workload.NewReceiver(workload.BuildGateway, log),
		Service: builds.NewService(builds.Options{Store: st, Storage: files, Dispatcher: workloadclient.NewInMemory(nil), Credit: credittest.New(), Logger: log}),
	})(r)
	const door = "/internal/v1/builds/" + id
	for path, method := range map[string]string{door + "/status": "POST", door + "/logs": "POST"} {
		cluster.Door(t, workload.BuildGateway, r, func() *http.Request {
			req := httptest.NewRequest(method, path, strings.NewReader(`{"status":""`))
			req.Header.Set("X-Iogrid-Dispatch-Token", "dispatch")
			return req
		}, "X-Iogrid-Dispatch-Token", workload.WorkloadsSvc)
	}
	const links = "/builds/" + id + "/install-links"
	for path, method := range map[string]string{links: "POST", links + "?file=App.ipa": "DELETE", links + "/" + id: "DELETE", "/credit": "GET", "/builds": "GET",
		"/builds/" + id: "GET", "/builds/" + id + "/shown/tests.mp4": "GET", "/builds/" + id + "/testflight": "POST", "/apple-key": "GET"} {
		cluster.Door(t, workload.BuildGateway, r, func() *http.Request {
			req := httptest.NewRequest(method, "/internal/v1/workspaces/ws"+path, nil)
			req.Header.Set("Authorization", "Bearer s3cret")
			return req
		}, "Authorization", workload.GatewayBFF)
	}
	cluster.Door(t, workload.BuildGateway, r, func() *http.Request {
		req := httptest.NewRequest("GET", "/internal/v1/owners/owner/running?provider=mac", nil)
		req.Header.Set("Authorization", "Bearer s3cret")
		return req
	}, "Authorization", workload.GatewayBFF)
	for _, path := range []string{"workspaces/ws", "people/11111111-1111-4111-8111-111111111111"} {
		cluster.Door(t, workload.BuildGateway, r, func() *http.Request {
			req := httptest.NewRequest("DELETE", "/internal/v1/"+path, nil)
			req.Header.Set("Authorization", "Bearer s3cret")
			return req
		}, "Authorization", workload.GatewayBFF)
	}
	for _, path := range []string{"/v1/builds", "/v1/builds/credit", "/v1/builds/" + id, "/v1/builds/" + id + "/install-links", "/v1/builds/" + id + "/testflight", "/v1/apple-key", "/v1/xcode-versions"} {
		cluster.NoDoor(t, workload.BuildGateway, r, func() *http.Request {
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("Authorization", "Bearer customer-key")
			return req
		})
	}
}
