package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
)

// billing lets the keys through that customers make on the website, as billing-svc has them.
type billing struct {
	client billingv1connect.ApiKeyServiceClient
	scope  string
}

// Billing asks billing-svc for each key. scope is what this service lets a key in for: a key that is good for
// something else alone is refused like an unknown one.
func Billing(baseURL, scope string, transport http.RoundTripper) Validator {
	return billing{billingv1connect.NewApiKeyServiceClient(&http.Client{Timeout: 3 * time.Second, Transport: transport}, baseURL), scope}
}

// aKey is the form of a key from the website. Nothing else is worth a question: the account numbers of the
// VPN are in the same table and are no keys for this service.
var aKey = regexp.MustCompile(`^iog_[0-9a-f]{64}$`)

// Validate implements Validator.
func (v billing) Validate(ctx context.Context, key string) (Identity, error) {
	if !aKey.MatchString(key) {
		return Identity{}, ErrInvalidKey
	}
	answer, err := v.client.ValidateApiKey(ctx, connect.NewRequest(&billingv1.ValidateApiKeyRequest{ApiKey: key, Scope: v.scope}))
	if err != nil {
		return Identity{}, cannotTell{fmt.Errorf("auth: billing-svc does not say what a key is worth: %w", err)}
	}
	a := answer.Msg
	if !a.GetValid() || a.GetSuspended() {
		return Identity{}, ErrInvalidKey
	}
	id := Identity{WorkspaceID: a.GetWorkspaceId().GetValue(), UserID: a.GetUserId().GetValue(), KeyName: a.GetKeyId().GetValue(), Plan: plan(a.GetTier())}
	if id.WorkspaceID == "" || id.KeyName == "" {
		// A billing-svc from before this version. Without its id the limits of a key would be those of all.
		return Identity{}, cannotTell{errors.New("auth: billing-svc does not name the key")}
	}
	return id, nil
}

func plan(t billingv1.SubscriptionTier) string {
	switch t {
	case billingv1.SubscriptionTier_SUBSCRIPTION_TIER_ENTERPRISE:
		return "enterprise"
	case billingv1.SubscriptionTier_SUBSCRIPTION_TIER_STARTER, billingv1.SubscriptionTier_SUBSCRIPTION_TIER_GROWTH:
		return "pro"
	default:
		return "free"
	}
}

// Beside asks first, and then only for a key that first does not know. While then does not answer, the keys of
// first go on.
func Beside(first, then Validator) Validator { return beside{first, then} }

type beside struct{ first, then Validator }

// Validate implements Validator.
func (v beside) Validate(ctx context.Context, key string) (Identity, error) {
	id, err := v.first.Validate(ctx, key)
	if errors.Is(err, ErrInvalidKey) {
		return v.then.Validate(ctx, key)
	}
	return id, err
}
