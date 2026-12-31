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
	"sync/atomic"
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
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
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
	disp         *dispatcher.D
	fwd          *lockedForwarder
	credA, credB string
	// cached: the key of a removed machine counts for a minute more, as in providerauth.RemoteKeys.
	cached *atomic.Bool
	// newKey: provA was set up again. The key from before is in the cache still.
	newKey *atomic.Bool
}

// startGuarded runs the service with one build assigned to each of two paired
// providers.
func startGuarded(t *testing.T, serviceToken string, before ...func(http.Handler) http.Handler) guarded {
	t.Helper()
	g := guarded{store: store.NewInMemory(), fwd: &lockedForwarder{}, cached: &atomic.Bool{}, newKey: &atomic.Bool{}}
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
	g.disp = dispatcher.New(g.store, nil)
	r := chi.NewRouter()
	r.Use(before...)
	r.Use(sharedserver.BodySize(LargerBodies))
	MountGuarded(Deps{Store: g.store, Dispatcher: g.disp, BuildGateway: g.fwd}, serviceToken, dspToken,
		func(ctx context.Context, id string) ([]byte, error) {
			k, ok := keys[id]
			switch {
			case !ok:
				return nil, providerauth.ErrInvalid
			case g.newKey.Load() && id == provA && providerauth.WantsNewest(ctx):
				return keys[provB], nil
			case g.disp.Removed(ctx, id) && !g.cached.Load():
				return nil, &providerauth.RemovedError{Key: k}
			}
			return k, nil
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

// An iOS build has one door, build-gateway (POST /v1/builds): from everybody
// else it is refused and reaches no Mac. So is the build_id label on any
// workload: a provider's result goes to the build named in it.
func TestGuard_BuildsOnlyFromBuildGateway(t *testing.T) {
	g := startGuarded(t, svcToken)
	onTheMac := func() (got []string) {
		t.Helper()
		_, builds, err := g.disp.Poll(context.Background(), store.Mac{ProviderID: "mac", Protocol: 2, MaxBuilds: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range builds {
			got = append(got, b.Build.ID)
		}
		return got
	}
	client := workloadsv1connect.NewWorkloadSubmissionServiceClient(http.DefaultClient, g.url)
	const (
		ios       = commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD
		android   = commonv1.WorkloadType_WORKLOAD_TYPE_ANDROID_BUILD
		docker    = commonv1.WorkloadType_WORKLOAD_TYPE_DOCKER
		bandwidth = commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH
	)
	build := &workloadsv1.Workload_IosBuild{IosBuild: &workloadsv1.IosBuildRequest{RepoUrl: "https://example.org/x.git", BuildCommand: "true"}}
	apk := &workloadsv1.Workload_AndroidBuild{AndroidBuild: &workloadsv1.AndroidBuildRequest{
		Source: workloadsv1.BuildSource_BUILD_SOURCE_GIT, RepoUrl: "https://example.org/x.git", BuildCommand: "true",
		Image: "iogrid-android:1", Cpu: 4, MemoryMib: 4096, TimeoutSecs: 600, AnyOwner: true}}
	image := &workloadsv1.Workload_Docker{Docker: &workloadsv1.DockerRequest{Image: "example.org/x"}}
	proxy := &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{TargetUrl: "https://example.org/"}}
	for _, c := range []struct {
		what, dispatchToken string
		workload            *workloadsv1.Workload
		refused             string // what the refusal names; "": accepted
	}{
		{"an iOS build", "", &workloadsv1.Workload{Type: ios, Payload: build}, "only through build-gateway"},
		{"an iOS build with a wrong dispatch token", "wrong", &workloadsv1.Workload{Type: ios, Payload: build}, "only through build-gateway"},
		{"an iOS build that says it is a container", "", &workloadsv1.Workload{Type: docker, Payload: build}, "only through build-gateway"},
		{"an iOS build without its payload", "", &workloadsv1.Workload{Type: ios, Payload: image}, "only through build-gateway"},
		{"an Android build", "", &workloadsv1.Workload{Type: android, Payload: apk}, "only through build-gateway"},
		{"an Android build with a wrong dispatch token", "wrong", &workloadsv1.Workload{Type: android, Payload: apk}, "only through build-gateway"},
		{"an Android build that says it is a container", "", &workloadsv1.Workload{Type: docker, Payload: apk}, "only through build-gateway"},
		{"an Android build without its payload", "", &workloadsv1.Workload{Type: android, Payload: image}, "only through build-gateway"},
		{"a victim's build", "", &workloadsv1.Workload{Type: docker, Payload: image, Labels: map[string]string{"build_id": "build-b"}}, "build_id"},
		{"an empty build_id", "", &workloadsv1.Workload{Type: docker, Payload: image, Labels: map[string]string{"build_id": ""}}, "build_id"},
		{"bandwidth", "", &workloadsv1.Workload{Type: bandwidth, Payload: proxy, Labels: map[string]string{"destination_country": "DE"}}, ""},
	} {
		_, err := submit(client, c.dispatchToken, c.workload)
		if c.refused == "" && err != nil {
			t.Errorf("%s: %v, want it accepted", c.what, err)
		}
		if c.refused != "" && (connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), c.refused)) {
			t.Errorf("%s: %v, want a refusal that names %s", c.what, err, c.refused)
		}
	}
	if got := onTheMac(); len(got) != 0 {
		t.Errorf("the Mac got %v from somebody else than build-gateway", got)
	}
	resp, err := submit(client, dspToken, &workloadsv1.Workload{Type: ios, Payload: build, Labels: map[string]string{"build_id": "build-c"}})
	if err != nil {
		t.Fatalf("build-gateway: %v", err)
	}
	if id, got := resp.Msg.GetWorkload().GetId().GetValue(), onTheMac(); len(got) != 1 || got[0] != id {
		t.Errorf("the Mac got %v, want build-gateway's %s", got, id)
	}
	all, _, err := g.store.ListWorkloads(context.Background(), store.ListOptions{PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 { // two of startGuarded, two accepted here
		t.Errorf("%d workloads stored, want 4", len(all))
	}
}

func submit(client workloadsv1connect.WorkloadSubmissionServiceClient, dispatchToken string, w *workloadsv1.Workload) (*connect.Response[workloadsv1.SubmitWorkloadResponse], error) {
	req := connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: w})
	req.Header().Set("Authorization", "Bearer "+svcToken)
	req.Header().Set("X-Iogrid-Dispatch-Token", dispatchToken)
	return client.SubmitWorkload(context.Background(), req)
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
		saysA  = listA + "/" + attA + "/statement"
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
		{"statement by nobody", "PUT", saysA, "", "{}", 401},
		{"statement by another provider", "PUT", saysA, g.credB, "{}", 403},
		{"statement about another provider's build under the own id", "PUT", listA + "/" + attB + "/statement", g.credA, "{}", 403},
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
	if code, body := g.call(t, "PUT", saysA, g.credA, "{}"); code != 200 || body != "PUT build-a/statement round 0: {}" {
		t.Errorf("own statement: %d %s", code, body)
	}
	if code, body := g.call(t, "POST", doneA, g.credA, ok); code != 200 {
		t.Errorf("own status: %d %s", code, body)
	}
	for what, c := range map[string][3]string{"log": {"POST", logsA, line}, "source": {"GET", srcA, ""}, "result": {"PUT", resA, "x"}, "statement": {"PUT", saysA, "{}"}} {
		if code, body := g.call(t, c[0], c[1], g.credA, c[2]); code != 409 {
			t.Errorf("%s after the end: %d %s, want 409", what, code, body)
		}
	}
	if got := g.fwd.forwarded(); len(got) != 1 || got[0].buildID != "build-a" || got[0].providerID != provA || got[0].status != "succeeded" {
		t.Errorf("forwarded %+v", got)
	}
}

func TestGuard_LargeMessage(t *testing.T) {
	g := startGuarded(t, svcToken)
	body := "{" + strings.Repeat(" ", 5<<20) + "}" // no fault but its length
	// One of each service that LargerBodies names.
	for _, path := range []string{
		workloadsv1connect.WorkloadSubmissionServiceListWorkloadsProcedure,
		workloadsv1connect.WorkloadDispatchServiceGetAssignmentProcedure,
	} {
		code, got := g.call(t, "POST", path, svcToken, body)
		if code != http.StatusTooManyRequests || !strings.Contains(got, "resource_exhausted") {
			t.Errorf("%s: %d %.200s", path, code, got)
		}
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

	// The machine is set up again, and nothing but the key says so: a cache has let the stream in after that.
	home := g.disp.ConnectionByProviderID(provA)
	if home == nil || !g.disp.Check(ctx, home) {
		t.Fatalf("its stream ends too early: %v", home)
	}
	g.newKey.Store(true)
	if g.disp.Check(ctx, home) || g.disp.ConnectionByProviderID(provA) != nil {
		t.Fatal("the stream of the program from before stays open")
	}
	for err = nil; err == nil; {
		_, err = s.Receive()
	}
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("what it hears: %v", err)
	}
	_ = s.CloseRequest()
}
