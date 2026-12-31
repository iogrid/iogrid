package forwarder

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// pod is the service as main starts it, but without the access control.
type pod struct {
	d            *dispatcher.D
	api, tunnels string
	stop         context.CancelFunc // as SIGTERM does
	stopped      chan struct{}
}

func startPod(t *testing.T, s store.Store) *pod {
	t.Helper()
	quiet := slog.New(slog.DiscardHandler)
	ctx, stop := context.WithCancel(context.Background())
	p := &pod{d: dispatcher.New(s, quiet), stop: stop, stopped: make(chan struct{})}
	f := New(Options{ListenAddr: "127.0.0.1:0", Dispatcher: p.d, Log: quiet})
	a, err := f.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.tunnels = a.String()
	p.api = freeport.Addr(t)
	go func() {
		defer close(p.stopped)
		if err := sharedserver.Run(ctx, sharedserver.Options{
			ListenAddr: p.api, Logger: quiet, LongLivedStreams: true,
			StayFor: handlers.StopTime, LargerBodies: server.LargerBodies,
			Mount: server.Mount(server.Deps{Store: s, Dispatcher: p.d, Log: quiet}),
		}); err != nil {
			t.Error(err)
		}
		_ = f.Close()
	}()
	t.Cleanup(func() { stop(); <-p.stopped })
	for range 100 {
		if c, err := net.Dial("tcp", p.api); err == nil {
			_ = c.Close()
			return p
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the pod does not answer")
	return nil
}

// edge leads each new call to the next of its pods.
type edge struct {
	mu   sync.Mutex
	pods []*pod
	n    int
}

func (e *edge) next() *pod {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.n++
	return e.pods[e.n%len(e.pods)]
}

func (e *edge) set(pods ...*pod) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pods = pods
}

// home comes back as the program of a home does: run_with_reconnect in
// daemon/crates/transport/src/lib.rs. It sends back what comes through a tunnel.
type home struct {
	id     string
	edge   *edge
	came   chan *pod  // to which pod it is connected now
	cut    chan error // streams that did not have a clean end
	closed chan string
}

func startHome(ctx context.Context, e *edge) *home {
	h := &home{id: uuid.NewString(), edge: e, came: make(chan *pod, 100), cut: make(chan error, 100), closed: make(chan string, 1)}
	go func() {
		for backoff := time.Second; ctx.Err() == nil; backoff = min(2*backoff, time.Minute) {
			if err := h.connect(ctx); err == nil {
				backoff = time.Second
			} else {
				h.cut <- err
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration((0.5 + rand.Float64()/2) * float64(backoff))):
			}
		}
	}()
	return h
}

func (h *home) connect(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := h.edge.next()
	var h2c http.Protocols
	h2c.SetUnencryptedHTTP2(true)
	line := func(_ context.Context, network, addr string) (net.Conn, error) {
		c, err := net.Dial(network, addr)
		if err == nil {
			// The end of ctx alone reaches the pod only with the next frame.
			context.AfterFunc(ctx, func() { _ = c.Close() })
		}
		return c, err
	}
	s := workloadsv1connect.NewWorkloadDispatchServiceClient(
		&http.Client{Transport: &http.Transport{Protocols: &h2c, DialContext: line}}, "http://"+p.api, connect.WithGRPC()).Dispatch(ctx)
	if err := s.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_DaemonHello{DaemonHello: &workloadsv1.DaemonHello{
		ProviderId:    &commonv1.UUID{Value: h.id},
		EligibleTypes: []commonv1.WorkloadType{commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH},
	}}}); err != nil {
		return err
	}
	for {
		f, err := s.Receive()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		switch {
		case f.GetCoordinatorHello() != nil:
			h.came <- p
		case f.GetTunnelData() != nil:
			err = s.Send(f)
		case f.GetTunnelClose() != nil:
			// Its line has some length, and the bytes are told after the end.
			time.Sleep(100 * time.Millisecond)
			id := f.GetTunnelClose().GetAttemptId()
			err = s.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_Update{Update: &workloadsv1.WorkloadStatusUpdate{
				WorkloadId: id, AttemptId: id, Status: workloadsv1.WorkloadStatus_WORKLOAD_STATUS_SUCCEEDED, BytesIn: 7,
			}}})
			h.closed <- f.GetTunnelClose().GetError()
		}
		if err != nil {
			return err
		}
	}
}

func (h *home) isAt(t *testing.T, want *pod, within time.Duration) {
	t.Helper()
	limit := time.After(within)
	for {
		select {
		case p := <-h.came:
			if p != want {
				continue
			}
			// The pod registers a home just after the greeting.
			for p.d.ConnectionByProviderID(h.id) == nil {
				select {
				case <-time.After(time.Millisecond):
				case <-limit:
					t.Fatalf("the home is greeted and not registered after %s", within)
				}
			}
			return
		case <-limit:
			t.Fatalf("the home is not there after %s", within)
		}
	}
}

// A new version takes over while the edge still sends every second call to the old
// pod: Traefik takes over a change at most every 2 s. How long is each home
// missing at the new pod, where all orders go from the first moment on?
func TestHomesMoveAtOnce(t *testing.T) {
	const homes, edgeLearnsAfter = 200, 2 * time.Second
	s := store.NewInMemory()
	oldPod := startPod(t, s)
	e := &edge{pods: []*pod{oldPod}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	all := make([]*home, homes)
	for i := range all {
		all[i] = startHome(ctx, e)
	}
	for _, h := range all {
		h.isAt(t, oldPod, 10*time.Second)
	}

	newPod := startPod(t, s)
	e.set(oldPod, newPod)
	told := time.Now()
	oldPod.stop()
	time.AfterFunc(edgeLearnsAfter, func() { e.set(newPod) })

	missing := make([]time.Duration, homes)
	var wg sync.WaitGroup
	for i, h := range all {
		wg.Go(func() {
			for p := range h.came {
				if p == newPod {
					missing[i] = time.Since(told)
					return
				}
			}
		})
	}
	wg.Wait()
	slices.Sort(missing)
	perSlice := make([]int, 1+missing[homes-1]/(100*time.Millisecond))
	for _, m := range missing {
		perSlice[m/(100*time.Millisecond)]++
	}
	t.Logf("without a home: median %s, 9 of 10 within %s, longest %s", missing[homes/2], missing[homes*9/10], missing[homes-1])
	t.Logf("homes that came back per 100 ms: %v", perSlice)
	if missing[homes/2] > 2*time.Second || missing[homes-1] > 5*time.Second {
		t.Error("the homes stay away for too long")
	}
	if most := slices.Max(perSlice); most > homes/2 {
		t.Errorf("%d of %d homes came back in the same 100 ms", most, homes)
	}
	for _, h := range all {
		select {
		case err := <-h.cut:
			t.Fatalf("a stream was cut: %v", err)
		default:
		}
	}
}

// echo sends one byte through a tunnel and waits for it to come back.
func echo(c net.Conn) error {
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte("x")); err != nil {
		return err
	}
	_, err := io.ReadFull(c, make([]byte, 1))
	return err
}

// What is open may finish, and nothing new begins at a pod that stops.
func TestOpenTunnelsOutliveTheStop(t *testing.T) {
	s := store.NewInMemory()
	oldPod := startPod(t, s)
	e := &edge{pods: []*pod{oldPod}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	short, long := startHome(ctx, e), startHome(ctx, e) // the tunnel of the second one never ends by itself

	conns, ids := map[*home]net.Conn{}, map[*home]string{}
	for _, h := range []*home{short, long} {
		h.isAt(t, oldPod, 10*time.Second)
		ids[h] = uuid.NewString()
		// Of a proxy connection nothing that a home says is written down, and here its last words have to arrive.
		seedAssignmentOf(t, s, store.TypeDocker, ids[h], ids[h], h.id)
		conns[h] = dialAndPreamble(t, oldPod.tunnels, ids[h], "example.org:443")
		defer func() { _ = conns[h].Close() }()
		if err := echo(conns[h]); err != nil {
			t.Fatal(err)
		}
	}

	newPod := startPod(t, s)
	e.set(newPod)
	told := time.Now()
	oldPod.stop()
	time.Sleep(300 * time.Millisecond)
	if c, err := net.Dial("tcp", oldPod.tunnels); err == nil {
		_ = c.Close()
		t.Error("the old pod takes a new tunnel: its proxy-gateway would tell the customer that he is connected")
	}
	for _, c := range conns {
		if err := echo(c); err != nil {
			t.Fatalf("an open tunnel ended with the stop: %v", err)
		}
	}

	_ = conns[short].Close()
	short.isAt(t, newPod, 2500*time.Millisecond)

	_ = conns[long].SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conns[long].Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("the tunnel that was left ended with %v", err)
	}
	if took := time.Since(told); took < handlers.StopTime-time.Second || took > handlers.StopTime+time.Second {
		t.Errorf("the tunnel that was left ended after %s, want %s", took, handlers.StopTime)
	}
	long.isAt(t, newPod, 2500*time.Millisecond)
	for _, h := range []*home{short, long} {
		select {
		case <-h.closed:
		default:
			t.Error("the home was not told that its tunnel had ended")
		}
		if w, err := s.GetWorkload(ctx, ids[h]); err != nil || w.Result == nil || w.Result.BytesIn != 7 {
			t.Errorf("the bytes of the tunnel are not counted: %+v, %v", w, err)
		}
		select {
		case err := <-h.cut:
			t.Errorf("a stream was cut: %v", err)
		default:
		}
	}
}

// The customer goes on sending when the home has gone.
func TestTunnelOutlivesItsStream(t *testing.T) {
	s := store.NewInMemory()
	p := startPod(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := startHome(ctx, &edge{pods: []*pod{p}})
	h.isAt(t, p, 10*time.Second)
	id := uuid.NewString()
	seedAssignment(t, s, id, id, h.id)
	c := dialAndPreamble(t, p.tunnels, id, "example.org:443")
	defer c.Close()
	if err := echo(c); err != nil {
		t.Fatal(err)
	}
	cancel()
	for limit := time.Now().Add(5 * time.Second); p.d.ConnectionByProviderID(h.id) != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("the pod does not see that the home has gone")
		}
	}
	time.Sleep(200 * time.Millisecond)                       // the handler returns just after
	_ = c.SetDeadline(time.Now().Add(handlers.StopTime / 2)) // a home that went is not waited for
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("the customer's connection ended with %v", err)
	}
}
