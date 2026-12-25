//go:build integration

package server

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
)

// From the first question of the page to the undo, over HTTP as gateway-bff asks.
func TestAnOwnerSetsHisWallet(t *testing.T) {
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
	d := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(pool, ledger.Limits{WalletWait: 24 * time.Hour})}

	type answer struct {
		walletJSON
		askJSON
		Code string `json:"code"`
	}
	mine := "/v1/earnings/" + uuid.NewString() + "/wallet"
	call := func(status int, method, path string, in map[string]any) (got answer) {
		t.Helper()
		body, _ := json.Marshal(in)
		w := asService(d, method, path, string(body))
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, status)
		}
		return got
	}

	if none := call(200, "GET", mine, nil); none.Wallet != nil || none.Network != ledger.Network {
		t.Errorf("before the first one: %+v", none)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	wallet := payoutwallet.Base58(pub)
	ask := call(200, "POST", mine+"/ask", map[string]any{"wallet": wallet})
	if !strings.Contains(ask.Text, ask.Number) || time.Until(ask.Until) < 4*time.Minute {
		t.Errorf("%+v", ask.askJSON)
	}
	set := map[string]any{"wallet": wallet, "number": ask.Number, "mail_to": "owner@example.org",
		"signature": payoutwallet.Base58(ed25519.Sign(key, []byte(ask.Text)))}
	with := func(name string, value any) map[string]any {
		out := map[string]any{name: value}
		for k, v := range set {
			if k != name {
				out[k] = v
			}
		}
		return out
	}

	for name, c := range map[string]struct {
		status int
		code   string
		path   string
		in     map[string]any
	}{
		"ask, no wallet":       {400, "bad_wallet", mine + "/ask", map[string]any{"wallet": "nobody"}},
		"set, no wallet":       {400, "bad_wallet", mine, with("wallet", "nobody")},
		"no signature":         {400, "bad_signature", mine, with("signature", "")},
		"a name with the mail": {400, "bad_request", mine, with("mail_to", "Owner <owner@example.org>")},
		"two mails":            {400, "bad_request", mine, with("mail_to", "a@example.org, b@example.org")},
		"another line":         {400, "bad_request", mine, with("mail_to", "a@example.org\r\nBcc: b@example.org")},
		"undo, a wrong mail":   {400, "bad_request", mine + "/undo", map[string]any{"id": 1, "mail_to": "x"}},
		"nothing to undo":      {409, "nothing_to_undo", mine + "/undo", map[string]any{"id": 1}},
		"no such owner":        {400, "bad_request", "/v1/earnings/x/wallet", set},
	} {
		if got := call(c.status, "POST", c.path, c.in); got.Code != c.code {
			t.Errorf("%s: %q, want %q", name, got.Code, c.code)
		}
	}

	now := call(200, "POST", mine, set).Wallet
	if now == nil || now.Address != wallet || now.Usable || now.UsableAt.Sub(now.SetAt) != 24*time.Hour {
		t.Fatalf("%+v", now)
	}
	if again := call(200, "GET", mine, nil).Wallet; again == nil || *again != *now {
		t.Errorf("%+v, want %+v", again, now)
	}
	var mailTo string
	if err := pool.QueryRow(t.Context(), `SELECT address FROM payout_wallet_mail WHERE text LIKE '%' || $1 || '%'`, wallet).Scan(&mailTo); err != nil || mailTo != "owner@example.org" {
		t.Errorf("%q, %v", mailTo, err)
	}
	for range 2 {
		if left := call(200, "POST", mine+"/undo", map[string]any{"id": now.ID}); left.Wallet != nil {
			t.Errorf("after the undo: %+v", left.Wallet)
		}
	}

	pool.Close()
	if w := asService(d, "GET", mine, ""); w.Code != http.StatusServiceUnavailable {
		t.Errorf("without a database: %d %s", w.Code, w.Body)
	}
}
