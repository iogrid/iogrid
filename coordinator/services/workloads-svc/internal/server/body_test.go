package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The body of a call has a time limit. The Dispatch stream of a daemon and the feed of a
// workload's events go on when that is over.
func TestGuard_TimeLimitOfBodies(t *testing.T) {
	const limit = 300 * time.Millisecond
	g := startGuarded(t, svcToken, sharedserver.BodyWithin(limit))
	uid := func(v string) *commonv1.UUID { return &commonv1.UUID{Value: v} }
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	h2 := &http.Client{Transport: &http.Transport{Protocols: &p}}

	feeds := map[string]*connect.ServerStreamForClient[workloadsv1.WorkloadEvent]{}
	for name, client := range map[string]*http.Client{"HTTP/1": http.DefaultClient, "HTTP/2": h2} {
		ask := connect.NewRequest(&workloadsv1.StreamWorkloadEventsRequest{Id: uid(workA)})
		ask.Header().Set("Authorization", "Bearer "+svcToken)
		feed, err := workloadsv1connect.NewWorkloadSubmissionServiceClient(client, g.url).StreamWorkloadEvents(ctx, ask)
		if err != nil || !feed.Receive() {
			t.Fatalf("feed over %s: %v %v", name, err, feed.Err())
		}
		feeds[name] = feed
	}

	s := workloadsv1connect.NewWorkloadDispatchServiceClient(h2, g.url, connect.WithGRPC()).Dispatch(ctx)
	s.RequestHeader().Set("Authorization", "Bearer "+g.credA)
	frames := []*workloadsv1.DispatchFrame{
		{Frame: &workloadsv1.DispatchFrame_DaemonHello{DaemonHello: &workloadsv1.DaemonHello{
			ProviderId: uid(provA), EligibleTypes: []commonv1.WorkloadType{commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD},
		}}},
		{Frame: &workloadsv1.DispatchFrame_Ping{Ping: timestamppb.Now()}},
		{Frame: &workloadsv1.DispatchFrame_Ping{Ping: timestamppb.Now()}},
		{Frame: &workloadsv1.DispatchFrame_Update{Update: &workloadsv1.WorkloadStatusUpdate{
			WorkloadId: uid(workA), AttemptId: uid(attA), Status: workloadsv1.WorkloadStatus_WORKLOAD_STATUS_SUCCEEDED,
		}}},
	}
	for i, f := range frames {
		if err := s.Send(f); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		time.Sleep(limit / 2)
	}
	for g.status(t, workA) != store.StatusSucceeded {
		if ctx.Err() != nil {
			t.Fatal("a frame that came after the limit is lost")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for name, feed := range feeds {
		if !feed.Receive() || feed.Msg().GetNewStatus() != string(store.StatusSucceeded) {
			t.Errorf("feed over %s after the limit: %v, %v", name, feed.Msg(), feed.Err())
		}
		_ = feed.Close()
	}
	_ = s.CloseRequest()

	t.Run("a result takes longer than a call", func(t *testing.T) {
		file, parts := io.Pipe()
		go func() {
			for range 4 {
				_, _ = parts.Write([]byte("part"))
				time.Sleep(limit / 2)
			}
			_ = parts.Close()
		}()
		req, err := http.NewRequestWithContext(ctx, http.MethodPut,
			g.url+"/v1/providers/"+provB+"/assigned-workloads/"+attB+"/artifacts/App.ipa", file)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = 16
		req.Header.Set("Authorization", "Bearer "+g.credB)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if b, _ := io.ReadAll(resp.Body); !strings.HasSuffix(string(b), ": partpartpartpart") {
			t.Errorf("%s %s", resp.Status, b)
		}
	})

	for path, token := range map[string]string{
		"/v1/providers/" + provA + "/assigned-workloads/" + attA + "/status":  g.credA,
		"/v1/providers/" + provA + "/assigned-workloads/" + attA + "/logs":    g.credA,
		workloadsv1connect.WorkloadSubmissionServiceListWorkloadsProcedure:    svcToken,
		workloadsv1connect.WorkloadDispatchServiceDispatchProcedure:           "",
		"/v1/providers/" + provA + "/assigned-workloads/" + attA + "/unknown": "",
	} {
		body, half := io.Pipe()
		go func() { _, _ = half.Write([]byte("{")) }()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.url+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = 100
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		begin := time.Now()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		_ = resp.Body.Close()
		if took := time.Since(begin); resp.StatusCode < 400 || took > 5*time.Second {
			t.Errorf("%s: %s after %v", path, resp.Status, took)
		}
	}
}
