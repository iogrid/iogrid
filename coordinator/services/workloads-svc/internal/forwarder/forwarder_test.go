package forwarder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// fakeDaemon is an in-process stand-in for the bidi-stream side of the
// daemon. Captures TunnelData / TunnelClose frames sent by the forwarder
// and exposes Deliver* helpers so tests can simulate daemon-side bytes
// flowing back.
type fakeDaemon struct {
	mu sync.Mutex
	// recv* are the channels the test reads to assert what the daemon
	// observed.
	openCh  chan tunnelOpenEvent
	dataCh  chan []byte
	closeCh chan string
	disp    *dispatcher.D
	connRef *dispatcher.Connection
}

type tunnelOpenEvent struct {
	attemptID, targetHostPort string
}

func newFakeDaemon(d *dispatcher.D, providerID string) *fakeDaemon {
	fd := &fakeDaemon{
		openCh:  make(chan tunnelOpenEvent, 4),
		dataCh:  make(chan []byte, 32),
		closeCh: make(chan string, 4),
		disp:    d,
	}
	fd.connRef = &dispatcher.Connection{
		ProviderID:   providerID,
		EndpointHint: "test-forwarder:0",
		SendTunnelOpen: func(attemptID, targetHostPort string) error {
			fd.openCh <- tunnelOpenEvent{attemptID, targetHostPort}
			return nil
		},
		SendTunnelData: func(_ string, payload []byte) error {
			fd.dataCh <- append([]byte(nil), payload...)
			return nil
		},
		SendTunnelClose: func(_ string, reason string) error {
			fd.closeCh <- reason
			return nil
		},
	}
	d.Register(fd.connRef)
	return fd
}

// pushDaemonBytes simulates the daemon writing bytes back to the
// proxy-gateway: it routes through the dispatcher just like the real
// dispatch handler's GetTunnelData branch would.
func (f *fakeDaemon) pushDaemonBytes(attemptID string, b []byte) bool {
	return f.disp.DeliverTunnelData(attemptID, b)
}

// closeDaemonSide simulates the daemon sending a TunnelClose.
func (f *fakeDaemon) closeDaemonSide(attemptID, reason string) bool {
	return f.disp.DeliverTunnelClose(attemptID, reason)
}

// setupForwarder builds an in-memory dispatcher + a forwarder bound to
// :0, returns the forwarder, the dispatcher, and a teardown func.
func setupForwarder(t *testing.T) (*Forwarder, *dispatcher.D, store.Store, func()) {
	t.Helper()
	s := store.NewInMemory()
	d := dispatcher.New(s, nil)
	f := New(Options{
		ListenAddr: "127.0.0.1:0",
		Dispatcher: d,
	})
	addr, err := f.Start(context.Background())
	if err != nil {
		t.Fatalf("forwarder start: %v", err)
	}
	// Stash the resolved addr where tests can grab it via ListenerAddr.
	f.opts.ListenAddr = addr.String()
	return f, d, s, func() { _ = f.Close() }
}

// seedAssignment creates a workload + assignment so the forwarder's
// LookupAssignmentProvider returns the provider id we registered.
func seedAssignment(t *testing.T, s store.Store, attemptID, workloadID, providerID string) {
	t.Helper()
	seedAssignmentOf(t, s, store.TypeBandwidth, attemptID, workloadID, providerID)
}

func seedAssignmentOf(t *testing.T, s store.Store, kind, attemptID, workloadID, providerID string) {
	t.Helper()
	ctx := context.Background()
	if err := s.CreateWorkload(ctx, &store.Workload{
		ID:     workloadID,
		Type:   kind,
		Status: store.StatusDispatched,
	}); err != nil {
		t.Fatalf("seed workload: %v", err)
	}
	if err := s.CreateAssignment(ctx, &store.Assignment{
		ID:           attemptID,
		WorkloadID:   workloadID,
		ProviderID:   providerID,
		CreatedAt:    time.Now().UTC(),
		Deadline:     time.Now().Add(time.Minute),
		LatestStatus: store.StatusDispatched,
	}); err != nil {
		t.Fatalf("seed assignment: %v", err)
	}
}

func dialAndPreamble(t *testing.T, addr, attemptID, target string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	preamble := fmt.Sprintf("%s %s %s\n", PreambleVersion, attemptID, target)
	if _, err := c.Write([]byte(preamble)); err != nil {
		t.Fatalf("write preamble: %v", err)
	}
	return c
}

// TestForwarder_RoundTrip — bytes pushed from proxy-gateway side land at
// daemon; bytes pushed from daemon side land back at proxy-gateway.
func TestForwarder_RoundTrip(t *testing.T) {
	f, d, s, teardown := setupForwarder(t)
	defer teardown()

	const (
		providerID = "p-mac"
		workloadID = "w-1"
		attemptID  = "att-rt"
	)
	fd := newFakeDaemon(d, providerID)
	seedAssignment(t, s, attemptID, workloadID, providerID)

	c := dialAndPreamble(t, f.opts.ListenAddr, attemptID, "127.0.0.1:7878")
	defer c.Close()

	// Wait for the TunnelOpen frame.
	select {
	case ev := <-fd.openCh:
		if ev.attemptID != attemptID {
			t.Fatalf("tunnel_open attempt_id=%q want %q", ev.attemptID, attemptID)
		}
		if ev.targetHostPort != "127.0.0.1:7878" {
			t.Fatalf("tunnel_open target=%q", ev.targetHostPort)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("tunnel_open not sent")
	}

	// Proxy-gateway → daemon.
	want := []byte("GET / HTTP/1.1\r\nHost: foo\r\n\r\n")
	if _, err := c.Write(want); err != nil {
		t.Fatalf("write: %v", err)
	}
	var got []byte
	deadline := time.Now().Add(2 * time.Second)
	for len(got) < len(want) && time.Now().Before(deadline) {
		select {
		case chunk := <-fd.dataCh:
			got = append(got, chunk...)
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("daemon-side bytes mismatch: got %q want %q", got, want)
	}

	// Daemon → proxy-gateway.
	resp := []byte("HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nhello")
	if !fd.pushDaemonBytes(attemptID, resp) {
		t.Fatalf("DeliverTunnelData returned false (sink not registered)")
	}

	rb := make([]byte, len(resp))
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := io.ReadFull(c, rb)
	if err != nil {
		t.Fatalf("read echo: %v (n=%d)", err, n)
	}
	if !bytes.Equal(rb, resp) {
		t.Fatalf("proxy-side bytes mismatch: got %q want %q", rb, resp)
	}

	// Daemon-initiated close should propagate to the TCP socket.
	if !fd.closeDaemonSide(attemptID, "") {
		t.Fatalf("DeliverTunnelClose returned false")
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	_, readErr := c.Read(one)
	if readErr == nil {
		t.Fatalf("expected close, read succeeded")
	}
}

// A tunnel lasts as long as the customer likes, the stop of the service does not.
func TestForwarder_CloseDoesNotWaitForOpenTunnels(t *testing.T) {
	f, d, s, teardown := setupForwarder(t)
	defer teardown()
	f.drainLimit = 50 * time.Millisecond
	seedAssignment(t, s, "att-open", "w-open", "p-open")
	fd := newFakeDaemon(d, "p-open")
	c := dialAndPreamble(t, f.opts.ListenAddr, "att-open", "example.com:443")
	defer func() { _ = c.Close() }()
	<-fd.openCh

	closed := make(chan struct{})
	go func() {
		_ = f.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waits for the tunnel")
	}
}

// book is what the forwarder writes down, one line each.
type book struct {
	lines chan string
	err   error
}

func (b book) ConnectionsAreOpen(_ context.Context, attempts []string) error {
	b.lines <- fmt.Sprint("open ", attempts)
	return b.err
}

func (b book) ConnectionEnded(_ context.Context, attempt string, used bool) error {
	b.lines <- fmt.Sprintf("ended %s, used %v", attempt, used)
	return b.err
}

func (b book) EndLostConnections(context.Context, time.Duration) error {
	b.lines <- "the lost ones"
	return b.err
}

func (b book) says(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-b.lines:
		if got != want {
			t.Fatalf("the book has %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the book has nothing, want %q", want)
	}
}

func forwarderWithBook(t *testing.T, err error, sayEvery time.Duration) (*Forwarder, *fakeDaemon, book, string) {
	t.Helper()
	s := store.NewInMemory()
	d := dispatcher.New(s, nil)
	b := book{make(chan string, 99), err}
	f := New(Options{ListenAddr: "127.0.0.1:0", Dispatcher: d, Book: b})
	f.sayEvery, f.drainLimit = sayEvery, 50*time.Millisecond
	addr, failed := f.Start(context.Background())
	if failed != nil {
		t.Fatal(failed)
	}
	t.Cleanup(func() { _ = f.Close() })
	seedAssignment(t, s, "att-book", "w-book", "p-book")
	return f, newFakeDaemon(d, "p-book"), b, addr.String()
}

// Also when the book cannot be written: the connection of a customer does not depend on it.
func TestForwarder_WritesDownWhenAConnectionBeganAndEnded(t *testing.T) {
	for _, failed := range []error{nil, errors.New("the database is away")} {
		_, daemon, b, addr := forwarderWithBook(t, failed, time.Hour)
		c := dialAndPreamble(t, addr, "att-book", "example.com:443")
		<-daemon.openCh
		b.says(t, "open [att-book]")
		if _, err := c.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		if got := <-daemon.dataCh; string(got) != "hello" {
			t.Errorf("the computer got %q", got)
		}
		_ = c.Close()
		b.says(t, "ended att-book, used true")
	}
}

// Its order would stand there as one that waits for its computer for ever.
func TestForwarder_AConnectionThatNeverBeganHasEnded(t *testing.T) {
	_, daemon, b, addr := forwarderWithBook(t, nil, time.Hour)
	daemon.connRef.SendTunnelOpen = func(string, string) error { return errors.New("gone") }
	c := dialAndPreamble(t, addr, "att-book", "example.com:443")
	defer func() { _ = c.Close() }()
	b.says(t, "ended att-book, used false")
}

func TestForwarder_SaysAgainAndAgainWhichConnectionsAreOpen(t *testing.T) {
	f, daemon, b, addr := forwarderWithBook(t, nil, 200*time.Millisecond)
	b.says(t, "the lost ones") // with none of its own it still ends those of a pod that is gone
	c := dialAndPreamble(t, addr, "att-book", "example.com:443")
	defer func() { _ = c.Close() }()
	<-daemon.openCh
	b.says(t, "open [att-book]") // it began
	b.says(t, "open [att-book]")
	b.says(t, "the lost ones")
	_ = f.Close()
	for len(b.lines) > 0 {
		<-b.lines
	}
	time.Sleep(500 * time.Millisecond)
	if len(b.lines) > 0 {
		t.Errorf("after the end of the service: %q", <-b.lines)
	}
}

// TestForwarder_RejectsUnknownToken — preamble carries a token the
// dispatcher has no assignment for → forwarder closes the connection
// without firing TunnelOpen.
func TestForwarder_RejectsUnknownToken(t *testing.T) {
	f, d, _, teardown := setupForwarder(t)
	defer teardown()

	// Register a daemon but DON'T seed an assignment. The forwarder
	// must not call its SendTunnelOpen.
	fd := newFakeDaemon(d, "p-mac")

	c := dialAndPreamble(t, f.opts.ListenAddr, "unknown-token", "")
	defer c.Close()

	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	_, err := c.Read(one)
	if err == nil {
		t.Fatalf("expected closed connection, read succeeded")
	}

	select {
	case ev := <-fd.openCh:
		t.Fatalf("unexpected TunnelOpen: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestForwarder_RejectsMalformedPreamble — proxy-gateway sends a
// non-conforming first line → forwarder closes immediately.
func TestForwarder_RejectsMalformedPreamble(t *testing.T) {
	f, _, _, teardown := setupForwarder(t)
	defer teardown()

	c, err := net.Dial("tcp", f.opts.ListenAddr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("BOGUS preamble\n")); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	if _, err := c.Read(one); err == nil {
		t.Fatalf("expected closed connection")
	}
}

// TestForwarder_PreservesBufferedBytesPastPreamble — clients may send
// preamble + payload in a single TCP write. The bufio.Reader has to
// replay the buffered payload bytes into the daemon.
func TestForwarder_PreservesBufferedBytesPastPreamble(t *testing.T) {
	f, d, s, teardown := setupForwarder(t)
	defer teardown()

	const attemptID = "att-buf"
	fd := newFakeDaemon(d, "p-mac")
	seedAssignment(t, s, attemptID, "w-buf", "p-mac")

	c, err := net.Dial("tcp", f.opts.ListenAddr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	// Combine preamble + payload into one write.
	payload := []byte("piggyback-bytes")
	all := append([]byte(fmt.Sprintf("%s %s\n", PreambleVersion, attemptID)), payload...)
	if _, err := c.Write(all); err != nil {
		t.Fatalf("write: %v", err)
	}

	// First daemon-bound chunk should be the buffered payload bytes.
	var got []byte
	deadline := time.Now().Add(2 * time.Second)
	for len(got) < len(payload) && time.Now().Before(deadline) {
		select {
		case chunk := <-fd.dataCh:
			got = append(got, chunk...)
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("buffered bytes mismatch: got %q want %q", got, payload)
	}
}
