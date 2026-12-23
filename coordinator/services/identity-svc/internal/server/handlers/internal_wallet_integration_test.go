//go:build integration

package handlers

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// The other two answers of the wallet lookup, on a database that works: 404 only
// for a user without a wallet, 200 once there is one.
func TestInternalGetUserWallet_Postgres(t *testing.T) {
	pool, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	st := &store.Store{Pool: pool}
	user := seedUser(t, ctx, st, "wallet-lookup@example.com")
	if w := userWallet(pool, user); w.Code != http.StatusNotFound {
		t.Fatalf("no wallet: got %d %q, want 404", w.Code, w.Body)
	}
	const addr = "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"
	if err := st.UpsertCustomerWalletBinding(ctx, nil, &store.CustomerWalletBinding{
		UserID: user, WalletAddress: addr, WalletProvider: store.WalletProviderPhantom,
	}); err != nil {
		t.Fatal(err)
	}
	if w := userWallet(pool, user); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), addr) {
		t.Fatalf("bound wallet: got %d %q, want 200", w.Code, w.Body)
	}
}
