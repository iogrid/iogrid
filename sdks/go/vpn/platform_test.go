package vpn

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Without routes the traffic would stay outside the tunnel: Connect says so
// and asks the coordinator for nothing.
func TestConnectRefusesWithoutRoutes(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer srv.Close()
	defer func(was string) { platform = was }(platform)

	for _, platform = range []string{"darwin", "windows"} {
		tunnels := NewMockTunnelManager()
		err := NewBastionClientWith(srv.URL, "customer", "iog_key", tunnels).Connect(context.Background(), "us-east-1")
		if !errors.Is(err, ErrPlatform) {
			t.Errorf("%s: Connect returned %v, want ErrPlatform", platform, err)
		}
		if len(tunnels.interfaces) != 0 {
			t.Errorf("%s: Connect made an interface", platform)
		}
	}
	if calls != 0 {
		t.Errorf("Connect asked the coordinator %d times", calls)
	}
}
