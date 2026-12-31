package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sync"
	"time"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/limit"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// billing lets the keys through that customers make on the website, as billing-svc has them.
type billing struct {
	client billingv1connect.ApiKeyServiceClient
	scope  string

	// good has the hash of each key that was good when we asked last. Such a key waits for nobody.
	good sync.Map
	// The others wait in one of two lines: open, and late for those from an address that has sent too many wrong
	// ones. They are not refused, because a good key can come from there too.
	open, late chan struct{}
	wrong      limit.Callers
}

// atOnce is how many questions about keys that we do not know are open at the same time, one of them from the late
// line: whoever makes keys up keeps the ledger, which is in the same service, from nothing. Each takes some
// milliseconds, and the next one waits for its turn.
const atOnce = 8

const patience = 3 * time.Second

// builds is the scope of a key that orders builds. No other key does, so the answer has to name it.
const builds = "builds"

// Billing asks billing-svc for each key. scope is what this service lets a key in for: a key that is good for
// something else alone is refused like an unknown one.
func Billing(baseURL, scope string, transport http.RoundTripper) Validator {
	return &billing{
		client: billingv1connect.NewApiKeyServiceClient(&http.Client{Timeout: patience, Transport: transport}, baseURL), scope: scope,
		open: make(chan struct{}, atOnce-1), late: make(chan struct{}, 1),
	}
}

type callerKey struct{}

// From is the context of a request for Validate: it has the address that the key comes from. A key without one
// counts for all whose address we do not know.
func From(r *http.Request) context.Context {
	return context.WithValue(r.Context(), callerKey{}, server.Caller(server.ClientIP(r.Header, r.RemoteAddr)))
}

// aKey is the form of a key from the website. Nothing else is worth a question: the account numbers of the
// VPN are in the same table and are no keys for this service.
var aKey = regexp.MustCompile(`^iog_[0-9a-f]{64}$`)

// Validate implements Validator.
func (v *billing) Validate(ctx context.Context, key string) (Identity, error) {
	if !aKey.MatchString(key) {
		return Identity{}, ErrInvalidKey
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	who, _ := ctx.Value(callerKey{}).(string)
	hash := sha256.Sum256([]byte(key))
	if _, known := v.good.Load(hash); !known {
		leave, err := v.wait(ctx, who)
		if err != nil {
			return Identity{}, err
		}
		defer leave()
	}
	id, err := v.ask(ctx, key)
	switch {
	case err == nil:
		v.good.Store(hash, nil)
	case errors.Is(err, ErrInvalidKey):
		v.good.Delete(hash)
		v.wrong.Allow(who) // it counts
	}
	return id, err
}

// wait is for a turn to ask. leave ends the turn.
func (v *billing) wait(ctx context.Context, who string) (leave func(), err error) {
	for {
		line := v.open
		if v.wrong.Full(who) {
			line = v.late
		}
		select {
		case line <- struct{}{}:
			if line == v.open && v.wrong.Full(who) { // since it began to wait: hundreds can come at once
				<-line
				continue
			}
			return func() { <-line }, nil
		case <-ctx.Done():
			return nil, cannotTell{fmt.Errorf("auth: too many keys are asked about: %w", ctx.Err())}
		}
	}
}

func (v *billing) ask(ctx context.Context, key string) (Identity, error) {
	answer, err := v.client.ValidateApiKey(ctx, connect.NewRequest(&billingv1.ValidateApiKeyRequest{ApiKey: key, Scope: v.scope}))
	if err != nil {
		return Identity{}, cannotTell{fmt.Errorf("auth: billing-svc does not say what a key is worth: %w", err)}
	}
	a := answer.Msg
	if !a.GetValid() || a.GetSuspended() {
		return Identity{}, ErrInvalidKey
	}
	if v.scope == builds && a.GetScope() != builds {
		// A billing-svc from before the keys for builds: it calls each key valid that names nothing, also one that was
		// given out for the VPN or the AI.
		return Identity{}, cannotTell{errors.New("auth: billing-svc does not say that the key is for builds")}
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
