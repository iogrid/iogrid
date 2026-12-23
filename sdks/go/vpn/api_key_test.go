package vpn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The coordinator refuses session calls without the customer's API key.
func TestEveryCallCarriesTheAPIKey(t *testing.T) {
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got[r.Method+" "+r.URL.Path] = r.Header.Get("Authorization")
	}))
	defer srv.Close()
	c, ctx := NewBastionClient(srv.URL, "customer", "iog_key"), context.Background()
	c.sessionID = "s1"

	_, _ = c.requestSessionFromCoordinator(ctx, "us-east-1")
	_, _, _, _ = c.getProviderInfo(ctx, "s1")
	_ = c.confirmCandidate(ctx, "s1", &MockIceCandidate{})
	_ = c.bindCustomerWgKey(ctx, "s1", "k")
	_ = c.refreshSession(ctx, "s1", 1, 1)
	_, _ = c.callFailoverEndpoint(ctx, "test")
	_ = c.terminateSession(ctx, "s1", "test")
	if len(got) != 7 {
		t.Fatalf("%d calls, want 7: %v", len(got), got)
	}
	for call, auth := range got {
		if auth != "Bearer iog_key" {
			t.Errorf("%s: Authorization %q", call, auth)
		}
	}
}
