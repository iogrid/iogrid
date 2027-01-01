//go:build integration

package forwarder

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// line is an open connection of the proxy: the real stream, the real forwarder and a real database. Only the computer is
// made up.
type line struct {
	pool              *pgxpool.Pool
	store             store.Store
	dispatcher        *dispatcher.D
	machine, customer string
	order, attempt    string
	// client is the customer's end. home is the computer's, and leave takes the computer away.
	client net.Conn
	home   *connect.BidiStreamForClient[workloadsv1.DispatchFrame, workloadsv1.DispatchFrame]
	leave  context.CancelFunc
}

// refuse is what daemon/crates/core/src/workloads.rs answers to every order of the proxy. It carries it all the same.
func (l *line) refuse(order, attempt *commonv1.UUID) {
	_ = l.home.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_Update{Update: &workloadsv1.WorkloadStatusUpdate{
		WorkloadId: order, AttemptId: attempt, Status: workloadsv1.WorkloadStatus_WORKLOAD_STATUS_REJECTED,
		Note: "unsupported_workload_type:BANDWIDTH", ExitCode: -1,
	}}})
}

// written is what the database says of the connection, and what time it is there.
func (l *line) written(t *testing.T) (status string, began, ended *time.Time, now time.Time) {
	t.Helper()
	if err := l.pool.QueryRow(t.Context(), `SELECT status, started_at, finished_at, clock_timestamp() FROM workloads WHERE id = $1`, l.order).Scan(&status, &began, &ended, &now); err != nil {
		t.Fatal(err)
	}
	return status, began, ended, now
}

func openLine(t *testing.T, refuses bool) *line {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("no DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	if err := db.Apply(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := store.NewPostgres(pool)
	d := dispatcher.New(st, nil)
	mux := http.NewServeMux()
	mux.Handle(workloadsv1connect.NewWorkloadDispatchServiceHandler(handlers.NewDispatchHandler(st, d, nil)))
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	t.Cleanup(srv.Close)

	l := &line{pool: pool, store: st, dispatcher: d, machine: uuid.NewString(), customer: uuid.NewString()}
	client := &http.Client{Transport: &http2.Transport{AllowHTTP: true, DialTLSContext: func(_ context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
		return net.Dial(network, addr)
	}}}
	home, leave := context.WithCancel(ctx)
	t.Cleanup(leave)
	l.leave = leave
	l.home = workloadsv1connect.NewWorkloadDispatchServiceClient(client, srv.URL).Dispatch(home)
	if err := l.home.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_DaemonHello{DaemonHello: &workloadsv1.DaemonHello{
		ProviderId: &commonv1.UUID{Value: l.machine}, EligibleTypes: []commonv1.WorkloadType{commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH}, MaxConcurrent: 4,
	}}}); err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 1)
	go func() {
		for {
			f, err := l.home.Receive()
			if err != nil {
				return
			}
			if a := f.GetAssignment(); a != nil && refuses {
				time.Sleep(40 * time.Millisecond) // the way to a home and back
				l.refuse(a.GetWorkload().GetId(), a.GetAttemptId())
			}
			if o := f.GetTunnelOpen(); o != nil {
				opened <- o.GetAttemptId().GetValue()
			}
		}
	}()

	f := New(Options{ListenAddr: "127.0.0.1:0", Dispatcher: d, Book: st.(Book)})
	f.sayEvery = 100 * time.Millisecond // instead of a minute
	addr, err := f.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.drainLimit = 0
	t.Cleanup(func() { _ = f.Close() })

	sub := handlers.NewSubmissionHandler(st, d, nil)
	for l.order == "" {
		resp, err := sub.SubmitWorkload(ctx, connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: &workloadsv1.Workload{
			WorkspaceId: &commonv1.UUID{Value: l.customer}, Type: commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
			Payload: &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{TargetUrl: "https://example.org/"}},
		}}))
		if err != nil {
			t.Fatal(err)
		}
		id := resp.Msg.GetWorkload().GetId().GetValue()
		if pool.QueryRow(ctx, `SELECT id::text FROM workload_assignments WHERE workload_id = $1`, id).Scan(&l.attempt) == nil {
			l.order = id
		} else {
			time.Sleep(50 * time.Millisecond) // the stream is not there yet
		}
	}
	if l.client, err = net.Dial("tcp", addr.String()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.client.Close() })
	fmt.Fprintf(l.client, "IOGRID-TUN/1 %s example.org:443\n", l.attempt)
	select {
	case got := <-opened:
		if got != l.attempt {
			t.Fatalf("opened %s, not %s", got, l.attempt)
		}
	case <-ctx.Done():
		t.Fatal("the tunnel was not opened")
	}
	time.Sleep(700 * time.Millisecond) // seven times "still open"
	return l
}

func TestPostgres_AConnectionIsOpenForAsLongAsItCarries(t *testing.T) {
	for name, refuses := range map[string]bool{
		"a computer that says nothing":                false,
		"a computer that answers as the program does": true,
	} {
		t.Run(name, func(t *testing.T) {
			l := openLine(t, refuses)
			if open := l.dispatcher.OpenTunnels(); len(open) != 1 || open[0] != l.attempt {
				t.Fatalf("the tunnel is not open: %v", open)
			}
			status, began, ended, now := l.written(t)
			if status != "running" || began == nil || ended != nil {
				t.Errorf("the tunnel is open, and it is written down as %s, began %v, ended %v", status, began, ended)
			}
			since := now.Add(-300 * time.Millisecond)
			listed, err := l.store.(store.Overseer).Orders(t.Context(), store.WhichOrders{Machine: l.machine, Since: &since, Limit: 9})
			if err != nil {
				t.Fatal(err)
			}
			if len(listed) != 1 || listed[0].Customer != l.customer {
				t.Errorf("who used this computer a moment ago, while the tunnel was open: %+v; it was %s", listed, l.customer)
			}
		})
	}
}

func TestPostgres_AConnectionEndsWhenItEnds(t *testing.T) {
	theComputerGoes := func(t *testing.T, l *line) {
		l.leave()
		for since := time.Now(); l.dispatcher.ConnectionByProviderID(l.machine) != nil; time.Sleep(5 * time.Millisecond) {
			if time.Since(since) > 10*time.Second { // the next ping, at the latest
				t.Fatal("the service does not notice that the computer has gone")
			}
		}
	}
	for how, end := range map[string]func(t *testing.T, l *line){
		"the customer closes": func(_ *testing.T, l *line) { _ = l.client.Close() },
		"the computer closes": func(_ *testing.T, l *line) {
			_ = l.home.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_TunnelClose{TunnelClose: &workloadsv1.TunnelClose{AttemptId: &commonv1.UUID{Value: l.attempt}}}})
		},
		"the computer goes away, the customer sends": func(t *testing.T, l *line) {
			theComputerGoes(t, l)
			_, _ = l.client.Write([]byte("hello"))
		},
		"the computer goes away, nobody sends": theComputerGoes,
	} {
		t.Run(how, func(t *testing.T) {
			l := openLine(t, true)
			before, _, _, _ := l.written(t)
			_, _, _, at := l.written(t)
			end(t, l)
			_, _, _, known := l.written(t)
			status, _, ended, now := l.written(t)
			for ; ended == nil && now.Sub(known) < 6*time.Second; status, _, ended, now = l.written(t) {
				time.Sleep(20 * time.Millisecond)
			}
			if before != "running" || ended == nil {
				t.Fatalf("it was %s, and %v after its end it is %s and has no end", before, now.Sub(known), status)
			}
			if status != "succeeded" || ended.Before(at) || ended.Sub(known) > 2*time.Second {
				t.Errorf("%s, with an end %v after the real one", status, ended.Sub(known))
			}
			if how == "the computer goes away, nobody sends" { // the customer hears it too, and does not wait for nothing
				_ = l.client.SetReadDeadline(time.Now().Add(5 * time.Second))
				if _, err := io.ReadAll(l.client); err != nil {
					t.Errorf("the customer still waits: %v", err)
				}
			}
			l.refuse(&commonv1.UUID{Value: l.order}, &commonv1.UUID{Value: l.attempt}) // a late word of the computer
			time.Sleep(200 * time.Millisecond)
			if status, _, again, _ := l.written(t); status != "succeeded" || again == nil || !again.Equal(*ended) {
				t.Errorf("a late word made it %s with the end %v, not %v", status, again, ended)
			}
		})
	}
}
