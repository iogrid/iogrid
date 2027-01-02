// Package server — register-on-first-use decorator around the
// billing-svc APIKeyValidator (#690 D1).
//
// The mobile app generates its 16-digit account number CLIENT-SIDE
// (mobile/ios/src/lib/account.ts) under the Mullvad model (#569: the
// account number IS the credential) — but nothing ever registered it,
// so every fresh install's first connect 401'd (and, before #690 D2,
// silently). This decorator heals on touch: a Validate miss whose key
// LOOKS like a consumer account number triggers one
// RegisterConsumerAccount round-trip, then a single re-Validate.
// Non-consumer-shaped keys (iog_… workspace keys) pass through
// untouched, as do billing-svc outages (fail closed, same as the
// wrapped validator).
package server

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

var consumerNumberRe = regexp.MustCompile(`^[0-9]{16}$`)

// ConsumerRegisteringValidator decorates an APIKeyValidator with
// register-on-first-use for 16-digit consumer account numbers.
type ConsumerRegisteringValidator struct {
	inner   APIKeyValidator
	client  billingv1connect.ApiKeyServiceClient
	numbers newNumbers
	// Stopped says whether an administrator has stopped the new numbers of a network. nil: of none.
	Stopped func(ctx context.Context, network string) (bool, error)
}

// NewConsumerRegisteringValidator wraps inner; baseURL dials billing-svc
// (same endpoint the BillingValidator speaks to). httpClient nil → 3s
// timeout default. fromOneNetwork is how many new numbers one network can bring at once, and
// inAnHour how many more in each hour after that.
func NewConsumerRegisteringValidator(inner APIKeyValidator, baseURL string, httpClient connect.HTTPClient, fromOneNetwork, inAnHour int) *ConsumerRegisteringValidator {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 3 * time.Second}
	}
	return &ConsumerRegisteringValidator{
		inner:   inner,
		client:  billingv1connect.NewApiKeyServiceClient(httpClient, baseURL),
		numbers: newNumbers{atOnce: fromOneNetwork, inAnHour: inAnHour},
	}
}

// Validate implements APIKeyValidator.
func (v *ConsumerRegisteringValidator) Validate(ctx context.Context, apiKey string) (Key, error) {
	key, err := v.inner.Validate(ctx, apiKey)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, errInvalidKey) || !consumerNumberRe.MatchString(apiKey) {
		return Key{}, err
	}
	comes, _ := ctx.Value(comesFromKey{}).(comesFrom)
	counts := comes.counts(ctx)
	if v.Stopped != nil {
		if is, err := v.Stopped(ctx, counts); err != nil {
			return Key{}, err
		} else if is {
			return Key{}, errNetworkStopped
		}
	}
	if !v.numbers.oneMore(counts) {
		return Key{}, errTooManyNew
	}
	// Register-on-first-use (idempotent server-side; a lost race still
	// resolves to the same identity). Whoever hangs up does not stop it: what we give back
	// below would be a number that there is.
	if _, rerr := v.client.RegisterConsumerAccount(context.WithoutCancel(ctx), connect.NewRequest(&billingv1.RegisterConsumerAccountRequest{
		AccountNumber: apiKey,
	})); rerr != nil {
		// An answer that comes too late can be of a number that there is.
		if connect.CodeOf(rerr) != connect.CodeDeadlineExceeded {
			v.numbers.giveBack(counts)
		}
		// Fail closed, but say that nobody knows: the number may be good.
		return Key{}, fmt.Errorf("register an account number at billing-svc: %w", rerr)
	}
	return v.inner.Validate(ctx, apiKey)
}
