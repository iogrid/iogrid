//go:build integration
// +build integration

// Integration tests for the Postgres-backed Store. Each test gets its own
// empty database on the server in DATABASE_URL or, without that, a one-shot
// Postgres container via ory/dockertest (same harness as identity-svc). It
// applies the embedded migrations, and exercises the critical paths:
//
//   - pairing: the contract in pairing_test.go
//   - provider CRUD: create → get → update → list with filters
//   - scheduling config: defaults when row missing, upsert round-trip
//   - audit events: append + list + in-process subscribe fan-out
//   - earnings: credit + sum/byType breakdown
//   - persistence: data survives reconnect (the bug this issue closes)
//
// Run via: go test -tags=integration ./internal/store/...
//
// Skips automatically when docker is unavailable so CI runs without it.
package store

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ory/dockertest/v3"
	"github.com/ory/dockertest/v3/docker"

	pdb "github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// pgFixture brings up an empty database, applies migrations, and hands back
// the pool + dsn. Caller defers cleanup.
func pgFixture(t *testing.T) (*pgxpool.Pool, string, func()) {
	t.Helper()
	if server := os.Getenv("DATABASE_URL"); server != "" {
		return pgDatabase(t, server)
	}
	pool, err := dockertest.NewPool("")
	if err != nil {
		t.Skipf("dockertest pool unavailable: %v", err)
	}
	if err := pool.Client.Ping(); err != nil {
		t.Skipf("docker daemon unavailable: %v", err)
	}
	resource, err := pool.RunWithOptions(&dockertest.RunOptions{
		Repository: "postgres",
		Tag:        "16-alpine",
		Env: []string{
			"POSTGRES_PASSWORD=secret",
			"POSTGRES_DB=providers",
			"listen_addresses='*'",
		},
	}, func(cfg *docker.HostConfig) {
		cfg.AutoRemove = true
		cfg.RestartPolicy = docker.RestartPolicy{Name: "no"}
	})
	if err != nil {
		t.Fatalf("docker run postgres: %v", err)
	}
	_ = resource.Expire(120)

	dsn := fmt.Sprintf("postgres://postgres:secret@%s/providers?sslmode=disable", resource.GetHostPort("5432/tcp"))
	var pgxPool *pgxpool.Pool
	if err := pool.Retry(func() error {
		p, err := pgxpool.New(context.Background(), dsn)
		if err != nil {
			return err
		}
		if err := p.Ping(context.Background()); err != nil {
			p.Close()
			return err
		}
		pgxPool = p
		return nil
	}); err != nil {
		t.Fatalf("postgres ready: %v", err)
	}
	if err := pdb.Apply(context.Background(), dsn); err != nil {
		t.Fatalf("migrations: %v", err)
	}
	cleanup := func() {
		pgxPool.Close()
		_ = pool.Purge(resource)
	}
	return pgxPool, dsn, cleanup
}

// pgDatabase creates a database for one test on an existing server.
func pgDatabase(t *testing.T, server string) (*pgxpool.Pool, string, func()) {
	t.Helper()
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	name := "store_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create the test database: %v", err)
	}
	u, err := url.Parse(server)
	if err != nil {
		t.Fatal("DATABASE_URL is not a URL")
	}
	u.Path = "/" + name
	if err := pdb.Apply(ctx, u.String()); err != nil {
		t.Fatalf("migrations: %v", err)
	}
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	return pool, u.String(), func() {
		pool.Close()
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		admin.Close()
	}
}

func TestPgStore_Pairing(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testPairing(t, NewPostgres(pool))
}

func TestPgStore_OnlyKinds(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testOnlyKinds(t, NewPostgres(pool))
}

// A server from before there were limits writes an entry without one when a limited machine pairs there
// for another account. The limit is that of the machine all the same.
func TestPgStore_OnlyKinds_LeftOutByAServerFromBefore(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, st, key := t.Context(), NewPostgres(pool), []byte(uuid.NewString())
	pair := func(owner string, key []byte, only ...string) *Provider {
		t.Helper()
		tok, err := st.IssuePairingToken(ctx, owner, "", time.Minute, only...)
		if err != nil {
			t.Fatal(err)
		}
		p := &Provider{PublicKey: key}
		p.Capabilities, p.HostInfo.Cards = everything()
		if err := st.Pair(ctx, tok, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pair(uuid.NewString(), key, providerauth.KindIOSBuild)
	owner := uuid.NewString()
	there := pair(owner, key)
	free := pair(owner, []byte(uuid.NewString()))
	can, _ := everything()
	if _, err := pool.Exec(ctx, `
		UPDATE providers SET only_kinds = NULL, supported_types = $2, program_enabled = TRUE, internet_enabled = TRUE WHERE id = $1`,
		there.ID, can.SupportedTypes); err != nil {
		t.Fatal(err)
	}
	all, _, err := st.ListProviders(ctx, ListOptions{OwnerUserID: owner})
	if err != nil || len(all) != 2 {
		t.Fatalf("%d computers, %v", len(all), err)
	}
	for _, p := range all {
		limited := slices.Equal(does(p), []string{providerauth.KindIOSBuild, "iphone flag"}) && slices.Equal(p.OnlyKinds, providerauth.Limit{providerauth.KindIOSBuild})
		if p.ID == there.ID && !limited || p.ID == free.ID && (p.OnlyKinds != nil || !p.Capabilities.ProgramEnabled) {
			t.Errorf("the limited one: %v; the limit %q, it does %q", p.ID == there.ID, p.OnlyKinds, does(p))
		}
	}
	if again := pair(owner, key); !slices.Equal(again.OnlyKinds, providerauth.Limit{providerauth.KindIOSBuild}) {
		t.Errorf("paired once more: %q", again.OnlyKinds)
	}
}

func TestPgStore_CheckAndRemoval(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testCheckAndRemoval(t, NewPostgres(pool))
}

func TestPgStore_Pause(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testPause(t, NewPostgres(pool))
}

func TestPgStore_Hold(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testHold(t, NewPostgres(pool))
}

func TestPgStore_Programs(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testPrograms(t, NewPostgres(pool))
}

func TestPgStore_OwnerTerms(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testOwnerTerms(t, NewPostgres(pool))

	// The same answer twice is one row, and nothing that was said is ever written over.
	ctx, st, owner := context.Background(), NewPostgres(pool), uuid.NewString()
	for _, yes := range []bool{true, true, false, false, true} {
		if err := st.AnswerTerms(ctx, owner, TermsForPrograms, yes); err != nil {
			t.Fatal(err)
		}
	}
	var said []bool
	if err := pool.QueryRow(ctx, `SELECT array_agg(yes ORDER BY id) FROM owner_terms WHERE owner_user_id = $1`, owner).Scan(&said); err != nil ||
		!slices.Equal(said, []bool{true, false, true}) {
		t.Errorf("%v, %v", said, err)
	}
}

// Who has asked for the check of a Mac before there was a place for the answers has said yes already.
func TestPgStore_OwnerTermsFromBefore(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, st := context.Background(), NewPostgres(pool)
	early, late := uuid.NewString(), uuid.NewString()
	for owner, version := range map[string]string{early: "2026-12-26", late: TermsForPrograms} {
		mac := &Provider{OwnerUserID: owner, DisplayName: "mac", PublicKey: []byte(owner), Capabilities: Capability{IOSBuildEnabled: true}}
		if err := st.CreateProvider(ctx, mac); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AskForCheck(ctx, mac.ID, owner, version); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := pdb.Migrations.ReadFile("migrations/0015_owner_terms.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, _ := strings.Cut(string(raw), "-- +goose Down")
	for _, part := range []string{down, up, up} { // as before it, and then as two pods that start at the same time
		if _, err := pool.Exec(ctx, part); err != nil {
			t.Fatal(err)
		}
	}
	for owner, want := range map[string]bool{early: false, late: true} {
		if got, err := st.OwnerTerms(ctx, owner); err != nil || got.ForPrograms() != want || got.Accepted == "" {
			t.Errorf("%+v, want for programs %v, %v", got, want, err)
		}
	}
	rows := 0
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM owner_terms`).Scan(&rows); err != nil || rows != 2 {
		t.Errorf("%d rows, %v", rows, err)
	}
}

func TestPgStore_AI(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testAI(t, NewPostgres(pool))
}

func TestPgStore_ProviderCRUD(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	owner := uuid.NewString()
	p := &Provider{
		OwnerUserID: owner,
		DisplayName: "my mac",
		HostInfo: HostInfo{
			Platform: PlatformMacOS, Architecture: "arm64", OSVersion: "macOS 26.5.1 Tahoe",
			DaemonVersion: "0.1.4", TotalMemoryMiB: 16384, CPUModel: "Apple M1", CPULogicalCores: 8,
			GPUModels: []string{},
			Cards:     []Card{{Name: "a card", MemoryMiB: 12288, Driver: "550.90.12", Cannot: "a sentence"}},
			Model:     "Mac16,10",
		},
		Capabilities: Capability{
			SupportedTypes:   []string{"bandwidth", "ios_build"},
			IOSBuildEnabled:  true,
			HostMacosVersion: 15, // #746: migration 0003 column round-trip

			AndroidBuildEnabled: true,
			ProgramEnabled:      true,
			InternetEnabled:     true,
		},
	}
	if err := s.CreateProvider(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	if p.ID == "" {
		t.Fatalf("expected ID to be assigned")
	}

	got, err := s.GetProvider(ctx, p.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.DisplayName != "my mac" {
		t.Fatalf("wrong display name %q", got.DisplayName)
	}
	if !reflect.DeepEqual(got.HostInfo, p.HostInfo) {
		t.Fatalf("host info round-trip: %+v", got.HostInfo)
	}
	if len(got.Capabilities.SupportedTypes) != 2 || !got.Capabilities.IOSBuildEnabled {
		t.Fatalf("capabilities round-trip: %+v", got.Capabilities)
	}
	if got.Capabilities.HostMacosVersion != 15 {
		t.Fatalf("host_macos_version round-trip: %d", got.Capabilities.HostMacosVersion)
	}
	if !got.Capabilities.AndroidBuildEnabled {
		t.Fatal("android_build_enabled round-trip")
	}
	if !got.Capabilities.ProgramEnabled || !got.Capabilities.InternetEnabled {
		t.Fatalf("programs round-trip: %+v", got.Capabilities)
	}

	got.DisplayName, got.Capabilities.AndroidBuildEnabled = "renamed", false
	got.Capabilities.InternetEnabled = false
	if err := put(ctx, s, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	after, _ := s.GetProvider(ctx, p.ID)
	if !reflect.DeepEqual(after.HostInfo, p.HostInfo) {
		t.Fatalf("host info after an update: %+v", after.HostInfo)
	}
	if after.DisplayName != "renamed" || after.Capabilities.AndroidBuildEnabled ||
		after.Capabilities.InternetEnabled || !after.Capabilities.ProgramEnabled {
		t.Fatalf("update did not stick: %q, %+v", after.DisplayName, after.Capabilities)
	}
	after.HostInfo.Cards, after.HostInfo.Model = nil, "laptop"
	if err := put(ctx, s, after); err != nil {
		t.Fatalf("a computer without a card: %v", err)
	}
	if none, _ := s.GetProvider(ctx, p.ID); len(none.HostInfo.Cards) != 0 || none.HostInfo.Model != "laptop" {
		t.Fatalf("cards that are gone, and another model: %+v", none.HostInfo)
	}

	if _, err := s.GetProvider(ctx, uuid.NewString()); err == nil {
		t.Fatalf("expected ErrNotFound for unknown UUID")
	}
	if _, err := s.GetProvider(ctx, "not-a-uuid"); err == nil {
		t.Fatalf("expected ErrNotFound for malformed id")
	}
}

func TestPgStore_ListProvidersFilter(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	ownerA := uuid.NewString()
	ownerB := uuid.NewString()
	_ = s.CreateProvider(ctx, &Provider{OwnerUserID: ownerA, Status: StatusActive, DisplayName: "a1"})
	_ = s.CreateProvider(ctx, &Provider{OwnerUserID: ownerA, Status: StatusOffline, DisplayName: "a2"})
	_ = s.CreateProvider(ctx, &Provider{OwnerUserID: ownerB, Status: StatusActive, DisplayName: "b1"})

	all, _, err := s.ListProviders(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3, got %d", len(all))
	}

	bo, _, _ := s.ListProviders(ctx, ListOptions{OwnerUserID: ownerA})
	if len(bo) != 2 {
		t.Fatalf("expected 2 for owner A, got %d", len(bo))
	}
	off, _, _ := s.ListProviders(ctx, ListOptions{Status: StatusOffline})
	if len(off) != 1 {
		t.Fatalf("expected 1 offline, got %d", len(off))
	}
}

func TestPgStore_SchedulingConfigDefaults(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	pid := uuid.NewString()
	cfg, err := s.GetSchedulingConfig(ctx, pid)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if cfg.BandwidthCapGB != 50 || cfg.CPUCapPct != 30 || cfg.MemoryCapPct != 25 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if !cfg.IdleEnabled || cfg.IdleThresholdSecs != 300 {
		t.Fatalf("expected idle defaults: %+v", cfg)
	}
	if len(cfg.AllowedCategories) == 0 {
		t.Fatalf("expected default categories")
	}
}

func TestPgStore_SchedulingConfigUpsert(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	pid := uuid.NewString()
	updatedBy := uuid.NewString()
	cfg := &SchedulingConfig{
		ProviderID:           pid,
		BandwidthCapGB:       99,
		CPUCapPct:            70,
		MemoryCapPct:         60,
		GPUCapWhenIdlePct:    80,
		GPUCapWhenActivePct:  10,
		IdleEnabled:          false,
		IdleThresholdSecs:    600,
		AllowedCategories:    []string{"e_commerce", "seo"},
		DisallowedCategories: []string{"adult"},
		DestinationBlocklist: []string{"evil.com"},
		PerCustomerMinutesCap: 30,
		UpdatedByUserID:      updatedBy,
		CalendarWindows: []CalendarWindow{
			{DaysOfWeek: []uint32{1, 2, 3}, StartLocal: "09:00", EndLocal: "17:00", Timezone: "America/Los_Angeles"},
		},
	}
	if _, err := s.UpdateSchedulingConfig(ctx, cfg); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	got, err := s.GetSchedulingConfig(ctx, pid)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.BandwidthCapGB != 99 || got.IdleEnabled || len(got.CalendarWindows) != 1 {
		t.Fatalf("upsert round-trip mismatch: %+v", got)
	}
	if got.CalendarWindows[0].StartLocal != "09:00" {
		t.Fatalf("calendar window not preserved: %+v", got.CalendarWindows)
	}

	// Update again — verify the upsert overwrites.
	cfg.BandwidthCapGB = 200
	if _, err := s.UpdateSchedulingConfig(ctx, cfg); err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	got2, _ := s.GetSchedulingConfig(ctx, pid)
	if got2.BandwidthCapGB != 200 {
		t.Fatalf("second upsert did not stick: %d", got2.BandwidthCapGB)
	}
}

func TestPgStore_AuditAppendListSubscribe(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	pid := uuid.NewString()

	sub, cancelSub := s.SubscribeAuditEvents(pid)
	defer cancelSub()

	for i := 0; i < 3; i++ {
		_ = s.AppendAuditEvent(ctx, AuditEvent{ProviderID: pid, Kind: "EVENT_KIND_WORKLOAD_DISPATCHED"})
	}
	_ = s.AppendAuditEvent(ctx, AuditEvent{ProviderID: uuid.NewString(), Kind: "x"})

	events, _, err := s.ListAuditEvents(ctx, pid, AuditQuery{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 events for pid, got %d", len(events))
	}

	got := 0
	timeout := time.After(2 * time.Second)
	for got < 3 {
		select {
		case <-sub:
			got++
		case <-timeout:
			t.Fatalf("only received %d/3 events via subscription", got)
		}
	}

	// One that is delivered twice is one row, and the open page shows it once.
	twice := AuditEvent{ID: uuid.NewString(), ProviderID: pid, Kind: "EVENT_KIND_ABUSE_FLAGGED"}
	for i := 0; i < 2; i++ {
		if err := s.AppendAuditEvent(ctx, twice); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AppendAuditEvent(ctx, AuditEvent{ProviderID: pid, Kind: "the last"}); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for len(kinds) == 0 || kinds[len(kinds)-1] != "the last" {
		select {
		case e := <-sub:
			kinds = append(kinds, e.Kind)
		case <-time.After(2 * time.Second):
			t.Fatalf("the page got %v", kinds)
		}
	}
	if len(kinds) != 2 {
		t.Errorf("the page got %v", kinds)
	}
}

func TestPgStore_EarningsSummary(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	p1 := uuid.NewString()
	p2 := uuid.NewString()
	now := time.Now().UTC()
	if err := s.CreditEarnings(ctx, EarningsEntry{ProviderID: p1, WorkloadType: "bandwidth", OccurredAt: now, Currency: "GRID", Micros: 100}); err != nil {
		t.Fatalf("credit: %v", err)
	}
	if err := s.CreditEarnings(ctx, EarningsEntry{ProviderID: p1, WorkloadType: "docker", OccurredAt: now, Currency: "GRID", Micros: 250}); err != nil {
		t.Fatalf("credit: %v", err)
	}
	if err := s.CreditEarnings(ctx, EarningsEntry{ProviderID: p2, WorkloadType: "bandwidth", OccurredAt: now, Currency: "GRID", Micros: 999}); err != nil {
		t.Fatalf("credit: %v", err)
	}

	total, byType, currency, err := s.SumEarnings(ctx, p1, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("sum: %v", err)
	}
	if total != 350 {
		t.Fatalf("total: got %d want 350", total)
	}
	if byType["bandwidth"] != 100 || byType["docker"] != 250 {
		t.Fatalf("breakdown: %+v", byType)
	}
	if currency != "GRID" {
		t.Fatalf("currency: %q", currency)
	}

	// Empty-provider path: a provider with zero credited entries must
	// still get the Phase-0 native ledger currency (GRID) back, NOT the
	// legacy "USD" default — that's what makes /provide/earnings render
	// "0 $GRID" instead of "$0.00" / "—" (#312).
	noEarnings := uuid.NewString()
	total, byType, currency, err = s.SumEarnings(ctx, noEarnings, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("empty sum: %v", err)
	}
	if total != 0 || len(byType) != 0 {
		t.Fatalf("empty provider should have zero earnings, got total=%d byType=%+v", total, byType)
	}
	if currency != "GRID" {
		t.Fatalf("empty-provider currency: got %q want GRID", currency)
	}

	// Credit-time default: an entry with Currency:"" must be persisted
	// as "GRID" (not "USD"); regression for the future when workloads-svc
	// starts crediting earnings without explicitly setting currency.
	pDefault := uuid.NewString()
	if err := s.CreditEarnings(ctx, EarningsEntry{ProviderID: pDefault, WorkloadType: "gpu", OccurredAt: now, Currency: "", Micros: 7}); err != nil {
		t.Fatalf("credit: %v", err)
	}
	_, _, currency, err = s.SumEarnings(ctx, pDefault, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("default sum: %v", err)
	}
	if currency != "GRID" {
		t.Fatalf("CreditEarnings empty-currency default: got %q want GRID", currency)
	}
}

// TestPgStore_SurvivesReconnect is the regression test for #242 — the whole
// reason the in-memory store had to go. Provider record persists across
// pool teardown, exactly like a pod restart.
func TestPgStore_SurvivesReconnect(t *testing.T) {
	_, dsn, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()

	owner := uuid.NewString()
	p := &Provider{
		OwnerUserID: owner,
		DisplayName: "sam-mac",
		HostInfo:    HostInfo{Platform: PlatformMacOS},
	}

	// Phase 1: write with a fresh pool.
	pool1, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool1: %v", err)
	}
	s1 := NewPostgres(pool1)
	if err := s1.CreateProvider(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	pool1.Close()

	// Phase 2: simulate pod restart with a fresh pool and confirm the row is still there.
	pool2, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool2: %v", err)
	}
	defer pool2.Close()
	s2 := NewPostgres(pool2)
	got, err := s2.GetProvider(ctx, p.ID)
	if err != nil {
		t.Fatalf("get after reconnect: %v", err)
	}
	if got.DisplayName != "sam-mac" {
		t.Fatalf("provider did not survive reconnect: %+v", got)
	}
}

// --- #325 — per-owner primary provider (Postgres) ---------------------

// TestPgStore_CreateProvider_AutoPromotesFirst documents the
// "first daemon for an owner is auto-primary" contract on the real
// SQL backend. The single-daemon case (vast majority of users) must
// never need to touch the picker.
func TestPgStore_CreateProvider_AutoPromotesFirst(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	owner := uuid.NewString()
	p := &Provider{OwnerUserID: owner, DisplayName: "first"}
	if err := s.CreateProvider(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := s.GetProvider(ctx, p.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.IsPrimary {
		t.Fatalf("first daemon should be auto-primary, got is_primary=false")
	}
}

// TestPgStore_CreateProvider_SecondNotPrimary asserts the second pair
// for the same owner stays non-primary. Pre-#325 the BFF's "first
// ACTIVE" selector silently switched between the two — multi-daemon
// owners saw the wrong daemon's caps on /provide/schedule.
func TestPgStore_CreateProvider_SecondNotPrimary(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	owner := uuid.NewString()
	p1 := &Provider{OwnerUserID: owner, DisplayName: "first"}
	p2 := &Provider{OwnerUserID: owner, DisplayName: "second"}
	if err := s.CreateProvider(ctx, p1); err != nil {
		t.Fatalf("p1 create: %v", err)
	}
	if err := s.CreateProvider(ctx, p2); err != nil {
		t.Fatalf("p2 create: %v", err)
	}
	got1, _ := s.GetProvider(ctx, p1.ID)
	got2, _ := s.GetProvider(ctx, p2.ID)
	if !got1.IsPrimary {
		t.Fatalf("first should remain primary, got false")
	}
	if got2.IsPrimary {
		t.Fatalf("second should NOT be primary, got true")
	}
}

// TestPgStore_SetPrimaryProvider_AtomicSwap exercises the canonical
// promote-second-daemon flow that the owner of several machines needs.
func TestPgStore_SetPrimaryProvider_AtomicSwap(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	owner := uuid.NewString()
	p1 := &Provider{OwnerUserID: owner, DisplayName: "first"}
	p2 := &Provider{OwnerUserID: owner, DisplayName: "second"}
	_ = s.CreateProvider(ctx, p1)
	_ = s.CreateProvider(ctx, p2)

	out, err := s.SetPrimaryProvider(ctx, owner, p2.ID)
	if err != nil {
		t.Fatalf("set primary: %v", err)
	}
	if out.ID != p2.ID || !out.IsPrimary {
		t.Fatalf("returned row should be promoted second: %+v", out)
	}
	got1, _ := s.GetProvider(ctx, p1.ID)
	got2, _ := s.GetProvider(ctx, p2.ID)
	if got1.IsPrimary {
		t.Fatalf("prior primary should be cleared")
	}
	if !got2.IsPrimary {
		t.Fatalf("new primary should be set")
	}
}

// TestPgStore_SetPrimaryProvider_NotOwner asserts a swap targeting a
// row owned by someone else returns ErrNotFound (handler maps to
// PermissionDenied).
func TestPgStore_SetPrimaryProvider_NotOwner(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	ownerA := uuid.NewString()
	ownerB := uuid.NewString()
	p := &Provider{OwnerUserID: ownerA, DisplayName: "owned-by-A"}
	_ = s.CreateProvider(ctx, p)
	if _, err := s.SetPrimaryProvider(ctx, ownerB, p.ID); err == nil {
		t.Fatalf("expected error when caller doesn't own the provider")
	}
	// And A's row is still primary (the failed swap must not have
	// cleared it).
	got, _ := s.GetProvider(ctx, p.ID)
	if !got.IsPrimary {
		t.Fatalf("legitimate primary should NOT be cleared by a failed cross-owner swap")
	}
}

// TestPgStore_SelectProviderForOwner_PrimaryFirst documents the SQL
// ordering invariant: is_primary DESC wins regardless of recency.
func TestPgStore_SelectProviderForOwner_PrimaryFirst(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	owner := uuid.NewString()
	old := &Provider{OwnerUserID: owner, DisplayName: "primary-but-old", RegisteredAt: time.Now().Add(-24 * time.Hour), LastSeenAt: time.Now().Add(-24 * time.Hour)}
	fresh := &Provider{OwnerUserID: owner, DisplayName: "non-primary-but-fresh", RegisteredAt: time.Now(), LastSeenAt: time.Now()}
	_ = s.CreateProvider(ctx, old)   // auto-primary
	_ = s.CreateProvider(ctx, fresh) // not primary
	got, err := s.SelectProviderForOwner(ctx, owner)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if got == nil || got.ID != old.ID {
		t.Fatalf("primary should beat fresher non-primary: %+v", got)
	}
}

// TestPgStore_SelectProviderForOwner_EmptyOwnerReturnsNil locks in the
// (nil, nil) empty-state contract used by /provide/* gating (#313).
func TestPgStore_SelectProviderForOwner_EmptyOwnerReturnsNil(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)
	got, err := s.SelectProviderForOwner(ctx, uuid.NewString())
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil for empty owner, got %+v", got)
	}
}

// TestPgStore_PrimaryUniqueConstraint is a backstop verifying the
// partial unique index actually prevents two-primaries-per-owner
// drift in the SQL — even if our application code regresses, the
// constraint should catch the second row.
func TestPgStore_PrimaryUniqueConstraint(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	s := NewPostgres(pool)

	owner := uuid.NewString()
	p1 := &Provider{OwnerUserID: owner, DisplayName: "p1"}
	p2 := &Provider{OwnerUserID: owner, DisplayName: "p2", IsPrimary: true}
	if err := s.CreateProvider(ctx, p1); err != nil {
		t.Fatalf("p1 create: %v", err)
	}
	// p2 explicitly tries to insert with IsPrimary=true. Because p1 is
	// already primary for this owner, the partial unique index must
	// reject it as ErrAlreadyExists.
	err := s.CreateProvider(ctx, p2)
	if err == nil {
		t.Fatalf("expected unique-violation on second-primary insert")
	}
}

func TestPG_CountOwnersAt(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx := context.Background()
	st := NewPostgres(pool)
	now := time.Now()
	one, two := uuid.NewString(), uuid.NewString()
	for _, p := range []Provider{
		{OwnerUserID: one, NetworkInfo: NetworkInfo{PublicIP: "93.184.215.14"}},
		{OwnerUserID: one, NetworkInfo: NetworkInfo{PublicIP: "93.184.215.14"}},
		{OwnerUserID: two, NetworkInfo: NetworkInfo{PublicIP: "93.184.215.14"}},
		{OwnerUserID: uuid.NewString(), NetworkInfo: NetworkInfo{PublicIP: "93.184.216.34"}},
		{OwnerUserID: uuid.NewString()},
		{OwnerUserID: uuid.NewString(), NetworkInfo: NetworkInfo{PublicIP: "93.184.215.14"}, Status: StatusSuspended},
		{OwnerUserID: uuid.NewString(), NetworkInfo: NetworkInfo{PublicIP: "93.184.215.14"}, LastSeenAt: now.Add(-time.Hour)},
	} {
		p.ID, p.PublicKey = uuid.NewString(), []byte(uuid.NewString())
		if p.LastSeenAt.IsZero() {
			p.LastSeenAt = now
		}
		if err := st.CreateProvider(ctx, &p); err != nil {
			t.Fatal(err)
		}
	}
	for address, want := range map[string]int{"93.184.215.14": 2, "93.184.216.34": 1, "192.0.2.3": 0, "2001:db8::1": 0} {
		if got, err := st.CountOwnersAt(ctx, address, now.Add(-time.Minute)); err != nil || got != want {
			t.Errorf("%s: %d, %v, want %d", address, got, err, want)
		}
	}
	if _, err := st.CountOwnersAt(ctx, "no address", now); err == nil {
		t.Error("no error for something that is no address")
	}
}
