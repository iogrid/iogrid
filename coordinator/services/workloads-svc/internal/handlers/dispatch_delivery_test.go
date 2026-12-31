package handlers

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// h2cClient returns an HTTP client that speaks cleartext HTTP/2 (h2c) —
// the same scheme the dispatch IngressRoute uses (scheme: h2c) and the
// daemon's tonic channel negotiates. Connect's bidi streaming requires
// HTTP/2; this lets the test exercise the real server-push path.
func h2cClient() *http.Client {
	return &http.Client{
		Transport: &http2.Transport{
			AllowHTTP: true,
			DialTLSContext: func(_ context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
				return net.Dial(network, addr)
			},
		},
	}
}

// TestDispatch_ServerPushesAssignmentToConnectedDaemon is the in-cluster
// half of the #705 bisect: it stands up the REAL connect-go
// WorkloadDispatchService handler on an h2c httptest server (NO Traefik
// edge), connects a client bidi stream as a daemon advertising BANDWIDTH,
// then submits a BANDWIDTH workload from a different goroutine and
// asserts the client receives the WorkloadAssignment frame. (iOS builds are
// not pushed: Macs fetch them.)
//
// This is the exact server→client push that fails for a REMOTE daemon
// through the mothership edge (#705): CoordinatorHello (sent inline at
// stream open) arrives, but the later Assignment (pushed from the
// dispatcher goroutine via conn.Send → stream.Send) does not. If THIS
// test passes, the connect-go server delivers cross-goroutine pushes
// correctly and the bug is the edge; if it fails, the bug is in
// workloads-svc and this test pins the fix.
func TestDispatch_ServerPushesAssignmentToConnectedDaemon(t *testing.T) {
	st := store.NewInMemory()
	d := dispatcher.New(st, nil)
	dh := NewDispatchHandler(st, d, nil) // nil Log → slog.Default()
	sub := NewSubmissionHandler(st, d, nil)

	mux := http.NewServeMux()
	path, handler := workloadsv1connect.NewWorkloadDispatchServiceHandler(dh)
	mux.Handle(path, handler)
	// Serve h2c (cleartext HTTP/2) so the bidi stream's server-push works —
	// matches the dispatch IngressRoute's scheme:h2c.
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	defer srv.Close()

	providerID := "c0138910-9f41-4a05-972f-c6915760e0f0"
	client := workloadsv1connect.NewWorkloadDispatchServiceClient(h2cClient(), srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stream := client.Dispatch(ctx)
	// 1. Send DaemonHello advertising BANDWIDTH.
	if err := stream.Send(&workloadsv1.DispatchFrame{
		Frame: &workloadsv1.DispatchFrame_DaemonHello{DaemonHello: &workloadsv1.DaemonHello{
			ProviderId: &commonv1.UUID{Value: providerID},
			EligibleTypes: []commonv1.WorkloadType{
				commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
			},
			MaxConcurrent: 4,
		}},
	}); err != nil {
		t.Fatalf("send DaemonHello: %v", err)
	}

	// 2. First server→client frame is CoordinatorHello (sent inline at
	//    stream open) — this always arrives, even through the edge.
	first, err := stream.Receive()
	if err != nil {
		t.Fatalf("receive CoordinatorHello: %v", err)
	}
	if first.GetCoordinatorHello() == nil {
		t.Fatalf("first frame = %T, want CoordinatorHello", first.GetFrame())
	}

	// 3. Submit a BANDWIDTH workload from a separate goroutine. The
	//    submission handler's TryAssign places it on our connected daemon
	//    and pushes the Assignment via conn.Send → stream.Send — the
	//    cross-goroutine server push under test. Retry briefly: Register()
	//    runs just after CoordinatorHello is sent, so the connection may
	//    not be in the dispatcher's map for the first submit.
	submitErr := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			resp, err := sub.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{
				Workload: &workloadsv1.Workload{
					WorkspaceId: &commonv1.UUID{Value: "11111111-1111-1111-1111-111111111111"},
					Type:        commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
					Payload:     &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{TargetUrl: "https://example.org/"}},
				},
			}))
			if err != nil {
				submitErr <- err
				return
			}
			if resp.Msg.GetWorkload().GetStatus() == "dispatched" || time.Now().After(deadline) {
				submitErr <- nil
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()

	// 4. Receive the next server→client frame and assert it's the
	//    Assignment. This is what does NOT arrive through the edge (#705).
	type recvResult struct {
		f   *workloadsv1.DispatchFrame
		err error
	}
	recvCh := make(chan recvResult, 1)
	go func() {
		f, err := stream.Receive()
		recvCh <- recvResult{f, err}
	}()

	select {
	case r := <-recvCh:
		if r.err != nil {
			t.Fatalf("receive Assignment: %v", r.err)
		}
		asn := r.f.GetAssignment()
		if asn == nil {
			t.Fatalf("pushed frame = %T, want WorkloadAssignment", r.f.GetFrame())
		}
		if asn.GetWorkload().GetType() != commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH {
			t.Errorf("assignment workload type = %v, want BANDWIDTH", asn.GetWorkload().GetType())
		}
		if asn.GetAttemptId().GetValue() == "" {
			t.Error("assignment missing attempt_id")
		}
	case <-time.After(8 * time.Second):
		if e := <-submitErr; e != nil {
			t.Fatalf("submit errored before push: %v", e)
		}
		t.Fatal("TIMED OUT waiting for the Assignment server-push — the connect-go " +
			"server did NOT deliver a cross-goroutine push (this would mean #705 is " +
			"an app-layer bug, not the edge)")
	}
}

// The daemon asks for its home's address again when two pings are missing.
func TestDispatch_PingsAnIdleDaemonEveryFiveSeconds(t *testing.T) {
	st := store.NewInMemory()
	dh := NewDispatchHandler(st, dispatcher.New(st, nil), nil)
	mux := http.NewServeMux()
	mux.Handle(workloadsv1connect.NewWorkloadDispatchServiceHandler(dh))
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := workloadsv1connect.NewWorkloadDispatchServiceClient(h2cClient(), srv.URL).Dispatch(ctx)
	if err := stream.Send(&workloadsv1.DispatchFrame{
		Frame: &workloadsv1.DispatchFrame_DaemonHello{DaemonHello: &workloadsv1.DaemonHello{
			ProviderId: &commonv1.UUID{Value: "c0138910-9f41-4a05-972f-c6915760e0f0"},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	frames := make(chan *workloadsv1.DispatchFrame)
	go func() {
		for {
			f, err := stream.Receive()
			if err != nil {
				return
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	next := func(within time.Duration) *workloadsv1.DispatchFrame {
		select {
		case f := <-frames:
			return f
		case <-time.After(within):
			t.Fatalf("no frame within %v", within)
			return nil
		}
	}
	if f := next(5 * time.Second); f.GetCoordinatorHello() == nil {
		t.Fatalf("got %v; want the hello", f)
	}
	if f := next(5500 * time.Millisecond); f.GetPing() == nil {
		t.Fatalf("got %v; want a ping", f)
	}
}

// A home is offered for the proxy only while its daemon says so.
func TestDispatch_AnotherHelloChangesTheOffer(t *testing.T) {
	const free, limited = "c0138910-9f41-4a05-972f-c6915760e0f0", "c0138910-9f41-4a05-972f-c6915760e0f1"
	d := dispatcher.New(store.NewInMemory(), nil)
	d.Limit = func(_ context.Context, id string) (providerauth.Limit, error) {
		if id == limited {
			return providerauth.Limit{providerauth.KindIOSBuild}, nil
		}
		return nil, nil
	}
	mux := http.NewServeMux()
	mux.Handle(workloadsv1connect.NewWorkloadDispatchServiceHandler(NewDispatchHandler(d.Store, d, nil)))
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := workloadsv1connect.NewWorkloadDispatchServiceClient(h2cClient(), srv.URL)
	stream, provider := client.Dispatch(ctx), free
	hello := func(types ...commonv1.WorkloadType) {
		t.Helper()
		if err := stream.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_DaemonHello{
			DaemonHello: &workloadsv1.DaemonHello{
				ProviderId:    &commonv1.UUID{Value: provider},
				EligibleTypes: types,
			},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	offered := func(want bool) {
		t.Helper()
		for ctx.Err() == nil {
			snaps := d.SnapshotAll()
			if len(snaps) == 1 && slices.Contains(snaps[0].SupportedTypes, store.TypeBandwidth) == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("bandwidth on offer: want %v, have %+v", want, d.SnapshotAll())
	}
	hello()
	offered(false)
	hello(commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH)
	offered(true)
	hello()
	offered(false)

	// One that was paired for builds for the iPhone alone, whatever it says and however often.
	d.Drop(d.ConnectionByProviderID(free))
	stream, provider = client.Dispatch(ctx), limited
	only := func(want ...string) {
		t.Helper()
		for ctx.Err() == nil {
			snaps := d.SnapshotAll()
			if len(snaps) == 1 && slices.Contains(snaps[0].SupportedTypes, store.TypeBandwidth) {
				t.Fatalf("a limited one is offered as %+v", snaps)
			}
			if len(snaps) == 1 && slices.Equal(snaps[0].SupportedTypes, want) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("want %v, have %+v", want, d.SnapshotAll())
	}
	hello(commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH, commonv1.WorkloadType_WORKLOAD_TYPE_DOCKER)
	only()
	hello(commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH, commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD)
	only(store.TypeIOSBuild)
}

// The log names the address our proxy saw, not one the client invents.
func TestDispatch_LogsOneClientForInventedAddresses(t *testing.T) {
	var log bytes.Buffer // slog writes one line at a time; read after the server is closed
	st := store.NewInMemory()
	mux := http.NewServeMux()
	mux.Handle(workloadsv1connect.NewWorkloadDispatchServiceHandler(
		NewDispatchHandler(st, dispatcher.New(st, nil), slog.New(slog.NewTextHandler(&log, nil)))))
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	client := workloadsv1connect.NewWorkloadDispatchServiceClient(h2cClient(), srv.URL)
	for i := range 10 {
		stream := client.Dispatch(context.Background())
		stream.RequestHeader().Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d, 203.0.113.7", i))
		_ = stream.Send(&workloadsv1.DispatchFrame{})
		_ = stream.CloseRequest()
		_, _ = stream.Receive()
		_ = stream.CloseResponse()
	}
	srv.Close()
	if n := strings.Count(log.String(), `msg="dispatch stream opened" remote_addr=203.0.113.7 `); n != 10 {
		t.Fatalf("%d of 10 streams logged as 203.0.113.7:\n%s", n, log.String())
	}
}

// panicStore has a fault that one frame of one daemon brings out.
type panicStore struct{ store.Store }

func (panicStore) GetWorkload(context.Context, string) (*store.Workload, error) { panic("fault") }

// The frames are taken outside the goroutine of the call, where the router's
// Recoverer does not reach. One stream ends then, not the service.
func TestDispatch_AFaultEndsOneStream(t *testing.T) {
	st := panicStore{store.NewInMemory()}
	mux := http.NewServeMux()
	mux.Handle(workloadsv1connect.NewWorkloadDispatchServiceHandler(NewDispatchHandler(st, dispatcher.New(st, nil), nil)))
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := workloadsv1connect.NewWorkloadDispatchServiceClient(h2cClient(), srv.URL).Dispatch(ctx)
	id := &commonv1.UUID{Value: "c0138910-9f41-4a05-972f-c6915760e0f0"}
	for _, f := range []*workloadsv1.DispatchFrame{
		{Frame: &workloadsv1.DispatchFrame_DaemonHello{DaemonHello: &workloadsv1.DaemonHello{ProviderId: id}}},
		{Frame: &workloadsv1.DispatchFrame_Update{Update: &workloadsv1.WorkloadStatusUpdate{WorkloadId: id, AttemptId: id}}},
	} {
		if err := stream.Send(f); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	for err == nil {
		_, err = stream.Receive()
	}
	if connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("the stream ended with %v, want an internal error", err)
	}
}
