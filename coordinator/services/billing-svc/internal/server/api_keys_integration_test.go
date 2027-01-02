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
	h := keysOf(t)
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
		{"", person, map[string]bool{"": true, "ai": true, "programs": false, "builds": false}},
		{"", nil, map[string]bool{"": true, "ai": true, "programs": false, "builds": false}}, // as a gateway-bff from before makes it
		{"ai", person, map[string]bool{"": false, "ai": true, "programs": false, "builds": false, "AI": false}},
		{"programs", person, map[string]bool{"": false, "ai": false, "programs": true, "builds": false}},
		{"builds", person, map[string]bool{"": false, "ai": false, "programs": false, "builds": true}},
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
			if good != (got.GetScope() == c.scope) && c.scope != "" {
				t.Errorf("a key for %q says that it is for %q", c.scope, got.GetScope())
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
	for _, c := range []struct {
		scope string
		limit int64
		good  bool
	}{{"builds", 5e9, true}, {"builds", 0, true}, {"builds", -1, false}, {"", 5e9, false}, {"ai", 5e9, false}} {
		resp, err := h.CreateApiKey(t.Context(), connect.NewRequest(&billingv1.CreateApiKeyRequest{WorkspaceId: workspace, Label: "a limit", Scope: c.scope, UserId: person, DailyLimit: c.limit}))
		if !c.good {
			if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("a key for %q with the limit %d: %v", c.scope, c.limit, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		list, err := h.ListApiKeys(t.Context(), connect.NewRequest(&billingv1.ListApiKeysRequest{WorkspaceId: workspace}))
		if err != nil || resp.Msg.GetApiKey().GetDailyLimit() != c.limit || list.Msg.GetApiKeys()[0].GetDailyLimit() != c.limit {
			t.Errorf("made with the limit %d: %v, and in the list %v, %v", c.limit, resp.Msg, list, err)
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

// Somebody with many devices can list and end every one of them: page after page, each key once.
func TestTheListOfKeysHasPages(t *testing.T) {
	h, workspace := keysOf(t), &commonv1.UUID{Value: uuid.NewString()}
	made := map[string]bool{}
	for range 5 {
		resp, err := h.CreateApiKey(t.Context(), connect.NewRequest(&billingv1.CreateApiKeyRequest{WorkspaceId: workspace, Label: "one",
			Scope: "vpn", UserId: &commonv1.UUID{Value: uuid.NewString()}}))
		if err != nil {
			t.Fatal(err)
		}
		made[resp.Msg.GetApiKey().GetId().GetValue()] = true
	}
	page := func(size int32, token string) *billingv1.ListApiKeysResponse {
		t.Helper()
		resp, err := h.ListApiKeys(t.Context(), connect.NewRequest(&billingv1.ListApiKeysRequest{WorkspaceId: workspace,
			Page: &commonv1.PageRequest{PageSize: size, PageToken: token}}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}
	token := ""
	for _, want := range []int{2, 2, 1} {
		got := page(2, token)
		if len(got.GetApiKeys()) != want {
			t.Fatalf("a page of %d, wanted %d", len(got.GetApiKeys()), want)
		}
		for _, k := range got.GetApiKeys() {
			delete(made, k.GetId().GetValue())
		}
		token = got.GetPage().GetNextPageToken()
	}
	if len(made) != 0 || token != "" {
		t.Errorf("%d were on no page, and after the last one comes %q", len(made), token)
	}
	for _, token := range []string{"", "-1", "nothing", "99999999999999999999"} {
		if got := page(2, token); len(got.GetApiKeys()) != 2 {
			t.Errorf("from %q: %d", token, len(got.GetApiKeys()))
		}
	}
}

func keysOf(t *testing.T) *ApiKeyHandler {
	t.Helper()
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
	t.Cleanup(pool.Close)
	return NewApiKeyHandler(store.New(pool))
}
