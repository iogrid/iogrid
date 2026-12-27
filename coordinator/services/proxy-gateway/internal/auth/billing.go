// Package auth — Connect implementation backed by billing-svc.ValidateApiKey.
package auth

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
)

// Connect is a Validator backed by billing-svc's ValidateApiKey RPC. It asks at every new
// connection and remembers no key: a key that is revoked, or whose account is deleted, opens
// none from that moment on.
type Connect struct {
	client billingv1connect.ApiKeyServiceClient
}

// NewConnect creates a Connect Validator dialling billing-svc at baseURL.
// When httpClient is nil a default 3-second-timeout client is used.
func NewConnect(baseURL string, httpClient connect.HTTPClient) *Connect {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 3 * time.Second}
	}
	return &Connect{
		client: billingv1connect.NewApiKeyServiceClient(httpClient, baseURL),
	}
}

// Validate resolves the API key against billing-svc. Unknown or revoked keys return ErrInvalidKey;
// suspended workspaces return ErrSuspended. While billing-svc does not say,
// no key lets traffic through, but that is another error: the key may be good.
func (c *Connect) Validate(ctx context.Context, apiKey string) (*Customer, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, ErrInvalidKey
	}

	resp, err := c.client.ValidateApiKey(ctx, connect.NewRequest(&billingv1.ValidateApiKeyRequest{
		ApiKey: apiKey,
	}))
	if err != nil {
		return nil, fmt.Errorf("auth: billing-svc does not say what a key is worth: %w", err)
	}
	r := resp.Msg

	if !r.GetValid() {
		return nil, ErrInvalidKey
	}
	if r.GetSuspended() {
		return nil, ErrSuspended
	}

	return &Customer{
		WorkspaceID:       uuidValue(r.GetWorkspaceId()),
		CustomerID:        uuidValue(r.GetCustomerId()),
		Tier:              tierString(r.GetTier()),
		AllowedCategories: r.GetAllowedCategories(),
		GeoTarget:         r.GetGeoTarget(),
		KYCVerified:       r.GetKycVerified(),
		ResolvedAt:        time.Now(),
	}, nil
}

// uuidValue safely dereferences a *commonv1.UUID, returning "" for nil.
func uuidValue(u interface{ GetValue() string }) string {
	if u == nil {
		return ""
	}
	return u.GetValue()
}

// tierString maps a SubscriptionTier proto enum to the lowercase label
// the rest of proxy-gateway uses in audit logs and rate-limit lookups.
func tierString(t billingv1.SubscriptionTier) string {
	switch t {
	case billingv1.SubscriptionTier_SUBSCRIPTION_TIER_PAYG:
		return "payg"
	case billingv1.SubscriptionTier_SUBSCRIPTION_TIER_STARTER:
		return "starter"
	case billingv1.SubscriptionTier_SUBSCRIPTION_TIER_GROWTH:
		return "growth"
	case billingv1.SubscriptionTier_SUBSCRIPTION_TIER_ENTERPRISE:
		return "enterprise"
	default:
		return "free"
	}
}
