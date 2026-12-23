package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// Submitting for, or watching, a workspace needs membership, not just a login.
func TestWorkloads_OnlyOwnWorkspace(t *testing.T) {
	workspace, submitted, streamed := uuid.NewString(), 0, 0
	api := newAPI(t, &clients.Set{Workloads: &mockWorkloads{
		submit: func(_ context.Context, r *workloadsv1.SubmitWorkloadRequest) (*workloadsv1.SubmitWorkloadResponse, error) {
			submitted++
			return &workloadsv1.SubmitWorkloadResponse{Workload: r.Workload}, nil
		},
		get: func(context.Context, *workloadsv1.GetWorkloadRequest) (*workloadsv1.GetWorkloadResponse, error) {
			return &workloadsv1.GetWorkloadResponse{Workload: &workloadsv1.Workload{WorkspaceId: &commonv1.UUID{Value: workspace}}}, nil
		},
		streamEv: func(context.Context, *workloadsv1.StreamWorkloadEventsRequest) (clients.WorkloadEventStream, error) {
			streamed++
			return nil, errors.New("stream reached")
		},
	}})
	submit := func(workspaceID string) int {
		w := httptest.NewRecorder()
		api.SubmitWorkload(w, withAuth(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(
			`{"workload":{"workspaceId":{"value":"`+workspaceID+`"},"type":"WORKLOAD_TYPE_DOCKER"}}`))))
		return w.Code
	}
	watch := func() int {
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", uuid.NewString())
		r := withAuth(httptest.NewRequest(http.MethodGet, "/", nil))
		w := httptest.NewRecorder()
		api.StreamWorkloadEvents(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc)))
		return w.Code
	}

	api.Workspaces = allowAllWorkspaces{denyAll: true}
	if code := submit(workspace); code != http.StatusForbidden || submitted != 0 {
		t.Errorf("submit for another workspace: %d, %d submitted", code, submitted)
	}
	if code := watch(); code != http.StatusForbidden || streamed != 0 {
		t.Errorf("watch another workspace's workload: %d, %d streams", code, streamed)
	}
	api.Workspaces = allowAllWorkspaces{}
	if code := submit(""); code != http.StatusBadRequest || submitted != 0 {
		t.Errorf("submit without a workspace: %d, %d submitted", code, submitted)
	}
	if code := submit(workspace); code != http.StatusCreated || submitted != 1 {
		t.Errorf("own submit: %d, %d submitted", code, submitted)
	}
	if watch(); streamed != 1 {
		t.Errorf("own workload: %d streams, want 1", streamed)
	}
}

// vpn-svc refuses callers without the service token.
func TestListCustomerVPNSessions_SendsTheServiceToken(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Get("Authorization") }))
	defer srv.Close()
	api := newAPI(t, &clients.Set{IdentityRaw: clients.IdentityRawForwarder{ServiceToken: "s3cret"}})
	api.VPNSvcBaseURL = srv.URL
	w := httptest.NewRecorder()
	api.ListCustomerVPNSessions(w, withAuth(httptest.NewRequest(http.MethodGet, "/", nil)))
	if w.Code != http.StatusOK || got != "Bearer s3cret" {
		t.Errorf("%d, sent %q", w.Code, got)
	}
}
