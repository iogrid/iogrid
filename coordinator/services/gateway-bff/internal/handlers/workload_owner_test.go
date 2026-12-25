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
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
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

// What the platform reads back from a workload is never the customer's to set:
// a "build_id" label decides which build a provider's result is reported for,
// and a known id makes workloads-svc answer with somebody else's workload.
func TestSubmitWorkload_NothingOfOursFromTheCustomer(t *testing.T) {
	workspace, foreign := uuid.NewString(), uuid.NewString()
	var got *workloadsv1.Workload
	api := newAPI(t, &clients.Set{Workloads: &mockWorkloads{
		submit: func(_ context.Context, r *workloadsv1.SubmitWorkloadRequest) (*workloadsv1.SubmitWorkloadResponse, error) {
			got = r.Workload
			out := proto.Clone(r.Workload).(*workloadsv1.Workload)
			out.Labels = map[string]string{"team": "a", "dispatched_provider_id": "p", "dispatched_session_token": "t"}
			return &workloadsv1.SubmitWorkloadResponse{Workload: out}, nil
		},
	}})
	submit := func(labels string) *httptest.ResponseRecorder {
		got = nil
		w := httptest.NewRecorder()
		api.SubmitWorkload(w, withAuth(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(
			`{"workload":{"id":{"value":"`+foreign+`"},"submittedByUserId":{"value":"`+foreign+`"},"workspaceId":{"value":"`+workspace+`"},`+
				`"type":"WORKLOAD_TYPE_DOCKER","labels":`+labels+`,"docker":{"image":"example.org/x"}}}`))))
		return w
	}
	for _, labels := range []string{`{"build_id":"victims-build"}`, `{"team":"a","dispatched_provider_id":"p"}`, `{"result_abandoned":"true"}`} {
		if w := submit(labels); w.Code != http.StatusBadRequest || got != nil {
			t.Errorf("labels %s: %d %s, forwarded %v", labels, w.Code, w.Body, got)
		}
	}
	w := submit(`{"team":"a"}`)
	if w.Code != http.StatusCreated || got.GetLabels()["team"] != "a" {
		t.Fatalf("own label: %d %s, forwarded %v", w.Code, w.Body, got)
	}
	if id := got.GetId().GetValue(); id == foreign || uuid.Validate(id) != nil {
		t.Errorf("the customer's workload id was used: %q", id)
	}
	if by := got.GetSubmittedByUserId().GetValue(); by != fakeUserID {
		t.Errorf("submitted by %q, want the caller", by)
	}
	if strings.Contains(w.Body.String(), "dispatched_") || !strings.Contains(w.Body.String(), "team") {
		t.Errorf("answer: %s", w.Body)
	}
}

// A build of an app goes to build-gateway, which has the limits and the bill; the
// answer names it. Everything else is passed on.
func TestSubmitWorkload_NoBuild(t *testing.T) {
	var got *workloadsv1.Workload
	api := newAPI(t, &clients.Set{Workloads: &mockWorkloads{
		submit: func(_ context.Context, r *workloadsv1.SubmitWorkloadRequest) (*workloadsv1.SubmitWorkloadResponse, error) {
			got = r.Workload
			return &workloadsv1.SubmitWorkloadResponse{Workload: r.Workload}, nil
		},
	}})
	const build = `"iosBuild":{"repoUrl":"https://example.org/x.git","buildCommand":"true"}`
	const android = `"androidBuild":{"source":"BUILD_SOURCE_GIT","repoUrl":"https://example.org/x.git","buildCommand":"true"}`
	for _, c := range []struct {
		what, workload string
		want           int
	}{
		{"an iOS build", `"type":"WORKLOAD_TYPE_IOS_BUILD",` + build, http.StatusBadRequest},
		{"the type as a number", `"type":4,` + build, http.StatusBadRequest},
		{"an iOS build that says it is a container", `"type":"WORKLOAD_TYPE_DOCKER",` + build, http.StatusBadRequest},
		{"an iOS build without its payload", `"type":"WORKLOAD_TYPE_IOS_BUILD"`, http.StatusBadRequest},
		{"an Android build", `"type":"WORKLOAD_TYPE_ANDROID_BUILD",` + android, http.StatusBadRequest},
		{"an Android build that says it is a container", `"type":"WORKLOAD_TYPE_DOCKER",` + android, http.StatusBadRequest},
		{"an Android build without its payload", `"type":"WORKLOAD_TYPE_ANDROID_BUILD"`, http.StatusBadRequest},
		{"a container", `"type":"WORKLOAD_TYPE_DOCKER","docker":{"image":"example.org/x"}`, http.StatusCreated},
		{"bandwidth", `"type":"WORKLOAD_TYPE_BANDWIDTH","bandwidth":{"targetUrl":"https://example.org/"}`, http.StatusCreated},
		{"GPU", `"type":"WORKLOAD_TYPE_GPU","gpu":{"image":"example.org/x"}`, http.StatusCreated},
	} {
		got = nil
		w := httptest.NewRecorder()
		api.SubmitWorkload(w, withAuth(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(
			`{"workload":{"workspaceId":{"value":"`+uuid.NewString()+`"},`+c.workload+`}}`))))
		if refused := c.want == http.StatusBadRequest; w.Code != c.want || (got == nil) != refused ||
			strings.Contains(w.Body.String(), "/v1/builds") != refused {
			t.Errorf("%s: %d %s, forwarded %v", c.what, w.Code, w.Body, got)
		}
	}
}

func TestUpdateProviderSchedule_OnlyOwnProvider(t *testing.T) {
	own, updated := uuid.NewString(), ""
	api := newAPI(t, &clients.Set{
		ProvidersRegistration: &mockRegistration{
			listProviders: func(_ context.Context, r *providersv1.ListProvidersRequest) (*providersv1.ListProvidersResponse, error) {
				if r.GetOwnerUserId().GetValue() != fakeUserID {
					t.Errorf("asked for the providers of %q", r.GetOwnerUserId().GetValue())
				}
				return &providersv1.ListProvidersResponse{Providers: []*providersv1.Provider{{Id: &commonv1.UUID{Value: own}}}}, nil
			},
		},
		ProvidersScheduling: &mockScheduling{
			updateConfig: func(_ context.Context, r *providersv1.UpdateSchedulingConfigRequest) (*providersv1.UpdateSchedulingConfigResponse, error) {
				updated = r.GetConfig().GetProviderId().GetValue()
				return &providersv1.UpdateSchedulingConfigResponse{Config: r.Config}, nil
			},
		},
	})
	for _, c := range []struct {
		what, config string
		want         int
	}{
		{"another user's provider", `{"providerId":{"value":"` + uuid.NewString() + `"}}`, http.StatusForbidden},
		{"no provider", `{"caps":{"bandwidthCapGbPerMonth":1}}`, http.StatusBadRequest},
		{"own provider", `{"providerId":{"value":"` + own + `"}}`, http.StatusOK},
	} {
		updated = ""
		w := httptest.NewRecorder()
		api.UpdateProviderSchedule(w, withAuth(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"config":`+c.config+`}`))))
		if w.Code != c.want || (updated == own) != (c.want == http.StatusOK) || (updated != "" && updated != own) {
			t.Errorf("%s: %d %s, updated %q", c.what, w.Code, w.Body, updated)
		}
	}
}

// billing-svc returns an off-ramp request to whoever knows its id.
func TestGetOffRampStatus_OnlyOwnRequest(t *testing.T) {
	owner, asked := fakeUserID, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		writeJSON(w, http.StatusOK, map[string]string{"user_id": owner, "wallet_address": "the-wallet"})
	}))
	defer srv.Close()
	api := newAPI(t, &clients.Set{})
	api.OffRamp = NewOffRampProxy(srv.URL, nil)
	get := func(id string) *httptest.ResponseRecorder {
		rc := chi.NewRouteContext()
		rc.URLParams.Add("requestID", id)
		r := withAuth(httptest.NewRequest(http.MethodGet, "/", nil))
		w := httptest.NewRecorder()
		api.GetOffRampStatus(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc)))
		return w
	}
	id := uuid.NewString()
	if w := get(id); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "the-wallet") || asked != "/v1/offramp/status/"+id {
		t.Errorf("own request: %d %s, asked for %s", w.Code, w.Body, asked)
	}
	owner = uuid.NewString()
	if w := get(id); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "the-wallet") {
		t.Errorf("another user's request: %d %s", w.Code, w.Body)
	}
	if w := get("../providers"); w.Code != http.StatusBadRequest {
		t.Errorf("an id that is none: %d %s", w.Code, w.Body)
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
