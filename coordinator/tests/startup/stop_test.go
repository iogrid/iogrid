//go:build integration

package startup

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/redis/go-redis/v9"
	"gopkg.in/yaml.v3"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
)

func TestStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	t.Run("while it starts", func(t *testing.T) { t.Parallel(); stopWhileItStarts(t, w) })
	t.Run("with an open stream", func(t *testing.T) { t.Parallel(); stopWithAnOpenStream(t, w) })
	t.Run("while NATS is away", func(t *testing.T) { t.Parallel(); stopWhileNATSIsAway(t, w) })
	t.Run("with usage in memory", func(t *testing.T) {
		t.Parallel()
		t.Run("while NATS is away, without Valkey", func(t *testing.T) { t.Parallel(); stopWithoutValkey(t, w) })
		t.Run("while neither NATS nor Valkey says a word", func(t *testing.T) { t.Parallel(); stopInSilence(t, w) })
		t.Run("while Valkey does not say a word", func(t *testing.T) { t.Parallel(); silentValkey(t, w) })
	})
}

// Each pod gives its service stopLimit. The signal comes only when the preStop hook
// has ended, and the grace time counts from its beginning.
func TestPodsWaitForTheStop(t *testing.T) {
	for _, s := range table(t) {
		raw, err := os.ReadFile("../../../infra/k8s/base/" + s.name + "/deployment.yaml")
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Kind string
			Spec struct {
				Template struct {
					Spec struct {
						Grace      *int `yaml:"terminationGracePeriodSeconds"`
						Containers []struct {
							Lifecycle struct {
								PreStop map[string]struct{ Seconds int } `yaml:"preStop"`
							}
						}
					}
				}
			}
		}
		if err := yaml.Unmarshal(raw, &d); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		pod := d.Spec.Template.Spec
		if d.Kind != "Deployment" || len(pod.Containers) == 0 {
			t.Fatalf("%s: no Deployment with a container", s.name)
		}
		grace, hook := 30, 0 // the default of Kubernetes
		if pod.Grace != nil {
			grace = *pod.Grace
		}
		for _, c := range pod.Containers {
			for kind, h := range c.Lifecycle.PreStop {
				if kind != "sleep" {
					t.Errorf("%s: nobody knows how long the preStop hook %q takes", s.name, kind)
				}
				hook = max(hook, h.Seconds)
			}
		}
		if left := time.Duration(grace-hook) * time.Second; left < stopLimit {
			t.Errorf("%s has %s to stop (%d s less %d s of hook), want %s", s.name, left, grace, hook, stopLimit)
		}
	}
}

// NATS takes the connection and never says a word, as behind a broken network:
// the start of a service then takes seconds.
func stopWhileItStarts(t *testing.T, w *world) {
	for _, s := range table(t) {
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
// end soon after the signal, and the service must not wait for more than that.
func stopWithAnOpenStream(t *testing.T, w *world) {
	ctx := context.Background()
	// So long a service goes on taking calls after the signal, because the edge
	// learns late that its pod goes (StayFor in shared/server). Streams do not wait
	// for it.
	stays := map[string]time.Duration{"workloads-svc": 5 * time.Second}
	// shared/server cuts a stream that is still open so long after that.
	const cut = 5 * time.Second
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
			r := find(t, w, name, "stream", freeport.Addr(t))
			if name == "build-gateway" {
				workspace := uuid.NewString()
				r.env["BUILD_GATEWAY_STATIC_WORKSPACE"] = workspace
				r.withLedger(t, "stream", workspace)
			}
			r.start(t, name)
			r.ready(t)
			end := follow(t, r)
			start := time.Now()
			ended := make(chan time.Duration, 1)
			go func() {
				if err := end(); err != nil {
					t.Errorf("the stream ended with %v", err)
				}
				ended <- time.Since(start)
			}()
			r.stop(t)
			if took := time.Since(start); took < stays[name] || took > stays[name]+cut {
				t.Errorf("it took %s to stop, want %s and less than %s more", took, stays[name], cut)
			}
			if took := <-ended; took > 3*time.Second {
				t.Errorf("the stream went on for %s after the signal", took)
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
			addr, workspace := freeport.Addr(t), uuid.NewString()
			billing := find(t, w, "billing-svc", fmt.Sprint("stop", i), addr)
			billing.start(t, "billing-svc")
			billing.ready(t)
			p, address := startPeers(t)
			valkeyAddr := freeport.Addr(t) // at first Valkey is away too
			proxy, other := findProxy(t, w, "stop", addr, address, workspace), findProxy(t, w, "other", addr, address, workspace)
			number := w.valkey.number(t)
			valkey := proxy.withValkey(t, valkeyAddr, number)
			other.withValkey(t, valkeyAddr, number)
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
			startBetween(t, valkeyAddr, w.valkey.admin.Options().Addr)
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
			sentAgain(t, addr, valkey, billing, len(want))
			other.stop(t)
			billing.stop(t)
		})
	}
}

// sentAgain puts an event back into Valkey that NATS has already. That is what a
// crash leaves before the event is removed. It is sent again and billed once.
func sentAgain(t *testing.T, addr string, valkey *redis.Client, billing *run, billed int) {
	t.Helper()
	ctx, js := context.Background(), admin(t, addr)
	stream, err := js.Stream(ctx, "BILLING")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := stream.GetMsg(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var ev struct {
		ID string `json:"workload_id"`
	}
	if err := json.Unmarshal(msg.Data, &ev); err != nil {
		t.Fatal(err)
	}
	before := usageIn(t, js)[ev.ID]
	if err := valkey.HSet(ctx, "iogrid:proxy:usage", ev.ID, msg.Data).Err(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the event in NATS again", func() bool { return usageIn(t, js)[ev.ID] > before })
	eventually(t, "billing-svc to have read it", func() bool {
		consumer, err := js.Consumer(ctx, "BILLING", "billing-svc-metering")
		if err != nil {
			t.Fatal(err)
		}
		info := consumer.CachedInfo()
		return info.NumPending == 0 && info.NumAckPending == 0
	})
	if n := billing.query(t, `SELECT count(*) FROM usage_event`)[0][0].(int64); n != int64(billed) {
		t.Errorf("%d events are billed, want %d", n, billed)
	}
}

// Then the usage is only in memory, and the stop gives NATS a little time.
func stopWithoutValkey(t *testing.T, w *world) {
	addr, workspace := freeport.Addr(t), uuid.NewString()
	p, address := startPeers(t)
	billing, proxy := find(t, w, "billing-svc", "memory", addr), findProxy(t, w, "memory", addr, address, workspace)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("proxy-gateway:\n%s\nbilling-svc:\n%s", &proxy.out, &billing.out)
		}
	})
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

// between hands connections on until it falls silent. Then all of them stay open,
// new ones too, and nobody gets an answer, as behind a broken network.
type between struct{ silent atomic.Bool }

func startBetween(t *testing.T, addr, to string) (b *between, address string) {
	b = &between{}
	pass := func(to, from net.Conn) {
		defer to.Close()
		for buf := make([]byte, 32<<10); ; {
			n, err := from.Read(buf)
			if err != nil {
				return
			}
			if b.silent.Load() {
				continue
			}
			if _, err := to.Write(buf[:n]); err != nil {
				return
			}
		}
	}
	return b, listen(t, addr, func(c net.Conn) {
		far, err := net.Dial("tcp", to)
		if err != nil {
			return
		}
		go pass(far, c)
		pass(c, far)
	})
}

// usageIn counts the events in the BILLING stream by workload_id.
func usageIn(t *testing.T, js jetstream.JetStream) map[string]int {
	t.Helper()
	ctx, got := context.Background(), map[string]int{}
	stream, err := js.Stream(ctx, "BILLING")
	if err != nil {
		return got
	}
	for seq := uint64(1); seq <= stream.CachedInfo().State.LastSeq; seq++ {
		msg, err := stream.GetMsg(ctx, seq)
		var ev struct {
			ID string `json:"workload_id"`
		}
		if err == nil {
			err = json.Unmarshal(msg.Data, &ev)
		}
		if err != nil {
			t.Fatal(err)
		}
		got[ev.ID]++
	}
	return got
}

// What is right takes well under a second, what used to happen 18 seconds and more.
const atOnce = 4 * time.Second

// The usage cannot go anywhere. It ends as lines of the log when the time that the
// stop has is over, whatever is open then, and also when both have worked before.
func stopInSilence(t *testing.T, w *world) {
	for i, how := range []string{"from the start", "after both have worked"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			addr := freeport.Addr(t)
			openNATS(t, addr)
			nats, natsAddr := startBetween(t, "127.0.0.1:0", addr)
			valkey, valkeyAddr := startBetween(t, "127.0.0.1:0", w.valkey.admin.Options().Addr)
			silence := func() {
				nats.silent.Store(true)
				valkey.silent.Store(true)
			}
			p, address := startPeers(t)
			proxy := findProxy(t, w, fmt.Sprint("silence", i), natsAddr, address, uuid.NewString())
			proxy.withValkey(t, valkeyAddr, w.valkey.number(t))
			proxy.env["STOP_TIMEOUT"] = "3s"
			if i == 0 {
				silence()
			}
			proxy.start(t, "proxy-gateway")
			proxy.ready(t)
			if i == 1 {
				js := admin(t, addr)
				if status := throughProxy(t, proxy, "key", 1000); status != "200" {
					t.Fatalf("the proxy answered %s:\n%s", status, &proxy.out)
				}
				eventually(t, "the first usage in NATS", func() bool { return len(usageIn(t, js)) == 1 })
				p.workload.Store(uuid.NewString())
			}
			openTunnel(t, proxy, "key", 1000) // the stop ends it
			silence()
			start := time.Now()
			proxy.stop(t)
			if took := time.Since(start); took > 3*time.Second+atOnce { // it used to be 22 s and more
				t.Errorf("it took %s to stop", took)
			}
			if out := proxy.out.String(); strings.Count(out, "proxy usage was not stored") != 1 || !strings.Contains(out, p.workload.Load().(string)) {
				t.Errorf("no trace of the usage, or of too much:\n%s", out)
			}
		})
	}
}

// Customers do not wait for a Valkey that takes connections and does not answer,
// nor does what they have used, nor the stop.
func silentValkey(t *testing.T, w *world) {
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js := admin(t, addr)
	p, address := startPeers(t)
	proxy := findProxy(t, w, "silent-valkey", addr, address, uuid.NewString())
	proxy.env["REDIS_URL"] = "redis://" + listen(t, "127.0.0.1:0", func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	proxy.start(t, "proxy-gateway")
	proxy.ready(t)
	streamConfig(t, js, "BILLING")
	for range 2 {
		id := uuid.NewString()
		p.workload.Store(id)
		start := time.Now()
		if status := throughProxy(t, proxy, "key", 1000); status != "200" {
			t.Fatalf("the proxy answered %s:\n%s", status, &proxy.out)
		}
		if took := time.Since(start); took > atOnce {
			t.Errorf("the customer waited %s", took)
		}
		eventually(t, "the usage in NATS", func() bool { return usageIn(t, js)[id] == 1 })
		if took := time.Since(start); took > atOnce {
			t.Errorf("the usage waited %s", took)
		}
	}
	start := time.Now()
	proxy.stop(t)
	if took := time.Since(start); took > atOnce {
		t.Errorf("it took %s to stop", took)
	}
}

// Valkey answers and takes no write, because it has become a replica, or by itself,
// for example when its disk is full. The library repeats a call after the first of
// these answers only. What waits in Valkey is sent once, and new usage does not wait
// for it.
//
// Not parallel: it changes a setting of the Valkey that all tests use. Those that are
// parallel start only when this one is over.
func TestValkeyTakesNoWrite(t *testing.T) {
	w := newWorld(t)
	const backlog = 300
	ctx, server := context.Background(), w.valkey.admin
	for i, c := range []struct {
		answer         string
		refuse, accept func() error
	}{
		{
			"READONLY",
			func() error { return server.SlaveOf(ctx, "127.0.0.1", "1").Err() }, // nobody is there
			func() error { return server.SlaveOf(ctx, "NO", "ONE").Err() },
		},
		{
			"NOREPLICAS",
			func() error { return server.ConfigSet(ctx, "min-replicas-to-write", "1").Err() },
			func() error { return server.ConfigSet(ctx, "min-replicas-to-write", "0").Err() },
		},
	} {
		t.Run(c.answer, func(t *testing.T) {
			addr, workspace := freeport.Addr(t), uuid.NewString()
			p, address := startPeers(t)
			proxy := findProxy(t, w, fmt.Sprint("no-write", i), addr, address, workspace)
			valkey := proxy.withValkey(t, server.Options().Addr, w.valkey.number(t))
			waiting := func() int64 { return valkey.HLen(ctx, "iogrid:proxy:usage").Val() }
			left := map[string]string{}
			for range backlog {
				id := uuid.NewString()
				left[id] = fmt.Sprintf(`{"workload_id":%q}`, id)
			}
			if err := valkey.HSet(ctx, "iogrid:proxy:usage", left).Err(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.accept() })
			if err := c.refuse(); err != nil {
				t.Fatal(err)
			}
			proxy.start(t, "proxy-gateway")
			proxy.ready(t)
			openNATS(t, addr)
			js := admin(t, addr)
			eventually(t, "the first usage in NATS", func() bool { return len(usageIn(t, js)) > 0 })

			id, start := uuid.NewString(), time.Now()
			p.workload.Store(id)
			if status := throughProxy(t, proxy, "key", 1000); status != "200" {
				t.Fatalf("the proxy answered %s:\n%s", status, &proxy.out)
			}
			eventually(t, "the new usage in NATS", func() bool { return usageIn(t, js)[id] > 0 })
			if took := time.Since(start); took > atOnce {
				t.Errorf("the new usage waited %s", took)
			}
			eventually(t, "every event in NATS", func() bool { return len(usageIn(t, js)) == backlog+1 })
			once := func() {
				t.Helper()
				for id, times := range usageIn(t, js) {
					if times != 1 {
						t.Errorf("%s is %d times in NATS", id, times)
					}
				}
			}
			time.Sleep(5 * time.Second) // it tries again every 2 s
			once()
			if got := waiting(); got != backlog {
				t.Errorf("%d events in Valkey, want %d", got, backlog)
			}
			if !strings.Contains(proxy.out.String(), c.answer) {
				t.Errorf("it does not say why Valkey keeps them:\n%s", &proxy.out)
			}
			if err := c.accept(); err != nil {
				t.Fatal(err)
			}
			eventually(t, "Valkey to be empty", func() bool { return waiting() == 0 })
			proxy.stop(t)
			once()
		})
	}
}
