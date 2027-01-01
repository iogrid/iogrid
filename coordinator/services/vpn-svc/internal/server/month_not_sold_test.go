package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// Nobody stands before a closed door that he cannot pay to open; what he uses is still counted.
func TestTheLimitStopsNobodyWhileNoMonthIsSold(t *testing.T) {
	customer, provider := uuid.New(), uuid.New()
	keys := &fakeValidator{valid: map[string]struct{ ws, cust, tier string }{
		"iog_free": {uuid.NewString(), customer.String(), "SUBSCRIPTION_TIER_FREE"},
	}}
	for name, want := range map[string]int{"sold": http.StatusTooManyRequests, "not sold": http.StatusCreated} {
		t.Run(name, func(t *testing.T) {
			var v APIKeyValidator = keys
			if name == "not sold" {
				v = MonthNotSold{keys}
			}
			srv, st := bootWithValidator(t, v)
			st.(*store.Memory).SeedProvider(provider, "us-east-1", "healthy")
			if err := st.CreateSession(t.Context(), &store.Session{
				ID: uuid.New(), CustomerID: customer, Region: "us-east-1", PrimaryProvider: provider, CurrentProvider: provider,
				BytesIn: FreeTierQuotaBytes + 1, CreatedAt: time.Now(), LastActivityAt: time.Now(),
			}); err != nil {
				t.Fatal(err)
			}
			resp, body := postJSON(t, srv.URL+"/v1/vpn/sessions", map[string]string{
				"customer_id": customer.String(), "region": "us-east-1", "api_key": "iog_free",
			})
			if resp.StatusCode != want {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, want, body)
			}
			if used, err := st.SumCustomerBytesThisMonth(t.Context(), customer); err != nil || used != FreeTierQuotaBytes+1 {
				t.Fatalf("used %d, %v", used, err)
			}
		})
	}
}

func TestAWrongKeyStaysWrongWhileNoMonthIsSold(t *testing.T) {
	keys := &fakeValidator{valid: map[string]struct{ ws, cust, tier string }{
		"iog_paid": {"w", "c", "SUBSCRIPTION_TIER_GROWTH"},
	}}
	if key, err := (MonthNotSold{keys}).Validate(context.Background(), "iog_paid"); err != nil || key.Tier != "SUBSCRIPTION_TIER_GROWTH" {
		t.Fatalf("a plan stays what it is: %q, %v", key.Tier, err)
	}
	if key, err := (MonthNotSold{keys}).Validate(context.Background(), "wrong"); err == nil || key.Tier != "" {
		t.Fatalf("%q, %v", key.Tier, err)
	}
}
