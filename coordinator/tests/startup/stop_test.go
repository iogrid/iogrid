//go:build integration

package startup

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"testing"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
)

func TestStop(t *testing.T) {
	w := newWorld(t)
	t.Run("while it starts", func(t *testing.T) { stopWhileItStarts(t, w) })
	t.Run("with an open stream", func(t *testing.T) { stopWithAnOpenStream(t, w) })
}

// NATS takes the connection and never says a word, as behind a broken network:
// the start of a service then takes seconds.
func stopWhileItStarts(t *testing.T, w *world) {
	for _, s := range table(t.TempDir()) {
		for _, after := range []time.Duration{20 * time.Millisecond, 100 * time.Millisecond, 1500 * time.Millisecond} {
			t.Run(fmt.Sprint(s.name, " after ", after), func(t *testing.T) {
				t.Parallel()
				silent := listen(t, "127.0.0.1:0", func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
				r := find(t, w, s.name, fmt.Sprint("start-", after.Milliseconds()), silent)
				r.start(t, s.name)
				time.Sleep(after)
				_ = r.cmd.Process.Signal(syscall.SIGTERM)
				select {
				case <-r.exited: // how is not the point: it may not have got to the signal handler
				case <-time.After(20 * time.Second):
					t.Fatalf("it goes on:\n%s", &r.out)
				}
			})
		}
	}
}

func authorized[T any](r *run, msg *T) *connectrpc.Request[T] {
	req := connectrpc.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+r.value["IOGRID_SERVICE_TOKEN"])
	return req
}

// Each of these answers until its caller leaves. The caller has to see a proper
// end, and the service must not wait for more than that.
func stopWithAnOpenStream(t *testing.T, w *world) {
	ctx := context.Background()
	for name, follow := range map[string]func(*testing.T, *run) (end func() error){
		"build-gateway": func(t *testing.T, r *run) func() error {
			req, err := http.NewRequest(http.MethodGet, "http://"+r.health+"/v1/builds/"+submitBuild(t, r)+"/logs", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+r.value["BUILD_GATEWAY_STATIC_API_KEY"])
			resp, err := http.DefaultClient.Do(req)
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("no log (%v): %+v", err, resp)
			}
			return func() error {
				_, err := io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				return err
			}
		},
		"providers-svc": func(t *testing.T, r *run) func() error {
			stream, err := providersv1connect.NewDashboardServiceClient(http.DefaultClient, "http://"+r.health).
				StreamAuditEvents(ctx, authorized(r, &providersv1.StreamAuditEventsRequest{ProviderId: &commonv1.UUID{Value: uuid.NewString()}}))
			if err != nil || !stream.Receive() {
				t.Fatalf("no feed: %v", err)
			}
			return func() error {
				for stream.Receive() {
				}
				return stream.Err()
			}
		},
		"workloads-svc": func(t *testing.T, r *run) func() error {
			client := workloadsv1connect.NewWorkloadSubmissionServiceClient(http.DefaultClient, "http://"+r.health)
			workload, err := client.SubmitWorkload(ctx, authorized(r, &workloadsv1.SubmitWorkloadRequest{Workload: &workloadsv1.Workload{
				Type:    commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
				Payload: &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{TargetUrl: "tcp://example.com"}},
			}}))
			if err != nil {
				t.Fatal(err)
			}
			stream, err := client.StreamWorkloadEvents(ctx, authorized(r, &workloadsv1.StreamWorkloadEventsRequest{Id: workload.Msg.GetWorkload().GetId()}))
			if err != nil || !stream.Receive() {
				t.Fatalf("no events: %v", err)
			}
			return func() error {
				for stream.Receive() {
				}
				return stream.Err()
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := find(t, w, name, "stream", freeAddr(t))
			if name == "build-gateway" {
				r.env["BUILD_GATEWAY_STATIC_WORKSPACE"] = uuid.NewString()
			}
			r.start(t, name)
			r.ready(t)
			end := follow(t, r)
			start := time.Now()
			r.stop(t)
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("it took %s to stop", took)
			}
			if err := end(); err != nil {
				t.Errorf("the stream ended with %v", err)
			}
		})
	}
}
