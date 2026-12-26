//go:build integration

package server

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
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

// What the page of a customer reads and says when he sends to his wallet, over HTTP.
func TestACustomerSendsToHisWallet(t *testing.T) {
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
	limits := ledger.Limits{Site: "iogrid.example", GrantMax: 1000 * ledger.Grid, GrantsPerDay: 1_000_000 * ledger.Grid, SendAge: time.Minute,
		Payouts: true, PayoutEvery: time.Hour, PayoutMin: ledger.Grid, PayoutOwnerPerDay: 60 * ledger.Grid, PayoutAllPerDay: 1_000_000 * ledger.Grid}
	l := ledger.New(pool, limits)
	d := &CreditDeps{ServiceToken: "token", Ledger: l}

	ws, by := uuid.New(), uuid.New()
	if err := l.Grant(t.Context(), uuid.New(), ws, 100*ledger.Grid, "a test", "a test"); err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	address := payoutwallet.Base58(pub)
	ask, err := l.AskWallet(t.Context(), by, address)
	if err == nil {
		err = l.SetWallet(t.Context(), by, address, ask.Number, payoutwallet.Base58(ed25519.Sign(key, []byte(ask.Text))), "")
	}
	if err != nil {
		t.Fatal(err)
	}
	wallet, err := l.WalletOf(t.Context(), by)
	if err != nil {
		t.Fatal(err)
	}

	call := func(status int, method, path, body string) (got map[string]any) {
		t.Helper()
		w := asService(d, method, path, body)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, status)
		}
		return got
	}
	is := func(got map[string]any, want ...string) {
		t.Helper()
		for i := 0; i < len(want); i += 2 {
			if fmt.Sprint(got[want[i]]) != want[i+1] {
				t.Errorf("%s is %v, want %s, in %v", want[i], got[want[i]], want[i+1], got)
			}
		}
	}
	look := "/v1/credit/accounts/" + ws.String() + "/sends?by=" + by.String()
	is(call(200, "GET", look, ""), "offered", "true", "least", "1000000000", "most", "60000000000", "waits", "0", "today", "60000000000", "last", "<nil>")
	call(400, "GET", strings.TrimSuffix(look, by.String()), "")
	call(400, "GET", strings.Replace(look, ws.String(), "x", 1), "")

	id, endsIn := uuid.NewString(), address[len(address)-4:]
	order := func(id, amount string, wallet int64) string {
		return fmt.Sprintf(`{"id":%q,"workspace_id":%q,"by":%q,"amount":%q,"wallet":%d}`, id, ws, by, amount, wallet)
	}
	const sends = "/v1/credit/sends"
	is(call(400, "POST", sends, order(uuid.NewString(), "999999999", wallet.ID)), "code", "too_little")
	is(call(402, "POST", sends, order(uuid.NewString(), "100000000001", wallet.ID)), "code", "insufficient_credit", "available", "100000000000")
	is(call(403, "POST", sends, order(uuid.NewString(), "60000000001", wallet.ID)), "code", "daily_limit_reached")
	is(call(409, "POST", sends, order(uuid.NewString(), "1000000000", wallet.ID+1)), "code", "wallet_changed")
	is(call(400, "POST", sends, `{"id":"`+id+`","amount":"1000000000","wallet":1}`), "code", "bad_request")
	for range 2 {
		is(call(200, "POST", sends, order(id, "25500000000", wallet.ID)), "id", id, "amount", "25500000000", "ends_in", endsIn, "state", "on_its_way", "reason", "<nil>")
	}
	is(call(409, "POST", sends, order(id, "25500000001", wallet.ID)), "code", "other_content")
	is(call(409, "POST", sends, order(uuid.NewString(), "1000000000", wallet.ID)), "code", "send_open")

	now := call(200, "GET", look, "")
	is(now, "most", "34500000000", "today", "34500000000")
	is(now["last"].(map[string]any), "id", id, "state", "on_its_way")
	balance := "/v1/credit/accounts/" + ws.String() + "/balance"
	line := func() map[string]any {
		return call(200, "GET", balance+"?wallets=true", "")["lines"].([]any)[0].(map[string]any)
	}
	// Without ?wallets=true the same line names no wallet, no transfer and no reason.
	hidden := func(want ...string) {
		t.Helper()
		is(call(200, "GET", balance, "")["lines"].([]any)[0].(map[string]any), append(want, "ends_in", "<nil>", "signature", "<nil>", "reason", "<nil>")...)
	}
	is(line(), "kind", "send", "amount", "-25500000000", "ends_in", endsIn, "state", "on_its_way", "signature", "<nil>")
	hidden("kind", "send", "amount", "-25500000000", "state", "on_its_way")

	if _, err := pool.Exec(t.Context(), `SELECT payout_return(payout_id, 'you changed your wallet') FROM wallet_send WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	is(call(200, "GET", look, "")["last"].(map[string]any), "state", "came_back", "reason", "you changed your wallet")
	is(line(), "kind", "send_back", "amount", "25500000000", "ends_in", endsIn, "reason", "you changed your wallet")
	hidden("kind", "send_back", "amount", "25500000000")

	id = uuid.NewString()
	call(200, "POST", sends, order(id, "1000000000", wallet.ID))
	if _, err := pool.Exec(t.Context(), `SELECT payout_seen('the-transfer', payout_id, 'a test') FROM wallet_send WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	is(line(), "kind", "send", "ends_in", endsIn, "state", "arrived", "signature", "the-transfer")
	hidden("kind", "send", "amount", "-1000000000", "state", "arrived")

	d.Ledger = ledger.New(pool, ledger.Limits{})
	is(call(200, "GET", look, ""), "offered", "false")
	is(call(404, "POST", sends, order(uuid.NewString(), "1000000000", wallet.ID)), "code", "not_offered")
}
