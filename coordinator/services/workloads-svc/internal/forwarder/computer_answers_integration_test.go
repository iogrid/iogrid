//go:build integration

package forwarder

import (
	"context"
	"crypto/tls"
	"fmt"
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

// The real stream, the real forwarder and a real database. Only the computer is made up. It answers an order of the
// proxy as daemon/crates/core/src/workloads.rs does: "rejected", and carries the tunnel all the same.
func TestPostgres_AConnectionIsOpenForAsLongAsItCarries(t *testing.T) {
	for name, c := range map[string]struct {
		refuses bool
	}{
		"a computer that says nothing":                {},
		"a computer that answers as the program does": {refuses: true},
	} {
		t.Run(name, func(t *testing.T) { isInTheBook(t, c.refuses) })
	}
}

func isInTheBook(t *testing.T, refuses bool) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("no DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	if err := db.Apply(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.NewPostgres(pool)
	d := dispatcher.New(st, nil)
	mux := http.NewServeMux()
	mux.Handle(workloadsv1connect.NewWorkloadDispatchServiceHandler(handlers.NewDispatchHandler(st, d, nil)))
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	defer srv.Close()

	machine, customer := uuid.NewString(), uuid.NewString()
	client := &http.Client{Transport: &http2.Transport{AllowHTTP: true, DialTLSContext: func(_ context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
		return net.Dial(network, addr)
	}}}
	stream := workloadsv1connect.NewWorkloadDispatchServiceClient(client, srv.URL).Dispatch(ctx)
	if err := stream.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_DaemonHello{DaemonHello: &workloadsv1.DaemonHello{
		ProviderId: &commonv1.UUID{Value: machine}, EligibleTypes: []commonv1.WorkloadType{commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH}, MaxConcurrent: 4,
	}}}); err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 1)
	go func() {
		for {
			f, err := stream.Receive()
			if err != nil {
				return
			}
			if a := f.GetAssignment(); a != nil && refuses {
				time.Sleep(40 * time.Millisecond) // the way to a home and back
				_ = stream.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_Update{Update: &workloadsv1.WorkloadStatusUpdate{
					WorkloadId: a.GetWorkload().GetId(), AttemptId: a.GetAttemptId(), Status: workloadsv1.WorkloadStatus_WORKLOAD_STATUS_REJECTED,
					Note: "unsupported_workload_type:BANDWIDTH", ExitCode: -1,
				}}})
			}
			if o := f.GetTunnelOpen(); o != nil {
				opened <- o.GetAttemptId().GetValue()
			}
		}
	}()

	f := New(Options{ListenAddr: "127.0.0.1:0", Dispatcher: d, Book: st.(Book)})
	f.sayEvery = 200 * time.Millisecond // instead of a minute
	addr, err := f.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.drainLimit = 0
	defer f.Close()

	sub := handlers.NewSubmissionHandler(st, d, nil)
	order, attempt := "", ""
	for order == "" {
		resp, err := sub.SubmitWorkload(ctx, connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: &workloadsv1.Workload{
			WorkspaceId: &commonv1.UUID{Value: customer}, Type: commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH,
			Payload: &workloadsv1.Workload_Bandwidth{Bandwidth: &workloadsv1.BandwidthRequest{TargetUrl: "https://example.org/"}},
		}}))
		if err != nil {
			t.Fatal(err)
		}
		id := resp.Msg.GetWorkload().GetId().GetValue()
		if pool.QueryRow(ctx, `SELECT id::text FROM workload_assignments WHERE workload_id = $1`, id).Scan(&attempt) == nil {
			order = id
		} else {
			time.Sleep(50 * time.Millisecond) // the stream is not there yet
		}
	}
	c, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "IOGRID-TUN/1 %s example.org:443\n", attempt)
	select {
	case got := <-opened:
		if got != attempt {
			t.Fatalf("opened %s, not %s", got, attempt)
		}
	case <-ctx.Done():
		t.Fatal("the tunnel was not opened")
	}

	time.Sleep(1500 * time.Millisecond) // seven times "still open"
	if open := d.OpenTunnels(); len(open) != 1 || open[0] != attempt {
		t.Fatalf("the tunnel is not open: %v", open)
	}
	var status string
	var began, ended *time.Time
	var now time.Time
	if err := pool.QueryRow(ctx, `SELECT status, started_at, finished_at, now() FROM workloads WHERE id = $1`, order).Scan(&status, &began, &ended, &now); err != nil {
		t.Fatal(err)
	}
	t.Logf("the tunnel is open. The book says: %s, began %v, ended %v, and now it is %v", status, began, ended, now)
	since := now.Add(-500 * time.Millisecond)
	listed, err := st.(interface {
		Orders(context.Context, store.WhichOrders) ([]store.Order, error)
	}).Orders(ctx, store.WhichOrders{Machine: machine, Since: &since, Limit: 9})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Customer != customer {
		t.Errorf("who used this computer half a second ago, while the tunnel was open: %+v; it was %s", listed, customer)
	}
}
