//go:build integration

package startup

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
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
	t.Run("while NATS is away", func(t *testing.T) { stopWhileNATSIsAway(t, w) })
	t.Run("with usage in memory", func(t *testing.T) {
		t.Run("while NATS is away, without Valkey", func(t *testing.T) { t.Parallel(); stopWithoutValkey(t, w) })
		t.Run("while neither NATS nor Valkey says a word", func(t *testing.T) { t.Parallel(); stopInSilence(t, w) })
	})
	// The last one: it changes a setting of the Valkey that all of them use.
	t.Run("while Valkey takes no write", func(t *testing.T) { usageWhileValkeyIsReadOnly(t, w) })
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

// What the relays have carried is paid for, also when proxy-gateway stops while
// NATS is away, or crashes, and whoever sends it then.
func stopWhileNATSIsAway(t *testing.T, w *world) {
	const relayed = 300_000
	for i, how := range []string{"it starts again", "it crashes and another one goes on"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			addr, workspace := freeAddr(t), uuid.NewString()
			billing := find(t, w, "billing-svc", fmt.Sprint("stop", i), addr)
			billing.start(t, "billing-svc")
			billing.ready(t)
			p, address := startPeers(t)
			valkeyAddr := freeAddr(t) // at first Valkey is away too
			proxy, other := findProxy(t, w, "stop", addr, address, workspace), findProxy(t, w, "other", addr, address, workspace)
			valkey := proxy.withValkey(t, valkeyAddr, 9+i)
			other.withValkey(t, valkeyAddr, 9+i)
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("proxy-gateway:\n%s\nthe other one:\n%s", &proxy.out, &other.out)
				}
			})

			want := map[string]string{}
			relay := func() net.Conn {
				id := uuid.NewString()
				p.workload.Store(id)
				c, status := openTunnel(t, proxy, "key", relayed)
				if status != "200" {
					t.Fatalf("the proxy answered %s:\n%s", status, &proxy.out)
				}
				want[id] = fmt.Sprintf("BANDWIDTH %s %s %d 0", workspace, p.provider, relayed)
				return c
			}
			waiting := func() int64 {
				n, err := valkey.HLen(context.Background(), "iogrid:proxy:usage").Result()
				if err != nil {
					t.Fatal(err)
				}
				return n
			}
			proxy.start(t, "proxy-gateway")
			proxy.ready(t)
			_ = relay().Close()
			listen(t, valkeyAddr, func(c net.Conn) {
				v, err := net.Dial("tcp", w.valkey.admin.Options().Addr)
				if err != nil {
					return
				}
				go func() { _, _ = io.Copy(v, c) }()
				_, _ = io.Copy(c, v)
				_ = v.Close()
			})
			eventually(t, "the usage from memory in Valkey", func() bool { return waiting() == 1 })
			_ = relay().Close()
			if i == 0 {
				relay() // stays open: the stop ends it
				start := time.Now()
				proxy.stop(t)
				if took := time.Since(start); took > 10*time.Second {
					t.Errorf("it took %s to stop", took)
				}
			} else {
				other.start(t, "proxy-gateway")
				other.ready(t)
				eventually(t, "the second usage in Valkey", func() bool { return waiting() == 2 })
				_ = proxy.cmd.Process.Kill()
				<-proxy.exited
			}
			if got := waiting(); got != int64(len(want)) {
				t.Errorf("%d events wait in Valkey, want %d", got, len(want))
			}

			openNATS(t, addr)
			if i == 0 {
				proxy.start(t, "proxy-gateway")
				proxy.ready(t)
				other = proxy
			}
			usageArrives(t, billing, want)
			eventually(t, "Valkey to be empty", func() bool { return waiting() == 0 })
			other.stop(t)
			billing.stop(t)
		})
	}
}

// Then the usage is only in memory, and the stop gives NATS a little time.
func stopWithoutValkey(t *testing.T, w *world) {
	addr, workspace := freeAddr(t), uuid.NewString()
	p, address := startPeers(t)
	billing, proxy := find(t, w, "billing-svc", "memory", addr), findProxy(t, w, "memory", addr, address, workspace)
	billing.start(t, "billing-svc")
	proxy.start(t, "proxy-gateway")
	billing.ready(t)
	proxy.ready(t)
	if status := throughProxy(t, proxy, "key", 1000); status != "200" {
		t.Fatalf("the proxy answered %s:\n%s", status, &proxy.out)
	}
	_ = proxy.cmd.Process.Signal(syscall.SIGTERM)
	time.Sleep(time.Second)
	openNATS(t, addr)
	proxy.stop(t)
	usageArrives(t, billing, map[string]string{
		p.workload.Load().(string): fmt.Sprintf("BANDWIDTH %s %s 1000 0", workspace, p.provider),
	})
	billing.stop(t)
}

// The usage cannot go anywhere. It ends as lines of the log, before the grace
// period of a pod is over.
func stopInSilence(t *testing.T, w *world) {
	silent := listen(t, "127.0.0.1:0", func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	p, address := startPeers(t)
	proxy := findProxy(t, w, "silence", silent, address, uuid.NewString())
	proxy.env["REDIS_URL"] = "redis://" + silent
	proxy.start(t, "proxy-gateway")
	proxy.ready(t)
	if status := throughProxy(t, proxy, "key", 1000); status != "200" {
		t.Fatalf("the proxy answered %s:\n%s", status, &proxy.out)
	}
	start := time.Now()
	proxy.stop(t)
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("it took %s to stop", took)
	}
	if out := proxy.out.String(); !strings.Contains(out, "proxy usage was not stored") || !strings.Contains(out, p.workload.Load().(string)) {
		t.Errorf("no trace of the usage:\n%s", out)
	}
}

// Valkey does that by itself when its disk is full. Each event is sent once, and
// none of them waits for another.
func usageWhileValkeyIsReadOnly(t *testing.T, w *world) {
	ctx, addr := context.Background(), freeAddr(t)
	p, address := startPeers(t)
	proxy := findProxy(t, w, "readonly", addr, address, uuid.NewString())
	valkey := proxy.withValkey(t, w.valkey.admin.Options().Addr, 11)
	waiting := func() int64 { return valkey.HLen(ctx, "iogrid:proxy:usage").Val() }
	proxy.start(t, "proxy-gateway")
	proxy.ready(t)
	const relays = 3
	for range relays {
		p.workload.Store(uuid.NewString())
		if status := throughProxy(t, proxy, "key", 1000); status != "200" {
			t.Fatalf("the proxy answered %s:\n%s", status, &proxy.out)
		}
	}
	eventually(t, "the usage in Valkey", func() bool { return waiting() == relays })

	// It then wants a replica for each write, and there is none.
	writable := func(replicas string) {
		if err := w.valkey.admin.ConfigSet(ctx, "min-replicas-to-write", replicas).Err(); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { writable("0") })
	writable("1")
	openNATS(t, addr)
	js := admin(t, addr)
	stored := func() uint64 {
		stream, err := js.Stream(ctx, "BILLING")
		if err != nil {
			return 0
		}
		return stream.CachedInfo().State.Msgs
	}
	eventually(t, "every event in NATS", func() bool { return stored() >= relays })
	time.Sleep(7 * time.Second) // it tries again every 2 s
	if got := stored(); got != relays || waiting() != relays {
		t.Errorf("%d events in NATS and %d in Valkey, want %d and %d", got, waiting(), relays, relays)
	}
	writable("0")
	eventually(t, "Valkey to be empty", func() bool { return waiting() == 0 })
	proxy.stop(t)
	if got := stored(); got != relays {
		t.Errorf("%d events in NATS, want %d", got, relays)
	}
}
