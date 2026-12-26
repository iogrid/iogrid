package phones_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/phones"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// Every route for gateway-bff counts who calls (ADR 0004, section 8). The one for a browser does not.
func TestWhoCallsIsCounted(t *testing.T) {
	cluster := workloadtest.New(t)
	cluster.Setenv(t, workload.BuildGateway)
	r := chi.NewRouter()
	phones.HTTP{Token: "s3cret", Callers: workload.NewReceiver(workload.BuildGateway, slog.New(slog.DiscardHandler))}.Mount(r)
	const id = "0123456789abcdef0123456789abcdef"
	inside := 0
	_ = chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		call := func() *http.Request {
			return httptest.NewRequest(method, strings.NewReplacer("{workspace}", "ws", "{id}", id, "{visit}", id).Replace(strings.TrimSuffix(route, "/")), nil)
		}
		if !strings.HasPrefix(route, "/internal/") {
			cluster.NoDoor(t, workload.BuildGateway, r, call)
			return nil
		}
		inside++
		cluster.Door(t, workload.BuildGateway, r, func() *http.Request {
			req := call()
			req.Header.Set("Authorization", "Bearer s3cret")
			return req
		}, "Authorization", workload.GatewayBFF)
		return nil
	})
	if inside != 16 {
		t.Errorf("%d routes for gateway-bff, and the lists at Mount and mountLinks have 16", inside)
	}
}
