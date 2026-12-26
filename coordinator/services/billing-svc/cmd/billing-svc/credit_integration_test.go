//go:build integration

package main

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // the driver of db.MigrateUpFS

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

// The service starts with nothing but its settings. Somebody has paid, and no message came:
// his credit and the alarms are there because main lets the shop and the ledger work.
func TestTheServiceLooksAfterWhatWasPaid(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	do := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	do(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	if err := db.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}

	gateway, dir := pingtest.New(), t.TempDir()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)
	for name, value := range map[string]string{
		"token": gateway.Tokens[0], "events": gateway.Secrets[0],
		"IOGRID_PING_URL": srv.URL, "IOGRID_PING_WALLET": pingtest.Wallet, "IOGRID_PING_DIR": dir, "WEB_BASE_URL": "https://shop.example.com",
	} {
		t.Setenv(name, value)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}

	start := func() func() {
		ctx, stop := context.WithCancel(context.Background())
		credit := startCredit(ctx, cfg, pool, slog.New(slog.DiscardHandler))
		if credit.Ping == nil || credit.Ledger == nil {
			t.Fatal("the routes have no shop or no ledger")
		}
		return stop
	}
	until := func(what, count string, args ...any) {
		t.Helper()
		n := 0
		for end := time.Now().Add(20 * time.Second); n == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+count, args...).Scan(&n); err != nil {
				t.Fatal(err)
			}
		}
		if n == 0 {
			t.Errorf("no %s", what)
		}
	}

	ctx, stop := context.WithCancel(t.Context())
	first := startCredit(ctx, cfg, pool, slog.New(slog.DiscardHandler))
	workspace, who := uuid.New(), "somebody"
	if err := first.Ledger.Grant(t.Context(), uuid.New(), workspace, 1, who, "the invitation"); err != nil {
		t.Fatal(err)
	}
	top, err := first.Ping.Buy(t.Context(), uuid.New(), workspace, 1, who)
	if err != nil {
		t.Fatal(err)
	}
	stop()

	gateway.Pay(top.PaymentID)
	do(`UPDATE topup SET expires_at = now() - interval '1 minute', read_at = now() - interval '2 minutes'`)
	do(`INSERT INTO credit_hold (build_id, workspace_id, api_key, price, reserved_minutes, created_at) VALUES (repeat('a', 32), $1, 'ci', 1, 1, now() - interval '4 days')`, workspace)
	defer start()()
	until("credit for what was paid", `credit_entry WHERE kind = 'topup' AND available = $1`, ledger.UnitAmount)
	until("alarm about an old hold", `alarm WHERE kind = 'old_hold'`)
}
