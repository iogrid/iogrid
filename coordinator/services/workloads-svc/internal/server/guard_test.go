package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
	"google.golang.org/protobuf/reflect/protoreflect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

const (
	svcToken = "test-service-token"
	dspToken = "test-dispatch-token"
	provA    = "11111111-1111-4111-8111-111111111111"
	provB    = "22222222-2222-4222-8222-222222222222"
	workA    = "aaaaaaaa-0000-4000-8000-00000000000a"
	workB    = "bbbbbbbb-0000-4000-8000-00000000000b"
	attA     = "aaaaaaaa-1111-4111-8111-00000000000a"
	attB     = "bbbbbbbb-1111-4111-8111-00000000000b"
)

// lockedForwarder is recordingForwarder for use from the server's goroutines.
type lockedForwarder struct {
	mu sync.Mutex
	recordingForwarder
}

func (f *lockedForwarder) ForwardStatus(ctx context.Context, b, p, s, n string, c int32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.recordingForwarder.ForwardStatus(ctx, b, p, s, n, c)
}

func (f *lockedForwarder) forwarded() []fwdCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fwdCall(nil), f.calls...)
}

type guarded struct {
	url          string
	store        store.Store
	fwd          *lockedForwarder
	credA, credB string
}

// startGuarded runs the service with one build assigned to each of two paired
// providers.
func startGuarded(t *testing.T, serviceToken string) guarded {
	t.Helper()
	g := guarded{store: store.NewInMemory(), fwd: &lockedForwarder{}}
	ctx, keys := context.Background(), map[string][]byte{}
	for _, p := range []struct{ id, work, att, build string }{
		{provA, workA, attA, "build-a"}, {provB, workB, attB, "build-b"},
	} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if keys[p.id], err = x509.MarshalPKIXPublicKey(&key.PublicKey); err != nil {
			t.Fatal(err)
		}
		cred, err := providerauth.Token(p.id, key)
		if err != nil {
			t.Fatal(err)
		}
		if p.id == provA {
			g.credA = cred
		} else {
			g.credB = cred
		}
		if err := g.store.CreateWorkload(ctx, &store.Workload{
			ID: p.work, Type: store.TypeIOSBuild, Status: store.StatusDispatched, Labels: map[string]string{"build_id": p.build},
			IOSBuild: &store.IOSBuildSpec{RepoURL: "https://example.org/" + p.build + ".git", BuildCommand: "make"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.store.CreateAssignment(ctx, &store.Assignment{
			ID: p.att, WorkloadID: p.work, ProviderID: p.id, LatestStatus: store.StatusDispatched,
		}); err != nil {
			t.Fatal(err)
		}
	}
	r := chi.NewRouter()
	MountGuarded(Deps{Store: g.store, Dispatcher: dispatcher.New(g.store, nil), BuildGateway: g.fwd}, serviceToken, dspToken,
		func(_ context.Context, id string) ([]byte, error) {
			if k, ok := keys[id]; ok {
				return k, nil
			}
			return nil, providerauth.ErrInvalid
		})(r)
	srv := httptest.NewServer(h2c.NewHandler(r, &http2.Server{}))
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

func (g guarded) call(t *testing.T, method, path, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, g.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (g guarded) status(t *testing.T, workload string) store.Status {
	t.Helper()
	w, err := g.store.GetWorkload(context.Background(), workload)
	if err != nil {
		t.Fatal(err)
	}
	return w.Status
}

// Every RPC of the service, including ones added later, refuses a caller from
// outside; the Dispatch stream alone takes a provider's credential.
func TestGuard_RPCsRefuseOutsiders(t *testing.T) {
	g, noToken := startGuarded(t, svcToken), startGuarded(t, "")
	n := 0
	for _, file := range []protoreflect.FileDescriptor{
		workloadsv1.File_iogrid_workloads_v1_submit_proto, workloadsv1.File_iogrid_workloads_v1_dispatch_proto,
	} {
		svc := file.Services().Get(0)
		for j := 0; j < svc.Methods().Len(); j++ {
			n++
			path := "/" + string(svc.FullName()) + "/" + string(svc.Methods().Get(j).Name())
			for who, tok := range map[string]string{"nobody": "", "a wrong token": "wrong"} {
				if code, _ := g.call(t, http.MethodPost, path, tok, "{}"); code != http.StatusUnauthorized {
					t.Errorf("%s by %s: %d, want 401", path, who, code)
				}
			}
			if path == workloadsv1connect.WorkloadDispatchServiceDispatchProcedure {
				continue
			}
			if code, _ := g.call(t, http.MethodPost, path, g.credA, "{}"); code != http.StatusUnauthorized {
				t.Errorf("%s with a provider's credential: %d, want 401", path, code)
			}
			if code, _ := g.call(t, http.MethodPost, path, svcToken, "{}"); code == http.StatusUnauthorized || code == http.StatusForbidden {
				t.Errorf("%s with the service token: %d", path, code)
			}
			if code, _ := noToken.call(t, http.MethodPost, path, svcToken, "{}"); code != http.StatusServiceUnavailable {
				t.Errorf("%s on a service without a token: %d, want 503", path, code)
			}
		}
	}
	if n != 8 {
		t.Fatalf("%d methods checked, want 8", n)
	}

	// The reviewers' case: a stranger cancels somebody's build.
	const cancel = workloadsv1connect.WorkloadSubmissionServiceCancelWorkloadProcedure
	body := `{"id":{"value":"` + workA + `"}}`
	if code, _ := g.call(t, http.MethodPost, cancel, "", body); code != http.StatusUnauthorized || g.status(t, workA) != store.StatusDispatched {
		t.Errorf("anonymous cancel: %d, build is %s", code, g.status(t, workA))
	}
	if code, b := g.call(t, http.MethodPost, cancel, svcToken, body); code != http.StatusOK || g.status(t, workA) != store.StatusCancelled {
		t.Errorf("cancel by a coordinator service: %d %s, build is %s", code, b, g.status(t, workA))
	}
}

// A provider's result goes to the build named in the workload's build_id label,
// so only build-gateway may submit a workload with one.
func TestGuard_BuildLabelOnlyFromBuildGateway(t *testing.T) {
	g := startGuarded(t, svcToken)
	client := workloadsv1connect.NewWorkloadSubmissionServiceClient(http.DefaultClient, g.url)
	for _, c := range []struct {
		what, dispatchToken string
		labels              map[string]string
		want                connect.Code // 0: accepted
	}{
		{"another service, victim's build", "", map[string]string{"build_id": "build-b"}, connect.CodePermissionDenied},
		{"wrong dispatch token", "wrong", map[string]string{"build_id": "build-b"}, connect.CodePermissionDenied},
		{"another service, empty label", "", map[string]string{"build_id": ""}, connect.CodePermissionDenied},
		{"another service, other labels", "", map[string]string{"destination_country": "DE"}, 0},
		{"build-gateway", dspToken, map[string]string{"build_id": "build-c"}, 0},
	} {
		req := connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: &workloadsv1.Workload{
			Type: commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD, Labels: c.labels,
			Payload: &workloadsv1.Workload_IosBuild{IosBuild: &workloadsv1.IosBuildRequest{RepoUrl: "https://example.org/x.git", BuildCommand: "true"}},
		}})
		req.Header().Set("Authorization", "Bearer "+svcToken)
		req.Header().Set("X-Iogrid-Dispatch-Token", c.dispatchToken)
		_, err := client.SubmitWorkload(context.Background(), req)
		if (c.want == 0 && err != nil) || (c.want != 0 && connect.CodeOf(err) != c.want) {
			t.Errorf("%s: %v, want code %v", c.what, err, c.want)
		}
	}
	all, _, err := g.store.ListWorkloads(context.Background(), store.ListOptions{PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 { // two of startGuarded, two accepted here
		t.Errorf("%d workloads stored, want 4", len(all))
	}
}

// The payout path: a final build status counts only from the provider that
// holds the build.
func TestGuard_PollRoutes(t *testing.T) {
	g := startGuarded(t, svcToken)
	const (
		listA  = "/v1/providers/" + provA + "/assigned-workloads"
		doneA  = listA + "/" + attA + "/status"
		logsA  = listA + "/" + attA + "/logs"
		srcA   = listA + "/" + attA + "/source"
		resA   = listA + "/" + attA + "/artifacts/App.ipa"
		doneBA = "/v1/providers/" + provA + "/assigned-workloads/" + attB + "/status"
		ok     = `{"status":"succeeded","exit_code":0}`
		line   = `{"stream":"stdout","text":"x"}`
	)
	for _, c := range []struct {
		what, method, path, cred, body string
		want                           int
	}{
		{"list by nobody", "GET", listA, "", "", 401},
		{"list by another provider", "GET", listA, g.credB, "", 403},
		{"list with the service token", "GET", listA, svcToken, "", 401},
		{"status by nobody", "POST", doneA, "", ok, 401},
		{"status by another provider", "POST", doneA, g.credB, ok, 403},
		{"status of another provider's build under the own id", "POST", doneBA, g.credA, ok, 403},
		{"logs by nobody", "POST", logsA, "", line, 401},
		{"logs by another provider", "POST", logsA, g.credB, line, 403},
		{"source by nobody", "GET", srcA, "", "", 401},
		{"source by another provider", "GET", srcA, g.credB, "", 403},
		{"source of another provider's build under the own id", "GET", listA + "/" + attB + "/source", g.credA, "", 403},
		{"result by nobody", "PUT", resA, "", "x", 401},
		{"result by another provider", "PUT", resA, g.credB, "x", 403},
		{"result of another provider's build under the own id", "PUT", listA + "/" + attB + "/artifacts/App.ipa", g.credA, "x", 403},
		{"escaped slash in the path", "GET", "/v1/providers/" + provA + "%2F" + provB + "/assigned-workloads", g.credA, "", 400},
	} {
		if code, body := g.call(t, c.method, c.path, c.cred, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", c.what, code, body, c.want)
		}
	}
	if n := len(g.fwd.forwarded()); n != 0 || len(g.fwd.logCalls) != 0 || g.status(t, workA) != store.StatusDispatched || g.status(t, workB) != store.StatusDispatched {
		t.Fatalf("refused calls had an effect: %d statuses, %d logs forwarded, builds %s and %s",
			n, len(g.fwd.logCalls), g.status(t, workA), g.status(t, workB))
	}

	if code, body := g.call(t, "GET", listA+"?protocol=2", g.credA, ""); code != 200 || !strings.Contains(body, attA) || strings.Contains(body, attB) {
		t.Errorf("own list: %d %s", code, body)
	}
	if code, body := g.call(t, "POST", logsA, g.credA, line); code != 202 {
		t.Errorf("own logs: %d %s", code, body)
	}
	if code, body := g.call(t, "GET", srcA, g.credA, ""); code != 200 || body != "GET build-a/source round 0: " {
		t.Errorf("own source: %d %s", code, body)
	}
	if code, body := g.call(t, "PUT", resA, g.credA, "the app"); code != 200 || body != "PUT build-a/artifacts/App.ipa round 0: the app" {
		t.Errorf("own result: %d %s", code, body)
	}
	if code, body := g.call(t, "POST", doneA, g.credA, ok); code != 200 {
		t.Errorf("own status: %d %s", code, body)
	}
	for what, c := range map[string][3]string{"log": {"POST", logsA, line}, "source": {"GET", srcA, ""}, "result": {"PUT", resA, "x"}} {
		if code, body := g.call(t, c[0], c[1], g.credA, c[2]); code != 409 {
			t.Errorf("%s after the end: %d %s, want 409", what, code, body)
		}
	}
	if got := g.fwd.forwarded(); len(got) != 1 || got[0].buildID != "build-a" || got[0].providerID != provA || got[0].status != "succeeded" {
		t.Errorf("forwarded %+v", got)
	}
}

func TestGuard_DispatchStream(t *testing.T) {
	g := startGuarded(t, svcToken)
	client := workloadsv1connect.NewWorkloadDispatchServiceClient(&http.Client{Transport: &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}, g.url, connect.WithGRPC()) // the daemon speaks gRPC
	uid := func(v string) *commonv1.UUID { return &commonv1.UUID{Value: v} }

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	open := func(cred, id string) (*connect.BidiStreamForClient[workloadsv1.DispatchFrame, workloadsv1.DispatchFrame], error) {
		s := client.Dispatch(ctx)
		if cred != "" {
			s.RequestHeader().Set("Authorization", "Bearer "+cred)
		}
		_ = s.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_DaemonHello{
			DaemonHello: &workloadsv1.DaemonHello{ProviderId: uid(id), EligibleTypes: []commonv1.WorkloadType{commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD}},
		}})
		_, err := s.Receive() // the coordinator's hello
		return s, err
	}
	if _, err := open("", provA); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("stream without a credential: %v", err)
	}
	if _, err := open(g.credA, provB); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("A says it is B: %v", err)
	}
	s, err := open(g.credA, provA)
	if err != nil {
		t.Fatalf("own stream: %v", err)
	}
	update := func(work, att string) *workloadsv1.DispatchFrame {
		return &workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_Update{Update: &workloadsv1.WorkloadStatusUpdate{
			WorkloadId: uid(work), AttemptId: uid(att), Status: workloadsv1.WorkloadStatus_WORKLOAD_STATUS_SUCCEEDED,
		}}}
	}
	for _, f := range []*workloadsv1.DispatchFrame{
		update(workB, attB), // B's build
		update(workB, attA), // B's build, own attempt
		update(workB, ""),   // B's build, no attempt named
		update(workA, attA), // its own
	} {
		if err := s.Send(f); err != nil {
			t.Fatal(err)
		}
	}
	// Frames are handled in order: once the last one is in, all are.
	for g.status(t, workA) != store.StatusSucceeded || len(g.fwd.forwarded()) == 0 {
		if ctx.Err() != nil {
			t.Fatal("the provider's own update did not arrive")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := g.status(t, workB); st != store.StatusDispatched {
		t.Errorf("A set B's build to %s", st)
	}
	if got := g.fwd.forwarded(); len(got) != 1 || got[0].buildID != "build-a" {
		t.Errorf("forwarded %+v, want only build-a", got)
	}
	_ = s.CloseRequest()
}
