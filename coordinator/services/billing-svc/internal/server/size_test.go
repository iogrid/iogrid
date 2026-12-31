package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stripe/stripe-go/v79"
	"github.com/stripe/stripe-go/v79/webhook"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/offramp"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/stripeapi"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// An event of a partner is taken up to 1 MB. Above it the partner hears why.
func TestWebhooks_HowLarge(t *testing.T) {
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(LargerBodies))
	const secret = "whsec_test"
	Mount(Deps{
		Store:   store.New(nil),
		Stripe:  stripeapi.New(&config.Config{StripeSecretKey: "sk_test", StripeWebhookSecret: secret}, nil),
		OffRamp: offramp.NewService(offramp.NewRegistry(), nil, nil),
		Credit:  &CreditDeps{ServiceToken: "token", Ping: ping.NewShop(ping.Settings{}, nil, nil)},
	})(r)
	event := func(n int) string {
		return `{"object":"event","api_version":"` + stripe.APIVersion + `","type":"a.new.one","pad":"` + strings.Repeat("x", n) + `"}`
	}
	for _, c := range []struct {
		path string
		size int
		want int
	}{
		{"/v1/stripe/webhook", 200 << 10, http.StatusOK},
		{"/v1/stripe/webhook", 1 << 20, http.StatusRequestEntityTooLarge},
		{"/v1/offramp/webhook/nobody", 200 << 10, http.StatusNotFound}, // read, and then its partner is looked up
		{"/v1/offramp/webhook/nobody", 1 << 20, http.StatusRequestEntityTooLarge},
		{"/v1/credit/ping/events", 200 << 10, http.StatusNotFound}, // read, and this installation has no Ping
		{"/v1/credit/ping/events", 1 << 20, http.StatusRequestEntityTooLarge},
		{"/v1/stripe/webhook/more", 200 << 10, http.StatusRequestEntityTooLarge},
	} {
		body := event(c.size)
		for name, reader := range map[string]io.Reader{"its length": strings.NewReader(body), "no length": io.MultiReader(strings.NewReader(body))} {
			req := httptest.NewRequest("POST", c.path, reader)
			req.Header.Set("Authorization", "Bearer token")
			req.Header.Set("Stripe-Signature", webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(body), Secret: secret}).Header)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != c.want || (w.Code == http.StatusRequestEntityTooLarge && !strings.Contains(w.Body.String(), "the body of the request is larger than ")) {
				t.Errorf("%s with %d bytes and %s: %d %s, want %d", c.path, len(body), name, w.Code, w.Body, c.want)
			}
		}
	}
}
