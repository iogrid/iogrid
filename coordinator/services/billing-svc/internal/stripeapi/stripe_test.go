package stripeapi

import (
	"context"
	"testing"

	"github.com/stripe/stripe-go/v79"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
)

// fakeBackend implements Backend without any HTTP traffic.
type fakeBackend struct {
	customers map[string]*stripe.Customer
	sessions  []*stripe.CheckoutSession
	portals   []*stripe.BillingPortalSession

	checkoutErr error
	customerErr error
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		customers: map[string]*stripe.Customer{},
	}
}

func (f *fakeBackend) NewCheckoutSession(_ context.Context, p *stripe.CheckoutSessionParams) (*stripe.CheckoutSession, error) {
	if f.checkoutErr != nil {
		return nil, f.checkoutErr
	}
	sess := &stripe.CheckoutSession{ID: "cs_test_123", URL: "https://stripe.test/checkout/cs_test_123"}
	if p.Metadata != nil {
		sess.Metadata = p.Metadata
	}
	f.sessions = append(f.sessions, sess)
	return sess, nil
}

func (f *fakeBackend) NewBillingPortalSession(_ context.Context, p *stripe.BillingPortalSessionParams) (*stripe.BillingPortalSession, error) {
	sess := &stripe.BillingPortalSession{ID: "bps_test", URL: "https://stripe.test/portal/bps_test", Customer: *p.Customer}
	f.portals = append(f.portals, sess)
	return sess, nil
}

func (f *fakeBackend) NewCustomer(_ context.Context, p *stripe.CustomerParams) (*stripe.Customer, error) {
	if f.customerErr != nil {
		return nil, f.customerErr
	}
	c := &stripe.Customer{ID: "cus_test_" + randID(), Metadata: p.Metadata}
	f.customers[c.ID] = c
	return c, nil
}

var counter int

func randID() string {
	counter++
	return string(rune('a' + counter%26))
}

// ── tests ──────────────────────────────────────────────────────────

func TestServiceCreateCheckoutSession_StripeDisabled(t *testing.T) {
	cfg := &config.Config{}
	svc := NewWithBackend(cfg, nil, newFakeBackend())
	_, err := svc.CreateCheckoutSession(context.Background(), uuidNew(t), "STARTER", "https://a", "https://b")
	if !IsStripeDisabled(err) {
		t.Fatalf("expected disabled err, got %v", err)
	}
}

func TestServiceCreateCheckoutSession_MissingPriceID(t *testing.T) {
	cfg := &config.Config{
		StripeSecretKey: "sk_test",
		StripePriceIDs:  map[string]string{},
	}
	be := newFakeBackend()
	svc := NewWithBackend(cfg, nil, be)
	_, err := svc.CreateCheckoutSession(context.Background(), uuidNew(t), "STARTER", "https://a", "https://b")
	if err == nil {
		t.Fatalf("expected error about missing price id")
	}
}

// TestMetadataUUID exercises the helper that validates webhook envelopes.
func TestMetadataUUID(t *testing.T) {
	_, err := metadataUUID(nil, "workspace_id")
	if err == nil {
		t.Errorf("expected error on nil metadata")
	}
	_, err = metadataUUID(map[string]string{"workspace_id": ""}, "workspace_id")
	if err == nil {
		t.Errorf("expected error on empty value")
	}
	id := uuidNew(t).String()
	v, err := metadataUUID(map[string]string{"workspace_id": id}, "workspace_id")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if v.String() != id {
		t.Errorf("uuid mismatch")
	}
}
