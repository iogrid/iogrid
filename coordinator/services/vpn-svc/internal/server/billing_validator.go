// Package server — billing-svc-backed APIKeyValidator for vpn-svc.
//
// Reuses the same ValidateApiKey Connect-RPC contract that proxy-gateway
// already speaks (see coordinator/services/proxy-gateway/internal/auth/
// billing.go). It asks at every POST /v1/vpn/sessions and remembers no key: a key that is
// revoked, or whose account is deleted, begins no session from that moment on.
//
// Refs #531.
package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
)

// errInvalidKey is returned for a key that billing-svc knows is not valid (revoked,
// unknown, expired): 401, without the reason. While billing-svc does not say, nobody gets
// in either, but that is another error: the key may be good, and 401 would end a session
// that a second try keeps.
var errInvalidKey = errors.New("invalid api key")

// BillingValidator authenticates raw API keys against billing-svc.ValidateApiKey.
type BillingValidator struct {
	client billingv1connect.ApiKeyServiceClient
}

// NewBillingValidator dials billing-svc at baseURL (e.g. http://billing-svc.iogrid.svc.cluster.local:8080).
// httpClient nil → 3s timeout default.
func NewBillingValidator(baseURL string, httpClient connect.HTTPClient) *BillingValidator {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 3 * time.Second}
	}
	return &BillingValidator{
		client: billingv1connect.NewApiKeyServiceClient(httpClient, baseURL),
	}
}

// Validate implements APIKeyValidator. Returns the resolved
// workspace ID, customer ID, and subscription tier string (matches
// the proto enum string form — e.g. "SUBSCRIPTION_TIER_STARTER").
// vpn-svc uses tier for free-tier quota enforcement (#548).
func (v *BillingValidator) Validate(ctx context.Context, apiKey string) (string, string, string, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return "", "", "", errInvalidKey
	}

	resp, err := v.client.ValidateApiKey(ctx, connect.NewRequest(&billingv1.ValidateApiKeyRequest{
		ApiKey: apiKey,
	}))
	if err != nil {
		return "", "", "", fmt.Errorf("billing-svc does not say what an API key is worth: %w", err)
	}
	r := resp.Msg
	if !r.GetValid() || r.GetSuspended() {
		return "", "", "", errInvalidKey
	}

	wsID := ""
	if u := r.GetWorkspaceId(); u != nil {
		wsID = u.GetValue()
	}
	custID := ""
	if u := r.GetCustomerId(); u != nil {
		custID = u.GetValue()
	}
	return wsID, custID, r.GetTier().String(), nil
}
