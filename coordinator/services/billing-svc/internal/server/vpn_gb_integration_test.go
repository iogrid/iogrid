//go:build integration

package server

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

// A device of somebody who is signed in, as gateway-bff and vpn-svc ask about it.
func TestTheVPNOfASignedInDevice(t *testing.T) {
	_, pool := testDatabase(t)
	l := ledger.New(pool, ledger.Limits{GrantMax: 2 * ledger.Grid, VPNStartsPerDay: 2 * ledger.Grid})
	l.Credits(oneOwner{})
	d, h := &CreditDeps{ServiceToken: "token", Ledger: l}, NewApiKeyHandler(store.New(pool))
	person, ws, connection := uuid.NewString(), uuid.NewString(), uuid.NewString()
	made, err := h.CreateApiKey(t.Context(), connect.NewRequest(&billingv1.CreateApiKeyRequest{
		WorkspaceId: &commonv1.UUID{Value: ws}, UserId: &commonv1.UUID{Value: person}, Label: "MacBook Air", Scope: "vpn",
	}))
	if err != nil {
		t.Fatal(err)
	}
	// The key is good for the VPN and for nothing else.
	for scope, want := range map[string]bool{"vpn": true, "": false, "ai": false, "builds": false, "programs": false} {
		is, err := h.ValidateApiKey(t.Context(), connect.NewRequest(&billingv1.ValidateApiKeyRequest{ApiKey: made.Msg.GetPlaintextKey(), Scope: scope}))
		if err != nil || is.Msg.GetValid() != want {
			t.Errorf("for %q the key is good: %v, %v", scope, is.Msg.GetValid(), err)
		}
	}
	ask := func(method, path, body string, code int, want string) {
		t.Helper()
		if w := asService(d, method, "/v1/credit/"+path, body); w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s, want %d %s", path, w.Code, w.Body, code, want)
		}
	}
	look := "accounts/" + ws + "/vpn"
	ask("GET", look, "", 200, `{"available":"0","price_per_gb":"1000000000","empty":true}`)
	start := `{"workspace_id":"` + ws + `","person":"` + person + `"}`
	for range 2 {
		ask("POST", "vpn-start", start, 200, `{"available":"2000000000","price_per_gb":"1000000000","gift":"given"}`)
	}
	use := `{"connection":"` + connection + `","workspace_id":"` + ws + `","key_id":"` + made.Msg.GetApiKey().GetId().GetValue() + `","bytes":1073741824}`
	for range 2 {
		ask("POST", "vpn-use", use, 200, `{"available":"1000000000","price_per_gb":"1000000000"}`)
	}
	ask("GET", look, "", 200, `{"available":"1000000000","price_per_gb":"1000000000"}`)
	ask("POST", "vpn-use", strings.Replace(use, ":1073741824", ":-1", 1), 400, "")
	ask("POST", "vpn-use", strings.Replace(use, connection, uuid.Nil.String(), 1), 400, "")
	ask("POST", "vpn-start", strings.Replace(start, person, uuid.Nil.String(), 1), 400, "")
	if _, err := h.RevokeApiKey(t.Context(), connect.NewRequest(&billingv1.RevokeApiKeyRequest{Id: made.Msg.GetApiKey().GetId()})); err != nil {
		t.Fatal(err)
	}
	ask("POST", "vpn-use", use, 200, `"key_ended":true`)
}
