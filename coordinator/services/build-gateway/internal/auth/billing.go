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
	open   chan struct{}
}

// atOnce is how many questions are open at the same time: whoever makes keys up keeps the ledger, which is in
// the same service, from nothing. Each takes some milliseconds, and the next one waits for its turn.
const atOnce = 8

const patience = 3 * time.Second

// Billing asks billing-svc for each key. scope is what this service lets a key in for: a key that is good for
// something else alone is refused like an unknown one.
func Billing(baseURL, scope string, transport http.RoundTripper) Validator {
	return billing{billingv1connect.NewApiKeyServiceClient(&http.Client{Timeout: patience, Transport: transport}, baseURL), scope, make(chan struct{}, atOnce)}
}

// aKey is the form of a key from the website. Nothing else is worth a question: the account numbers of the
// VPN are in the same table and are no keys for this service.
var aKey = regexp.MustCompile(`^iog_[0-9a-f]{64}$`)

// Validate implements Validator.
func (v billing) Validate(ctx context.Context, key string) (Identity, error) {
	if !aKey.MatchString(key) {
		return Identity{}, ErrInvalidKey
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	select {
	case v.open <- struct{}{}:
		defer func() { <-v.open }()
	case <-ctx.Done():
		return Identity{}, cannotTell{fmt.Errorf("auth: too many keys are asked about: %w", ctx.Err())}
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
	if id.UserID == "" {
		// Nobody could tell a call at one's own computer, which is free, from one that its owner earns from: the
		// customer would pay, and the owner would never get his part. A new key has its maker.
		return Identity{}, ErrInvalidKey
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

// Customers lets in whoever has a key of the settings, or one from the website that is good for scope, as long as
// the workspace and the person are there (WhileOpen). A key from the website is remembered for some seconds, for
// this scope alone: each door has Customers of its own, so what one of them lets in opens no other.
func Customers(settings Validator, billingURL, scope string, transport http.RoundTripper, closed func(ctx context.Context, id string) (bool, error)) Validator {
	return WhileOpen(Beside(settings, NewCachingValidator(Billing(billingURL, scope, transport), 0)), closed)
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
