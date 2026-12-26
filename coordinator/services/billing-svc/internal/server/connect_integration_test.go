//go:build integration

package server

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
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

// From the button to Disconnect, over HTTP as gateway-bff asks, with the answers that Ping expects.
func TestAPingWalletIsConnected(t *testing.T) {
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
	var log bytes.Buffer
	d := &CreditDeps{ServiceToken: "token", Logger: slog.New(slog.NewTextHandler(&log, nil)), Ledger: ledger.New(pool, ledger.Limits{
		WalletWait: time.Hour, Site: "iogrid.example", PingConnect: "https://ping.example/connect"})}
	was := slog.Default()
	slog.SetDefault(d.Logger)
	defer slog.SetDefault(was)

	type answer struct {
		walletJSON
		connectingJSON
		Code string `json:"code"`
	}
	mine := "/v1/earnings/" + uuid.NewString() + "/wallet"
	call := func(status int, code, method, path string, in any) (got answer) {
		t.Helper()
		body, _ := json.Marshal(in)
		w := asService(d, method, path, string(body))
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status || got.Code != code {
			t.Fatalf("%s %s: %d %s, want %d %s", method, path, w.Code, w.Body, status, code)
		}
		return got
	}
	if now := call(200, "", "GET", mine, nil); !now.Connect || now.Wallet != nil {
		t.Errorf("%+v", now)
	}

	asked := call(200, "", "POST", mine+"/connect", struct{}{})
	link, err := url.Parse(asked.Link)
	if err != nil || !strings.HasPrefix(asked.Link, "https://ping.example/connect?to=iogrid&ask=") || asked.State != "waiting" || asked.Until == nil {
		t.Fatalf("%+v", asked)
	}
	ask, one := link.Query().Get("ask"), mine+"/connect/"+asked.ID.String()

	pub, key, _ := ed25519.GenerateKey(nil)
	proof := func(ask, network string) map[string]string {
		address := payoutwallet.Base58(pub)
		text := payoutwallet.PingText("iogrid.example", address, "devnet", ask, "2026-12-26T06:00:00.000Z", "2026-12-26T06:10:00.000Z")
		return map[string]string{"ask": ask, "network": network, "address": address, "message": text,
			"signature": payoutwallet.Base58(ed25519.Sign(key, []byte(text)))}
	}
	const proofs = "/v1/wallet-proofs"
	mail := map[string]string{"mail_to": "ada@example.org"}
	call(409, "not_proven", "POST", one, mail)
	call(404, "unknown_ask", "POST", proofs, proof(strings.Repeat("a", 32), "devnet"))
	call(400, "bad_proof", "POST", proofs, proof(ask, "mainnet"))
	call(400, "bad_request", "POST", proofs, map[string]int{"ask": 1})
	call(200, "", "POST", proofs, proof(ask, "devnet"))
	call(200, "", "POST", proofs, proof(ask, "devnet"))
	first := payoutwallet.Base58(pub)
	pub, key, _ = ed25519.GenerateKey(nil)
	call(409, "ask_answered", "POST", proofs, proof(ask, "devnet"))

	if now := call(200, "", "GET", one, nil); now.State != "proven" || now.StartsWith != first[:4] || now.EndsIn != first[len(first)-4:] || now.Link != "" {
		t.Errorf("%+v", now)
	}
	call(400, "bad_request", "POST", one, map[string]string{"mail_to": "Ada <ada@example.org>"})
	call(400, "bad_request", "GET", mine+"/connect/7", nil)
	call(410, "ask_expired", "POST", mine+"/connect/"+uuid.NewString(), mail)
	now := call(200, "", "POST", one, mail).Wallet
	if now == nil || now.Address != first || !now.Ping || now.Usable {
		t.Fatalf("%+v", now)
	}
	if state := call(200, "", "GET", one, nil).State; state != "connected" {
		t.Errorf("%q", state)
	}

	call(409, "nothing_to_undo", "POST", mine+"/disconnect", map[string]any{"id": now.ID + 1, "mail_to": ""})
	for range 2 {
		if left := call(200, "", "POST", mine+"/disconnect", map[string]any{"id": now.ID, "mail_to": "ada@example.org"}); left.Wallet != nil {
			t.Errorf("%+v", left.Wallet)
		}
	}

	// No, and too late.
	asked = call(200, "", "POST", mine+"/connect", struct{}{})
	call(200, "", "DELETE", mine+"/connect/"+asked.ID.String(), nil)
	if state := call(200, "", "GET", mine+"/connect/"+asked.ID.String(), nil).State; state != "too_old" {
		t.Errorf("%q", state)
	}
	asked = call(200, "", "POST", mine+"/connect", struct{}{})
	if _, err := pool.Exec(t.Context(), `UPDATE wallet_connect SET made_at = now() - interval '11 minutes' WHERE id = $1`, asked.ID); err != nil {
		t.Fatal(err)
	}
	link, _ = url.Parse(asked.Link)
	late := link.Query().Get("ask")
	call(410, "ask_expired", "POST", proofs, proof(late, "devnet"))

	pool.Close()
	if w := asService(d, "POST", proofs, `{"ask":"`+late+`"}`); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), late) {
		t.Errorf("without a database: %d %s", w.Code, w.Body)
	}
	if text := log.String(); strings.Contains(text, late) || strings.Contains(text, ask) || strings.Contains(text, first) {
		t.Errorf("the log says what came in: %s", text)
	}
}
