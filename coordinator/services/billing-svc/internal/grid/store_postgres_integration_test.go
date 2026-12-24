//go:build integration

// Postgres integration tests for the Track 5 grid_settlement store
// methods: InsertSettlement, GetSettlementBySession (+ idempotency via the
// session_id UNIQUE constraint).
//
// The unit suite in session_meter_test.go covers the pure arithmetic
// against in-memory fakes. This file pins the Postgres path on a real
// database so we catch SQL-level drift (column names, ON CONFLICT
// semantics, NULL handling on `provider_wallet` + `settled_at`) that the
// in-memory mirror can't
// surface — exactly the gap PR #608 just closed for vpn-svc's
// AllocateInnerIP + PersistSessionPeerConfig.
//
// Run with:
//
//	docker run --rm -d -p 55433:5432 \
//	    -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=billing_svc_test \
//	    postgres:16
//	DATABASE_URL=postgres://postgres:postgres@localhost:55433/billing_svc_test?sslmode=disable \
//	    go test -tags=integration ./internal/grid/...
//
// Port 55433 deliberately avoids clashing with #608's vpn-svc fixture
// on 55432 so both suites can co-tenant on a single dev box.
//
// If DATABASE_URL is unset and the default localhost:55433 DSN is
// unreachable the tests skip cleanly — same pattern as
// inner_ip_postgres_integration_test.go (#608) and
// coordinator/services/antiabuse-svc/internal/audit/retention_integration_test.go.
//
// Refs #597, #598.

package grid

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	// stdlib registers the "pgx" sql.Driver name that the shared
	// db.MigrateUpFS helper (via goose) uses to open its migration
	// sql.DB handle.
	_ "github.com/jackc/pgx/v5/stdlib"

	billingstore "github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

const defaultPostgresDSN = "postgres://postgres:postgres@localhost:55433/billing_svc_test?sslmode=disable"

func postgresDSN() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return defaultPostgresDSN
}

// newPostgresFixture brings up a pgxpool against the configured DATABASE_URL,
// drops every table the billing-svc migrations create (plus goose's marker
// table) and re-applies the embedded migrations so each test starts from
// a clean baseline. Skips cleanly if the database is unreachable (CI
// without docker, dev box without a local Postgres, etc.).
func newPostgresFixture(t *testing.T) (*pgxpool.Pool, *PostgresStore, func()) {
	t.Helper()
	dsn := postgresDSN()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("postgres pool create failed (DATABASE_URL=%q): %v", dsn, err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("postgres ping failed (DATABASE_URL=%q): %v", dsn, err)
	}

	// Wipe + re-migrate. We drop the goose marker table too so
	// MigrateUpFS re-runs from scratch every test run — these tests are
	// destructive by design, so DATABASE_URL must point at a throwaway
	// database.
	wipeCtx, wipeCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer wipeCancel()
	dropStmts := []string{
		`DROP TABLE IF EXISTS grid_payout_legacy_check CASCADE`,
		`DROP TABLE IF EXISTS grid_payout_attempt_row CASCADE`,
		`DROP TABLE IF EXISTS grid_payout_attempt CASCADE`,
		`DROP TABLE IF EXISTS grid_build_settlement CASCADE`,
		`DROP TABLE IF EXISTS grid_devnet_faucet_log CASCADE`,
		`DROP TABLE IF EXISTS grid_settlement CASCADE`,
		`DROP TABLE IF EXISTS offramp_request CASCADE`,
		`DROP TABLE IF EXISTS api_key CASCADE`,
		`DROP TABLE IF EXISTS payout_methods CASCADE`,
		`DROP TABLE IF EXISTS tax_report CASCADE`,
		`DROP TABLE IF EXISTS solana_burn CASCADE`,
		`DROP TABLE IF EXISTS solana_payout CASCADE`,
		`DROP TABLE IF EXISTS usage_aggregate_daily CASCADE`,
		`DROP TABLE IF EXISTS usage_event CASCADE`,
		`DROP TABLE IF EXISTS payout CASCADE`,
		`DROP TABLE IF EXISTS payout_account CASCADE`,
		`DROP TABLE IF EXISTS invoice CASCADE`,
		`DROP TABLE IF EXISTS subscription CASCADE`,
		`DROP TABLE IF EXISTS solana_reader CASCADE`,
		`DROP TABLE IF EXISTS goose_db_version CASCADE`,
	}
	for _, s := range dropStmts {
		if _, err := pool.Exec(wipeCtx, s); err != nil {
			pool.Close()
			t.Fatalf("wipe (%s): %v", s, err)
		}
	}

	if err := shareddb.MigrateUpFS(context.Background(), dsn, billingstore.Migrations, "migrations"); err != nil {
		pool.Close()
		t.Fatalf("apply migrations: %v", err)
	}

	store := NewPostgresStore(pool)
	cleanup := func() { pool.Close() }
	return pool, store, cleanup
}

// settledWith stamps rows as paid. Nothing in the code does that any more, but
// the earnings still count the rows that are.
func settledWith(t *testing.T, pool *pgxpool.Pool, table, sig string, ids ...uuid.UUID) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE `+table+` SET settled_at = now(), tx_signature = $1 WHERE id = ANY($2::uuid[])`, sig, ids); err != nil {
		t.Fatalf("settle rows: %v", err)
	}
}

// newSettlement returns a Settlement seeded with deterministic non-zero
// values and the 85/15 split applied via ComputeShares. Tests can override
// fields before calling InsertSettlement.
func newSettlement(consumed, escrowed uint64) *Settlement {
	provShare, iogridShare := ComputeShares(consumed)
	refund := ComputeRefund(escrowed, consumed)
	return &Settlement{
		ID:             uuid.New(),
		SessionID:      uuid.New(),
		CustomerWallet: "CustWalletAddrBase58XXXXXXXXXXXXXXXXXXXXXXX",
		ProviderWallet: "PrvWalletAddrBase58XXXXXXXXXXXXXXXXXXXXXXXX",
		ProviderID:     uuid.New(),
		BytesIn:        500_000_000,
		BytesOut:       500_000_000,
		EscrowedAtomic: escrowed,
		ConsumedAtomic: consumed,
		RefundAtomic:   refund,
		ProviderShare:  provShare,
		IogridShare:    iogridShare,
		CreatedAt:      time.Now().UTC(),
	}
}

// TestPostgresInsertSettlement_WritesAllSplitFields verifies that
// InsertSettlement persists every column and that the 85/15 split round-trips
// at the SQL level (provider_share + iogrid_share == consumed_atomic).
func TestPostgresInsertSettlement_WritesAllSplitFields(t *testing.T) {
	_, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	// Consumed = 10 GB worth (10_000_000 atomic = 0.01 GRID).
	// Expected provider_share = 8_500_000, iogrid_share = 1_500_000.
	const consumed uint64 = 10_000_000
	const escrowed uint64 = 12_000_000
	s := newSettlement(consumed, escrowed)

	if err := store.InsertSettlement(ctx, s); err != nil {
		t.Fatalf("InsertSettlement: %v", err)
	}

	// Round-trip via the public reader.
	got, err := store.GetSettlementBySession(ctx, s.SessionID)
	if err != nil {
		t.Fatalf("GetSettlementBySession: %v", err)
	}

	if got.ConsumedAtomic != consumed {
		t.Errorf("consumed_atomic = %d, want %d", got.ConsumedAtomic, consumed)
	}
	if got.EscrowedAtomic != escrowed {
		t.Errorf("escrowed_atomic = %d, want %d", got.EscrowedAtomic, escrowed)
	}
	if got.RefundAtomic != escrowed-consumed {
		t.Errorf("refund_atomic = %d, want %d", got.RefundAtomic, escrowed-consumed)
	}
	if got.ProviderShare != 8_500_000 {
		t.Errorf("provider_share = %d, want 8_500_000 (85%%)", got.ProviderShare)
	}
	if got.IogridShare != 1_500_000 {
		t.Errorf("iogrid_share = %d, want 1_500_000 (15%%)", got.IogridShare)
	}
	// Sum-must-equal-consumed invariant.
	if got.ProviderShare+got.IogridShare != got.ConsumedAtomic {
		t.Errorf("share split must sum to consumed: %d + %d != %d",
			got.ProviderShare, got.IogridShare, got.ConsumedAtomic)
	}
	if got.CustomerWallet != s.CustomerWallet {
		t.Errorf("customer_wallet = %q, want %q", got.CustomerWallet, s.CustomerWallet)
	}
	if got.ProviderWallet != s.ProviderWallet {
		t.Errorf("provider_wallet = %q, want %q", got.ProviderWallet, s.ProviderWallet)
	}
	if got.SettledAt != nil {
		t.Errorf("freshly-inserted row must have NULL settled_at, got %v", got.SettledAt)
	}
	if got.TxSignature != "" {
		t.Errorf("freshly-inserted row must have empty tx_signature, got %q", got.TxSignature)
	}
}

// TestPostgresInsertSettlement_SplitMathAtGBBoundary verifies the 85/15
// split for a single 1GB session (1_000_000 atomic, the MinSettlementAtomic
// threshold). Catches integer-rounding bugs at the floor of the settlement
// queue.
func TestPostgresInsertSettlement_SplitMathAtGBBoundary(t *testing.T) {
	_, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	// Exactly 1 GB worth.
	s := newSettlement(MinSettlementAtomic, MinSettlementAtomic)
	if err := store.InsertSettlement(ctx, s); err != nil {
		t.Fatalf("InsertSettlement: %v", err)
	}

	got, err := store.GetSettlementBySession(ctx, s.SessionID)
	if err != nil {
		t.Fatalf("GetSettlementBySession: %v", err)
	}
	// 1_000_000 * 85 / 100 = 850_000 ; 1_000_000 - 850_000 = 150_000.
	if got.ProviderShare != 850_000 {
		t.Errorf("provider_share = %d, want 850_000", got.ProviderShare)
	}
	if got.IogridShare != 150_000 {
		t.Errorf("iogrid_share = %d, want 150_000", got.IogridShare)
	}
	if got.RefundAtomic != 0 {
		t.Errorf("refund_atomic = %d, want 0 (escrowed == consumed)", got.RefundAtomic)
	}
}

// TestPostgresInsertSettlement_IdempotentOnSessionID verifies that
// re-inserting with the same session_id is silently absorbed by the
// `ON CONFLICT (session_id) DO NOTHING` clause — NOT a duplicate-key
// error and NOT a silent overwrite. The original row's columns must
// survive intact so no audit data is lost.
//
// This is the exact-by-design path SessionMeter.Settle relies on
// (idempotent re-call from a retried POST /v1/grid/session-end).
func TestPostgresInsertSettlement_IdempotentOnSessionID(t *testing.T) {
	pool, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	original := newSettlement(10_000_000, 10_000_000)
	if err := store.InsertSettlement(ctx, original); err != nil {
		t.Fatalf("InsertSettlement original: %v", err)
	}

	// Replay with the same session_id but different shares. Must NOT
	// surface a unique-violation error AND must NOT overwrite the
	// original row.
	replay := &Settlement{
		ID:             uuid.New(), // fresh PK so the DO NOTHING is the only collision
		SessionID:      original.SessionID,
		CustomerWallet: "DifferentCustomerWallet0000000000000000000",
		ProviderWallet: "DifferentProviderWallet0000000000000000000",
		ProviderID:     uuid.New(),
		BytesIn:        1,
		BytesOut:       1,
		EscrowedAtomic: 1,
		ConsumedAtomic: 1,
		RefundAtomic:   0,
		ProviderShare:  0,
		IogridShare:    1,
		CreatedAt:      time.Now().UTC(),
	}
	if err := store.InsertSettlement(ctx, replay); err != nil {
		t.Fatalf("InsertSettlement replay should be silently absorbed, got: %v", err)
	}

	// Count must still be 1.
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM grid_settlement WHERE session_id=$1`,
		original.SessionID).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Errorf("expected exactly 1 row per session_id, got %d", n)
	}

	// And the surviving row must be the ORIGINAL — not the replay.
	got, err := store.GetSettlementBySession(ctx, original.SessionID)
	if err != nil {
		t.Fatalf("GetSettlementBySession: %v", err)
	}
	if got.CustomerWallet != original.CustomerWallet {
		t.Errorf("DO NOTHING leaked into overwrite: customer_wallet = %q, want %q",
			got.CustomerWallet, original.CustomerWallet)
	}
	if got.ConsumedAtomic != original.ConsumedAtomic {
		t.Errorf("DO NOTHING leaked into overwrite: consumed_atomic = %d, want %d",
			got.ConsumedAtomic, original.ConsumedAtomic)
	}
	if got.ProviderShare != original.ProviderShare {
		t.Errorf("DO NOTHING leaked into overwrite: provider_share = %d, want %d",
			got.ProviderShare, original.ProviderShare)
	}
}

// TestPostgresInsertSettlement_RejectsNegativeShares verifies the
// grid_settlement_atomic_nonneg CHECK constraint in 0006 rejects
// pathological inputs at the SQL level. We can't easily craft a negative
// uint64 via the Go API, so we INSERT directly via raw SQL using a
// negative literal and assert the constraint fires.
func TestPostgresInsertSettlement_RejectsNegativeShares(t *testing.T) {
	pool, _, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	id := uuid.New()
	sessID := uuid.New()
	_, err := pool.Exec(ctx, `
		INSERT INTO grid_settlement (
			id, session_id, customer_wallet, provider_wallet, provider_id,
			bytes_in, bytes_out,
			escrowed_atomic, consumed_atomic, refund_atomic,
			provider_share, iogrid_share,
			created_at, settled_at, tx_signature, settle_attempts, last_error
		) VALUES ($1, $2, 'CW', NULL, NULL,
			0, 0,
			1000, 1000, 0,
			-1, 1001,   -- provider_share negative — must violate CHECK
			NOW(), NULL, NULL, 0, NULL)`,
		id, sessID)
	if err == nil {
		t.Fatal("expected CHECK constraint violation for negative provider_share, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "atomic_nonneg") &&
		!strings.Contains(strings.ToLower(err.Error()), "check") {
		t.Errorf("error should mention the atomic_nonneg CHECK constraint, got: %v", err)
	}
}

// TestPostgresGetSettlementBySession_NotFound returns the package's
// ErrNotFound — the handler relies on this to surface a NotFound to
// idempotent retry callers vs. wrapping the underlying pgx error.
func TestPostgresGetSettlementBySession_NotFound(t *testing.T) {
	_, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	_, err := store.GetSettlementBySession(ctx, uuid.New())
	if err == nil {
		t.Fatal("expected ErrNotFound for unknown session_id, got nil")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
	// Defensive: must not leak pgx.ErrNoRows.
	if errors.Is(err, pgx.ErrNoRows) {
		t.Error("public reader must wrap pgx.ErrNoRows as ErrNotFound, not leak it")
	}
}

// TestPostgresInsertSettlement_HandlesNullableProviderWallet verifies
// the schema's `provider_wallet VARCHAR(64)` nullable column behaves
// correctly when the meter writes an empty wallet (vpn-svc may not have
// the binding yet at session-end time).
func TestPostgresInsertSettlement_HandlesNullableProviderWallet(t *testing.T) {
	pool, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	s := newSettlement(10_000_000, 10_000_000)
	s.ProviderWallet = "" // empty → must land as NULL in Postgres
	if err := store.InsertSettlement(ctx, s); err != nil {
		t.Fatalf("InsertSettlement: %v", err)
	}

	// Raw read confirms the NULL.
	var pw *string
	if err := pool.QueryRow(ctx, `SELECT provider_wallet FROM grid_settlement WHERE id=$1`, s.ID).Scan(&pw); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if pw != nil {
		t.Errorf("provider_wallet should be NULL when empty string passed, got %q", *pw)
	}

	// Public reader still returns the row (audit path), with empty wallet.
	got, err := store.GetSettlementBySession(ctx, s.SessionID)
	if err != nil {
		t.Fatalf("GetSettlementBySession: %v", err)
	}
	if got.ProviderWallet != "" {
		t.Errorf("provider_wallet round-trip should be empty, got %q", got.ProviderWallet)
	}
}

// newBuildSettlement returns a BuildSettlement seeded with deterministic
// non-zero values + the 85/15 split applied. Mirrors newSettlement for the
// iOS-build ledger (grid_build_settlement). Tests override fields (notably
// ProviderID) before InsertBuildSettlement. See #758.
func newBuildSettlement(consumed, escrowed uint64) *BuildSettlement {
	provShare, iogridShare := ComputeShares(consumed)
	refund := ComputeRefund(escrowed, consumed)
	return &BuildSettlement{
		ID:             uuid.New(),
		BuildID:        uuid.New(),
		AttemptID:      uuid.New(),
		CustomerWallet: "CustWalletAddrBase58XXXXXXXXXXXXXXXXXXXXXXX",
		ProviderWallet: "PrvWalletAddrBase58XXXXXXXXXXXXXXXXXXXXXXXX",
		ProviderID:     uuid.New(),
		EscrowedAtomic: escrowed,
		ConsumedAtomic: consumed,
		RefundAtomic:   refund,
		ProviderShare:  provShare,
		IogridShare:    iogridShare,
	}
}

// TestSumProviderEarnings_CountsPaidShares: shares that were paid in test tokens,
// for a provider without any usage_event row, are earned and no longer pending.
// See #758.
func TestSumProviderEarnings_CountsPaidShares(t *testing.T) {
	pool, gridStore, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	providerID := uuid.New()
	// Two settled builds: 0.85 GRID + 2.55 GRID provider_share (consumed
	// 1.0 + 3.0 GRID atomic). Settled NOW so they land in the 30d/7d windows.
	b1 := newBuildSettlement(1_000_000_000, 1_200_000_000) // provShare 850_000_000
	b1.ProviderID = providerID
	b2 := newBuildSettlement(3_000_000_000, 3_000_000_000) // provShare 2_550_000_000
	b2.ProviderID = providerID
	for _, b := range []*BuildSettlement{b1, b2} {
		if err := gridStore.InsertBuildSettlement(ctx, b); err != nil {
			t.Fatalf("InsertBuildSettlement: %v", err)
		}
	}
	settledWith(t, pool, "grid_build_settlement", "TestTxSigBase58XXXXXXXXXXXXXXXXXXXXXXXXXXXXX", b1.ID, b2.ID)

	// A DIFFERENT provider's settled build must NOT leak into our totals.
	other := newBuildSettlement(5_000_000_000, 5_000_000_000)
	if err := gridStore.InsertBuildSettlement(ctx, other); err != nil {
		t.Fatalf("InsertBuildSettlement(other): %v", err)
	}
	settledWith(t, pool, "grid_build_settlement", "OtherSigXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX", other.ID)

	// SumProviderEarnings lives in the store package; it shares this pool.
	bs := billingstore.New(pool)
	tot, err := bs.SumProviderEarnings(ctx, providerID, time.Now().UTC())
	if err != nil {
		t.Fatalf("SumProviderEarnings: %v", err)
	}

	// provider_share atomic = 850_000_000 + 2_550_000_000 = 3_400_000_000.
	// micros = atomic / 1000 = 3_400_000.
	const wantMicros int64 = 3_400_000
	if tot.SettledGridMicros != wantMicros {
		t.Errorf("SettledGridMicros = %d, want %d", tot.SettledGridMicros, wantMicros)
	}
	if tot.LifetimeMicros != wantMicros {
		t.Errorf("LifetimeMicros = %d, want %d (no usage_event rows, so == settled)", tot.LifetimeMicros, wantMicros)
	}
	if tot.PendingPayoutMicros != 0 {
		t.Errorf("PendingPayoutMicros = %d, want 0 (all paid)", tot.PendingPayoutMicros)
	}
	if tot.Last30DMicros != wantMicros {
		t.Errorf("Last30DMicros = %d, want %d (settled now)", tot.Last30DMicros, wantMicros)
	}
	if tot.SettledBuilds != 2 {
		t.Errorf("SettledBuilds = %d, want 2", tot.SettledBuilds)
	}
	if tot.LifetimeWorkloads != 2 {
		t.Errorf("LifetimeWorkloads = %d, want 2 (each settled build is a workload)", tot.LifetimeWorkloads)
	}
	if tot.Currency != "GRID" {
		t.Errorf("Currency = %q, want GRID (real on-chain $GRID present)", tot.Currency)
	}
}

// TestSumProviderEarnings_CountsRecordedShares: nothing is paid any more, so a
// new share is earned and pending, and none of it counts as paid.
func TestSumProviderEarnings_CountsRecordedShares(t *testing.T) {
	pool, gridStore, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	providerID := uuid.New()
	b := newBuildSettlement(2_000_000_000, 2_000_000_000) // share 1_700_000_000
	b.ProviderID = providerID
	if err := gridStore.InsertBuildSettlement(ctx, b); err != nil {
		t.Fatalf("InsertBuildSettlement: %v", err)
	}
	s := newSettlement(1_000_000_000, 1_000_000_000) // share 850_000_000
	s.ProviderID = providerID
	if err := gridStore.InsertSettlement(ctx, s); err != nil {
		t.Fatalf("InsertSettlement: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE grid_settlement SET created_at = now() - interval '10 days' WHERE id = $1`, s.ID); err != nil {
		t.Fatalf("ten days ago: %v", err)
	}

	got, err := billingstore.New(pool).SumProviderEarnings(ctx, providerID, time.Now().UTC())
	if err != nil {
		t.Fatalf("SumProviderEarnings: %v", err)
	}
	want := billingstore.EarningsTotals{
		LifetimeMicros:      2_550_000,
		Last30DMicros:       2_550_000,
		Last7DMicros:        1_700_000,
		PendingPayoutMicros: 2_550_000,
		LifetimeWorkloads:   1,
		Currency:            "GRID",
	}
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// TestMigration0010_OwnBuilds: own builds recorded before it lose their share, in
// both forms they had; those of others and those that were paid keep it.
func TestMigration0010_OwnBuilds(t *testing.T) {
	pool, gridStore, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	providerID := uuid.New()
	insert := func(wallet string) *BuildSettlement {
		b := newBuildSettlement(1_000_000_000, 1_000_000_000) // share 850_000_000
		b.ProviderID, b.ProviderWallet = providerID, wallet
		if err := gridStore.InsertBuildSettlement(ctx, b); err != nil {
			t.Fatalf("InsertBuildSettlement: %v", err)
		}
		return b
	}
	own := newBuildSettlement(1, 1).CustomerWallet
	insert("")
	insert(own)
	insert("SomebodyElse")
	settledWith(t, pool, "grid_build_settlement", "Sig", insert(own).ID)

	sql, err := billingstore.Migrations.ReadFile("migrations/0010_own_builds.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(sql), "-- +goose Down")
	if _, err := pool.Exec(ctx, up); err != nil {
		t.Fatalf("0010: %v", err)
	}
	got, err := billingstore.New(pool).SumProviderEarnings(ctx, providerID, time.Now().UTC())
	if err != nil {
		t.Fatalf("SumProviderEarnings: %v", err)
	}
	if got.LifetimeMicros != 1_700_000 || got.PendingPayoutMicros != 850_000 {
		t.Errorf("earned %d, pending %d; want 1700000 and 850000", got.LifetimeMicros, got.PendingPayoutMicros)
	}
}
