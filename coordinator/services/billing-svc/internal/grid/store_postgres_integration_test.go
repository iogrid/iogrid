//go:build integration

// Postgres integration tests for the Track 5 grid_settlement store
// methods: InsertSettlement, GetSettlementBySession (+ idempotency via the
// session_id UNIQUE constraint), and the worker's list / settle / release.
// Whether a payout can happen twice is tested in
// settlement_exactly_once_integration_test.go.
//
// The unit suite in session_meter_test.go + settlement_cron_test.go
// covers the pure arithmetic and the cron orchestration against
// in-memory fakes. This file pins the Postgres path on a real database
// so we catch SQL-level drift (column names, ON CONFLICT semantics,
// `=ANY($1::uuid[])` array-cast behaviour, NULL handling on
// `provider_wallet` + `settled_at`) that the in-memory mirror can't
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

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/solana"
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

// unpaidSessions lists what the worker would pay, as the worker does.
func unpaidSessions(t *testing.T, store *PostgresStore) map[string]walletBatch {
	t.Helper()
	ctx := context.Background()
	db, err := store.lockPayouts(ctx)
	if err != nil {
		t.Fatalf("lockPayouts: %v", err)
	}
	defer db.close()
	if _, err := db.legacyRows(ctx); err != nil {
		t.Fatalf("legacyRows: %v", err)
	}
	got, err := db.unpaid(ctx, sessionLedger, 100)
	if err != nil {
		t.Fatalf("unpaid: %v", err)
	}
	return got
}

// settledWith stamps rows directly, where a test needs settled rows and does
// not care how they got there.
func settledWith(t *testing.T, pool *pgxpool.Pool, table, sig string, ids ...uuid.UUID) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE `+table+` SET settled_at = now(), tx_signature = $1 WHERE id = ANY($2::uuid[])`, sig, ids); err != nil {
		t.Fatalf("settle rows: %v", err)
	}
}

// recordFor records a payout for one session row.
func recordFor(t *testing.T, db *payoutSession, s *Settlement, sig string) *payoutAttempt {
	t.Helper()
	a, err := db.record(context.Background(), sessionLedger, []uuid.UUID{s.ID}, &solana.SignedPayout{
		Signature: sig, Tx: []byte{1}, Recipient: s.ProviderWallet, Amount: s.ProviderShare,
		LastValidBlockHeight: 150, GenesisHash: "g", AnchorSlot: 1, AnchorBlockHeight: 1,
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	return a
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
	// Sum-must-equal-consumed invariant — same property the cron relies
	// on when batching across rows.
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

// TestPostgresUnpaid_GroupsByWalletSkipsDustAndSettled exercises the worker's
// query: rows are grouped by wallet, and dust below MinSettlementAtomic, rows
// where a provider served itself (#818) and settled rows are left out.
func TestPostgresUnpaid_GroupsByWalletSkipsDustAndSettled(t *testing.T) {
	pool, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	const wallet1 = "PrvWalletAlpha1111111111111111111111111111"
	const wallet2 = "PrvWalletBeta22222222222222222222222222222"
	unpaidSessions(t, store) // on an empty database, so no row waits for the one-time check

	add := func(consumed uint64, wallet string) *Settlement {
		s := newSettlement(consumed, consumed)
		s.ProviderWallet = wallet
		if err := store.InsertSettlement(context.Background(), s); err != nil {
			t.Fatalf("seed: %v", err)
		}
		return s
	}
	a, b := add(10_000_000, wallet1), add(2_000_000, wallet1)
	add(5_000_000, wallet2)
	add(100, wallet1) // provider_share=85 < MinSettlementAtomic
	add(5_000_000, a.CustomerWallet)

	got := unpaidSessions(t, store)
	if len(got) != 2 || len(got[wallet1].ids) != 2 || len(got[wallet2].ids) != 1 {
		t.Fatalf("got %+v, want 2 rows for %s and 1 for %s", got, wallet1, wallet2)
	}
	if want := a.ProviderShare + b.ProviderShare; got[wallet1].sum != want {
		t.Errorf("sum = %d, want %d", got[wallet1].sum, want)
	}
	settledWith(t, pool, "grid_settlement", "TxSigForWallet1", a.ID, b.ID)
	if got = unpaidSessions(t, store); len(got) != 1 || len(got[wallet2].ids) != 1 {
		t.Errorf("got %+v after wallet1 was settled, want only wallet2", got)
	}
}

// TestPostgresSettle_StampsRowsOnce: settle writes the signature and the time
// that the providers UI shows ("Last paid on <date>, tx <sig>"), never
// overwrites a row that is settled already, and says so.
func TestPostgresSettle_StampsRowsOnce(t *testing.T) {
	pool, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()
	s, byHand := newSettlement(10_000_000, 10_000_000), newSettlement(10_000_000, 10_000_000)
	for _, row := range []*Settlement{s, byHand} {
		if err := store.InsertSettlement(ctx, row); err != nil {
			t.Fatalf("InsertSettlement: %v", err)
		}
	}
	db, err := store.lockPayouts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()

	const txSig = "Sig1111111111111111111111111111111111111111Z"
	a := recordFor(t, db, s, txSig)
	before := time.Now().UTC().Add(-1 * time.Second)
	if n, err := db.settle(ctx, a); err != nil || n != 0 {
		t.Fatalf("settle: %d, %v", n, err)
	}
	if _, err := db.settle(ctx, a); err == nil {
		t.Error("a closed payout was settled again")
	}
	got, err := store.GetSettlementBySession(ctx, s.SessionID)
	if err != nil {
		t.Fatalf("GetSettlementBySession: %v", err)
	}
	if got.TxSignature != txSig || got.SettledAt == nil ||
		got.SettledAt.Before(before) || got.SettledAt.After(time.Now().UTC().Add(time.Second)) {
		t.Errorf("tx_signature=%q settled_at=%v, want %q and now", got.TxSignature, got.SettledAt, txSig)
	}

	const handSig = "HandSig111111111111111111111111111111111111Z"
	a = recordFor(t, db, byHand, "LateSig111111111111111111111111111111111111Z")
	settledWith(t, pool, "grid_settlement", handSig, byHand.ID)
	if n, err := db.settle(ctx, a); err != nil || n != 1 {
		t.Errorf("settle after a person did: %d, %v; want 1 row reported", n, err)
	}
	if got, err = store.GetSettlementBySession(ctx, byHand.SessionID); err != nil || got.TxSignature != handSig {
		t.Errorf("tx_signature = %q, %v; want the first one, %q", got.TxSignature, err, handSig)
	}
}

// The lock's connection must not lose a recorded payout when Postgres crashes,
// even where the database is set to commit without waiting for the disk.
func TestPostgresLockPayouts_CommitsDurably(t *testing.T) {
	pool, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `ALTER ROLE CURRENT_USER SET synchronous_commit = off`); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `ALTER ROLE CURRENT_USER RESET synchronous_commit`) //nolint:errcheck
	db, err := store.lockPayouts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	var got string
	if err := db.conn.QueryRow(ctx, `SHOW synchronous_commit`).Scan(&got); err != nil || got != "on" {
		t.Fatalf("synchronous_commit = %q, %v; want on", got, err)
	}
}

// TestPostgresInsertSettlement_IdempotentOnSessionID verifies that
// re-inserting with the same session_id is silently absorbed by the
// `ON CONFLICT (session_id) DO NOTHING` clause — NOT a duplicate-key
// error and NOT a silent overwrite. The original row's columns must
// survive intact so the worker doesn't lose audit data.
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

// TestPostgresFailures_BumpCounterAndStampError verifies the bookkeeping of a
// payout that could not be signed, and of one that did not land.
func TestPostgresFailures_BumpCounterAndStampError(t *testing.T) {
	_, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := newSettlement(10_000_000, 10_000_000)
	if err := store.InsertSettlement(ctx, s); err != nil {
		t.Fatalf("InsertSettlement: %v", err)
	}
	db, err := store.lockPayouts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	if err := db.noteFailure(ctx, sessionLedger, []uuid.UUID{s.ID}, "rpc node unreachable"); err != nil {
		t.Fatalf("noteFailure: %v", err)
	}
	a := recordFor(t, db, s, "sig")
	a.why = "never landed"
	if err := db.release(ctx, a, "expired"); err != nil {
		t.Fatalf("release: %v", err)
	}
	got, err := store.GetSettlementBySession(ctx, s.SessionID)
	if err != nil {
		t.Fatalf("GetSettlementBySession: %v", err)
	}
	if got.SettleAttempts != 2 || got.LastError != "never landed" || got.SettledAt != nil {
		t.Errorf("settle_attempts=%d last_error=%q settled_at=%v, want 2, the last error, NULL",
			got.SettleAttempts, got.LastError, got.SettledAt)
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
// the binding yet at session-end time — the worker re-resolves before
// submit).
func TestPostgresInsertSettlement_HandlesNullableProviderWallet(t *testing.T) {
	pool, store, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	unpaidSessions(t, store) // before the row, so it does not wait for the one-time check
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

	// And the row must NOT appear in the worker's batch — the
	// `provider_wallet IS NOT NULL` predicate excludes it until the
	// late-bind path stamps a real wallet.
	if got := unpaidSessions(t, store); len(got) != 0 {
		t.Errorf("row with NULL provider_wallet leaked into the batches: %+v", got)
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

// TestSumProviderEarnings_FoldsSettledOnChainGrid is the #758 regression:
// before the fix, SumProviderEarnings summed only usage_event.cost_cents, so
// a provider whose entire earnings were real on-chain build settlements (the
// prod reality — Hatice's Mac earned 4.675 $GRID across 4 settled builds while
// usage_event.cost_cents summed to ~0) saw "0 $GRID" on the dashboard. This
// test inserts settled build-settlement rows for a provider with ZERO
// usage_event rows and asserts the on-chain provider_share surfaces as
// non-zero TotalEarned (in micros), with the settled-build count + the
// SettledGrid micros populated and currency flipped to GRID.
func TestSumProviderEarnings_FoldsSettledOnChainGrid(t *testing.T) {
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
	// Mark both settled (stamps settled_at) — only settled rows count.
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
	if tot.PendingPayoutMicros != wantMicros {
		t.Errorf("PendingPayoutMicros = %d, want %d", tot.PendingPayoutMicros, wantMicros)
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

// TestSumProviderEarnings_OnlyCountsSettled asserts an UNSETTLED build
// settlement (settled_at IS NULL — queued but not yet on-chain) does NOT
// inflate the headline. The dashboard figure must be "confirmed on-chain",
// not "pending". See #758.
func TestSumProviderEarnings_OnlyCountsSettled(t *testing.T) {
	pool, gridStore, cleanup := newPostgresFixture(t)
	defer cleanup()
	ctx := context.Background()

	providerID := uuid.New()
	b := newBuildSettlement(2_000_000_000, 2_000_000_000)
	b.ProviderID = providerID
	if err := gridStore.InsertBuildSettlement(ctx, b); err != nil {
		t.Fatalf("InsertBuildSettlement: %v", err)
	}
	// Deliberately NOT marked settled.

	bs := billingstore.New(pool)
	tot, err := bs.SumProviderEarnings(ctx, providerID, time.Now().UTC())
	if err != nil {
		t.Fatalf("SumProviderEarnings: %v", err)
	}
	if tot.SettledGridMicros != 0 {
		t.Errorf("SettledGridMicros = %d, want 0 (row not settled)", tot.SettledGridMicros)
	}
	if tot.SettledBuilds != 0 {
		t.Errorf("SettledBuilds = %d, want 0 (row not settled)", tot.SettledBuilds)
	}
	if tot.LifetimeMicros != 0 {
		t.Errorf("LifetimeMicros = %d, want 0", tot.LifetimeMicros)
	}
}
