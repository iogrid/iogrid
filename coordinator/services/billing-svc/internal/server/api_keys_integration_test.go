//go:build integration

package server

import (
	"os"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// A key for one thing is good for nothing else, and a service that does not say what it is for never takes it.
func TestAKeyForOneThing(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	if err := shareddb.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	h := NewApiKeyHandler(store.New(pool))
	workspace, person := &commonv1.UUID{Value: uuid.NewString()}, &commonv1.UUID{Value: uuid.NewString()}
	create := func(scope string, by *commonv1.UUID) (*billingv1.CreateApiKeyResponse, error) {
		resp, err := h.CreateApiKey(t.Context(), connect.NewRequest(&billingv1.CreateApiKeyRequest{WorkspaceId: workspace, Label: "a key", Scope: scope, UserId: by}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	for _, c := range []struct {
		scope string
		by    *commonv1.UUID
		good  map[string]bool
	}{
		{"", person, map[string]bool{"": true, "ai": true, "programs": false}},
		{"", nil, map[string]bool{"": true, "ai": true, "programs": false}}, // as a gateway-bff from before makes it
		{"ai", person, map[string]bool{"": false, "ai": true, "programs": false, "AI": false}},
		{"programs", person, map[string]bool{"": false, "ai": false, "programs": true}},
	} {
		made, err := create(c.scope, c.by)
		if err != nil {
			t.Fatal(err)
		}
		if made.GetApiKey().GetScope() != c.scope {
			t.Errorf("made for %q, and says %q", c.scope, made.GetApiKey().GetScope())
		}
		ask := func(scope string) *billingv1.ValidateApiKeyResponse {
			resp, err := h.ValidateApiKey(t.Context(), connect.NewRequest(&billingv1.ValidateApiKeyRequest{ApiKey: made.GetPlaintextKey(), Scope: scope}))
			if err != nil {
				t.Fatal(err)
			}
			return resp.Msg
		}
		for scope, good := range c.good {
			got := ask(scope)
			if got.GetValid() != good {
				t.Errorf("a key for %q, asked for %q: %v", c.scope, scope, got)
			}
			if !good && (got.GetWorkspaceId() != nil || got.GetKeyId() != nil || got.GetUserId() != nil) {
				t.Errorf("a refusal names somebody: %v", got)
			}
			if good && (got.GetKeyId().GetValue() != made.GetApiKey().GetId().GetValue() || got.GetUserId().GetValue() != c.by.GetValue() ||
				got.GetWorkspaceId().GetValue() != workspace.GetValue()) {
				t.Errorf("whose key it is: %v", got)
			}
		}
		if _, err := h.RevokeApiKey(t.Context(), connect.NewRequest(&billingv1.RevokeApiKeyRequest{Id: made.GetApiKey().GetId()})); err != nil {
			t.Fatal(err)
		}
		if got := ask(c.scope); got.GetValid() {
			t.Errorf("a key that has ended: %v", got)
		}
	}
	for _, scope := range []string{"everything", "AI", "ai,programs", " "} {
		if _, err := create(scope, person); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("a key for %q: %v", scope, err)
		}
	}
	for _, nobody := range []string{"nobody", uuid.Nil.String()} {
		if _, err := create("ai", &commonv1.UUID{Value: nobody}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("made by %s: %v", nobody, err)
		}
	}
}
