package clients

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
)

// providers-svc and workloads-svc refuse callers without the service token, so
// it goes out on every call: unary and streaming, signed-in caller or not.
func TestServiceTokenOnEveryCall(t *testing.T) {
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got[r.URL.Path] = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	set := New(Config{ProvidersURL: srv.URL, WorkloadsURL: srv.URL, ServiceToken: "s3cret"}, nil)
	ctx := context.Background()

	_, _ = set.ProvidersRegistration.ListProviders(ctx, &providersv1.ListProvidersRequest{})
	_, _ = set.Workloads.ListWorkloads(ctx, &workloadsv1.ListWorkloadsRequest{})
	if s, err := set.ProvidersDashboard.StreamAuditEvents(ctx, &providersv1.StreamAuditEventsRequest{}); err == nil {
		s.Receive()
		_ = s.Close()
	}
	if s, err := set.Workloads.StreamWorkloadEvents(ctx, &workloadsv1.StreamWorkloadEventsRequest{}); err == nil {
		s.Receive()
		_ = s.Close()
	}
	if len(got) != 4 {
		t.Fatalf("%d calls arrived, want 4: %v", len(got), got)
	}
	for path, auth := range got {
		if auth != "Bearer s3cret" {
			t.Errorf("%s: Authorization %q", path, auth)
		}
	}
}
