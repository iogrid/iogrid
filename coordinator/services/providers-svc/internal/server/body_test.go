package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The body of a call has a time limit. The heartbeats of a daemon and the feed of its events
// go on when that is over.
func TestGuard_TimeLimitOfBodies(t *testing.T) {
	const limit = 300 * time.Millisecond
	base, st := startGuarded(t, svcToken, sharedserver.BodyWithin(limit))
	id, cred := pair(t, base, st, "mac-a")
	uid := &commonv1.UUID{Value: id}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	h2 := &http.Client{Transport: &http.Transport{Protocols: &p}}

	beats := providersv1connect.NewSchedulingServiceClient(h2, base, connect.WithGRPC()).StreamHeartbeats(ctx)
	beats.RequestHeader().Set("Authorization", "Bearer "+cred)
	for i := range 4 {
		if err := beats.Send(&providersv1.Heartbeat{ProviderId: uid}); err != nil {
			t.Fatalf("heartbeat %d: %v", i, err)
		}
		if _, err := beats.Receive(); err != nil {
			t.Fatalf("answer to heartbeat %d: %v", i, err)
		}
		time.Sleep(limit / 2)
	}
	_ = beats.CloseRequest()

	for name, client := range map[string]*http.Client{"HTTP/1": http.DefaultClient, "HTTP/2": h2} {
		ask := connect.NewRequest(&providersv1.StreamAuditEventsRequest{ProviderId: uid})
		ask.Header().Set("Authorization", "Bearer "+svcToken)
		feed, err := providersv1connect.NewDashboardServiceClient(client, base).StreamAuditEvents(ctx, ask)
		if err != nil || !feed.Receive() {
			t.Fatalf("feed over %s: %v %v", name, err, feed.Err())
		}
		time.Sleep(2 * limit)
		if err := st.AppendAuditEvent(ctx, store.AuditEvent{ProviderID: id, Kind: "EVENT_KIND_ABUSE_FLAGGED"}); err != nil {
			t.Fatal(err)
		}
		if !feed.Receive() || feed.Msg().GetKind() != providersv1.EventKind_EVENT_KIND_ABUSE_FLAGGED {
			t.Errorf("feed over %s after the limit: %v, %v", name, feed.Msg(), feed.Err())
		}
		_ = feed.Close()
	}

	const late = `{"error":"the body of the request did not arrive in time"}` + "\n"
	for path, token := range map[string]string{
		"/api/v1/providers/pair":                                           "",
		"/api/v1/providers/" + id + "/capabilities":                        cred,
		providersv1connect.ProviderRegistrationServiceGetProviderProcedure: svcToken,
		providersv1connect.SchedulingServiceStreamHeartbeatsProcedure:      "",
	} {
		body, half := io.Pipe()
		go func() { _, _ = half.Write([]byte("{")) }()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, body)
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
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if took := time.Since(begin); resp.StatusCode < 400 || took > 5*time.Second {
			t.Errorf("%s: %s after %v", path, resp.Status, took)
		}
		// The daemon asks again after a 408 only.
		if strings.HasPrefix(path, "/api/") && (resp.StatusCode != http.StatusRequestTimeout || string(b) != late) {
			t.Errorf("%s: %s %s", path, resp.Status, b)
		}
	}
}
