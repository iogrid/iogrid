package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/handlers"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// An event of a partner goes on to billing-svc whole, or is refused with the reason. The
// other routes take the usual size, also of a caller without a login.
func TestBodies_HowLarge(t *testing.T) {
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = fmt.Fprint(w, "billing-svc got ", len(b))
	}))
	defer billing.Close()
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(LargerBodies))
	Mount(Deps{Config: &config.Config{ServiceToken: "s3cret"}, Clients: &clients.Set{
		BillingRaw: clients.IdentityRawForwarder{BaseURL: billing.URL, ServiceToken: "s3cret", HTTPClient: billing.Client()}}, Verifier: noJWT{},
		OffRamp: handlers.NewOffRampProxy(billing.URL, nil)})(r)
	for _, c := range []struct {
		path string
		size int
		want int
		text string
	}{
		{"/api/v1/webhooks/offramp/moonpay", 1 << 20, http.StatusOK, "billing-svc got 1048576"},
		{"/api/v1/webhooks/offramp/moonpay", 1<<20 + 1, http.StatusRequestEntityTooLarge, "larger than 1024 KB"},
		{"/api/v1/webhooks/ping", 1 << 20, http.StatusOK, "billing-svc got 1048576"},
		{"/api/v1/webhooks/ping", 1<<20 + 1, http.StatusRequestEntityTooLarge, "larger than 1024 KB"},
		{"/api/v1/account/sign-in/magic", 64<<10 + 1, http.StatusRequestEntityTooLarge, "larger than 64 KB"},
		{"/api/v1/transparency/publish", 64<<10 + 1, http.StatusRequestEntityTooLarge, "larger than 64 KB"},
		{"/api/v1/customer/builds/b/install-links", 64<<10 + 1, http.StatusRequestEntityTooLarge, "larger than 64 KB"},
		{"/api/v1/customer/workloads", 64<<10 + 1, http.StatusRequestEntityTooLarge, "larger than 64 KB"},
	} {
		body := strings.Repeat("x", c.size)
		for name, reader := range map[string]io.Reader{"its length": strings.NewReader(body), "no length": io.MultiReader(strings.NewReader(body))} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("POST", c.path, reader))
			if w.Code != c.want || !strings.Contains(w.Body.String(), c.text) {
				t.Errorf("%s with %d bytes and %s: %d %s", c.path, c.size, name, w.Code, w.Body)
			}
		}
	}

	// The addresses that a home does not serve are a long list.
	t.Setenv(auth.ServiceTokenEnv, "s3cret")
	for n, want := range map[int]string{8_000: "400 config.provider_id", 50_000: "413 the body of the request is larger than 1024 KB"} {
		body := `{"config":{"destinationPolicy":{"destinationBlocklist":["*.example.com"` + strings.Repeat(`,"*.tracker.example.com"`, n) + `]}}}`
		for name, reader := range map[string]io.Reader{"its length": strings.NewReader(body), "no length": io.MultiReader(strings.NewReader(body))} {
			req := httptest.NewRequest("POST", "/api/v1/provide/schedule", reader)
			req.Header.Set("Authorization", "Bearer s3cret")
			req.Header.Set(auth.ServiceUserIDHeader, "11111111-1111-1111-1111-111111111111")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			var got struct{ Message string }
			_ = json.Unmarshal(w.Body.Bytes(), &got)
			if s := fmt.Sprint(w.Code, " ", got.Message); !strings.HasPrefix(s, want) {
				t.Errorf("a schedule with %d addresses and %s: %s, want %s", n, name, s, want)
			}
		}
	}
}
