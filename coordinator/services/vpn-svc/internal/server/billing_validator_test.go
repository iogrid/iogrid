package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
)

type keysOfBilling struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	valid bool
}

func (k *keysOfBilling) ValidateApiKey(
	_ context.Context, _ *connect.Request[billingv1.ValidateApiKeyRequest],
) (*connect.Response[billingv1.ValidateApiKeyResponse], error) {
	return connect.NewResponse(&billingv1.ValidateApiKeyResponse{
		Valid: k.valid, WorkspaceId: &commonv1.UUID{Value: "ws-ada"}, UserId: &commonv1.UUID{Value: "ada"},
	}), nil
}

// A key that worked a moment ago begins no session once billing-svc calls it revoked.
func TestBillingValidator_RevokedKeyEndsAtOnce(t *testing.T) {
	keys := &keysOfBilling{valid: true}
	_, handler := billingv1connect.NewApiKeyServiceHandler(keys)
	billing := httptest.NewServer(handler)
	defer billing.Close()
	v := NewBillingValidator(billing.URL, billing.Client())

	if key, err := v.Validate(t.Context(), "sk_ada"); err != nil || key.Workspace != "ws-ada" || key.Maker != "ada" {
		t.Fatalf("a good key: %+v %v", key, err)
	}
	keys.valid = false
	if _, err := v.Validate(t.Context(), "sk_ada"); !errors.Is(err, errInvalidKey) {
		t.Fatalf("the same key after it was revoked: %v, want %v", err, errInvalidKey)
	}
}
