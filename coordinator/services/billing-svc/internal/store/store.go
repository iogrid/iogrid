// Package store is the persistence layer for billing-svc. It speaks SQL
// to the service's private Postgres database.
//
// Domain rows are returned as plain Go structs so business logic doesn't
// import pgx types. Every write uses parameterised SQL; every read uses
// a context-scoped query.
package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a single-row lookup yields no rows.
var ErrNotFound = errors.New("store: not found")

// Migrations is embedded so the binary is self-contained — services are
// allowed to run goose-up at startup against their own database.
//
//go:embed migrations/*.sql
var Migrations embed.FS

// Store wraps a pgx pool. Construct via New.
type Store struct {
	pool *pgxpool.Pool
}

// New returns a Store backed by the given pgx pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Pool exposes the underlying pgx pool — used by ping probes and tests.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// ── Subscription rows ───────────────────────────────────────────────

// Subscription mirrors the proto Subscription message in row form.
type Subscription struct {
	ID                   uuid.UUID
	WorkspaceID          uuid.UUID
	Tier                 string
	Status               string
	StripeCustomerID     string
	StripeSubscriptionID string
	CurrentPeriodStart   *time.Time
	CurrentPeriodEnd     *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
	CanceledAt           *time.Time
}

// UpsertSubscription writes a Subscription row keyed on stripe_subscription_id.
// Called from Stripe webhooks AND from checkout-completion handlers.
func (s *Store) UpsertSubscription(ctx context.Context, sub Subscription) error {
	const q = `
INSERT INTO subscription (
    id, workspace_id, tier, status,
    stripe_customer_id, stripe_subscription_id,
    current_period_start, current_period_end,
    created_at, updated_at, canceled_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
ON CONFLICT (stripe_subscription_id) DO UPDATE SET
    tier                 = EXCLUDED.tier,
    status               = EXCLUDED.status,
    current_period_start = EXCLUDED.current_period_start,
    current_period_end   = EXCLUDED.current_period_end,
    updated_at           = now(),
    canceled_at          = EXCLUDED.canceled_at`
	if sub.ID == uuid.Nil {
		sub.ID = uuid.New()
	}
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = time.Now().UTC()
	}
	sub.UpdatedAt = time.Now().UTC()
	_, err := s.pool.Exec(ctx, q,
		sub.ID, sub.WorkspaceID, sub.Tier, sub.Status,
		sub.StripeCustomerID, sub.StripeSubscriptionID,
		sub.CurrentPeriodStart, sub.CurrentPeriodEnd,
		sub.CreatedAt, sub.UpdatedAt, sub.CanceledAt,
	)
	return err
}

// GetSubscriptionByWorkspace returns the most recent subscription for a
// workspace (a workspace can recycle subscriptions across plan changes).
func (s *Store) GetSubscriptionByWorkspace(ctx context.Context, workspaceID uuid.UUID) (*Subscription, error) {
	const q = `
SELECT id, workspace_id, tier, status,
       stripe_customer_id, stripe_subscription_id,
       current_period_start, current_period_end,
       created_at, updated_at, canceled_at
  FROM subscription
 WHERE workspace_id = $1
 ORDER BY created_at DESC
 LIMIT 1`
	var sub Subscription
	err := s.pool.QueryRow(ctx, q, workspaceID).Scan(
		&sub.ID, &sub.WorkspaceID, &sub.Tier, &sub.Status,
		&sub.StripeCustomerID, &sub.StripeSubscriptionID,
		&sub.CurrentPeriodStart, &sub.CurrentPeriodEnd,
		&sub.CreatedAt, &sub.UpdatedAt, &sub.CanceledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

// ── Invoice rows ────────────────────────────────────────────────────

// Invoice mirrors the proto Invoice message.
type Invoice struct {
	ID               uuid.UUID
	WorkspaceID      uuid.UUID
	StripeInvoiceID  string
	PeriodStart      time.Time
	PeriodEnd        time.Time
	SubtotalCents    int64
	TaxCents         int64
	TotalCents       int64
	Currency         string
	Status           string
	HostedInvoiceURL *string
	IssuedAt         *time.Time
	PaidAt           *time.Time
}

// UpsertInvoice writes/refreshes an invoice row, keyed by Stripe invoice id.
func (s *Store) UpsertInvoice(ctx context.Context, inv Invoice) error {
	const q = `
INSERT INTO invoice (
    id, workspace_id, stripe_invoice_id,
    period_start, period_end,
    subtotal_cents, tax_cents, total_cents, currency,
    status, hosted_invoice_url, issued_at, paid_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
ON CONFLICT (stripe_invoice_id) DO UPDATE SET
    status              = EXCLUDED.status,
    hosted_invoice_url  = EXCLUDED.hosted_invoice_url,
    paid_at             = EXCLUDED.paid_at`
	if inv.ID == uuid.Nil {
		inv.ID = uuid.New()
	}
	_, err := s.pool.Exec(ctx, q,
		inv.ID, inv.WorkspaceID, inv.StripeInvoiceID,
		inv.PeriodStart, inv.PeriodEnd,
		inv.SubtotalCents, inv.TaxCents, inv.TotalCents, inv.Currency,
		inv.Status, inv.HostedInvoiceURL, inv.IssuedAt, inv.PaidAt,
	)
	return err
}

// ListInvoicesByWorkspace paginates by issued_at DESC.
func (s *Store) ListInvoicesByWorkspace(ctx context.Context, workspaceID uuid.UUID, limit, offset int) ([]Invoice, error) {
	const q = `
SELECT id, workspace_id, stripe_invoice_id,
       period_start, period_end,
       subtotal_cents, tax_cents, total_cents, currency,
       status, hosted_invoice_url, issued_at, paid_at
  FROM invoice
 WHERE workspace_id = $1
 ORDER BY COALESCE(issued_at, period_start) DESC
 LIMIT $2 OFFSET $3`
	rows, err := s.pool.Query(ctx, q, workspaceID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invoice
	for rows.Next() {
		var inv Invoice
		if err := rows.Scan(
			&inv.ID, &inv.WorkspaceID, &inv.StripeInvoiceID,
			&inv.PeriodStart, &inv.PeriodEnd,
			&inv.SubtotalCents, &inv.TaxCents, &inv.TotalCents, &inv.Currency,
			&inv.Status, &inv.HostedInvoiceURL, &inv.IssuedAt, &inv.PaidAt,
		); err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// ── Usage / Metering rows ───────────────────────────────────────────

// UsageEvent mirrors a single metered workload completion.
type UsageEvent struct {
	ID           uuid.UUID
	WorkspaceID  uuid.UUID
	ProviderID   *uuid.UUID
	WorkloadID   uuid.UUID
	WorkloadType string
	Quantity     int64
	CostCents    int64
	Currency     string
	RecordedAt   time.Time
}

// RecordUsageEvent inserts a UsageEvent row. The (workload_id) UNIQUE
// constraint dedupes at-least-once NATS delivery.
func (s *Store) RecordUsageEvent(ctx context.Context, e UsageEvent) error {
	const q = `
INSERT INTO usage_event (
    id, workspace_id, provider_id, workload_id, workload_type,
    quantity, cost_cents, currency, recorded_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT (workload_id) DO NOTHING`
	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	if e.Currency == "" {
		e.Currency = "USD"
	}
	_, err := s.pool.Exec(ctx, q,
		e.ID, e.WorkspaceID, e.ProviderID, e.WorkloadID, e.WorkloadType,
		e.Quantity, e.CostCents, e.Currency, e.RecordedAt,
	)
	return err
}

// RollupDay computes and upserts daily aggregates for one calendar day
// (UTC). Idempotent — called by cron at 00:05 and also on-demand.
func (s *Store) RollupDay(ctx context.Context, day time.Time) (int64, error) {
	dayStart := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.AddDate(0, 0, 1)

	const q = `
INSERT INTO usage_aggregate_daily (
    day, workspace_id, provider_id, workload_type,
    quantity, cost_cents, currency, rolled_up_at
)
SELECT
    $1::date AS day,
    workspace_id,
    provider_id,
    workload_type,
    SUM(quantity)::bigint   AS quantity,
    SUM(cost_cents)::bigint AS cost_cents,
    currency,
    now() AS rolled_up_at
  FROM usage_event
 WHERE recorded_at >= $2 AND recorded_at < $3
 GROUP BY workspace_id, provider_id, workload_type, currency
ON CONFLICT (day, workspace_id, provider_id, workload_type) DO UPDATE SET
    quantity     = EXCLUDED.quantity,
    cost_cents   = EXCLUDED.cost_cents,
    rolled_up_at = now()`
	tag, err := s.pool.Exec(ctx, q, dayStart, dayStart, dayEnd)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ListUsageEvents returns a workspace's usage_event rows inside the
// half-open window [start, end), newest first, plus the page's cost
// subtotal in cents. typePrefix filters workload_type by prefix so the
// BANDWIDTH filter also matches the metering consumer's BANDWIDTH_VPN
// variant; "" means all types. Backs SubscriptionService.ListUsage (#675)
// — the customer /usage surface that returned 501 until this landed.
func (s *Store) ListUsageEvents(
	ctx context.Context,
	workspaceID uuid.UUID,
	start, end time.Time,
	typePrefix string,
	limit, offset int,
) ([]UsageEvent, int64, error) {
	const q = `
SELECT id, workspace_id, provider_id, workload_id, workload_type,
       quantity, cost_cents, currency, recorded_at
  FROM usage_event
 WHERE workspace_id = $1
   AND recorded_at >= $2 AND recorded_at < $3
   AND ($4 = '' OR workload_type LIKE $4 || '%')
 ORDER BY recorded_at DESC
 LIMIT $5 OFFSET $6`
	rows, err := s.pool.Query(ctx, q, workspaceID, start, end, typePrefix, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []UsageEvent
	var subtotalCents int64
	for rows.Next() {
		var e UsageEvent
		if err := rows.Scan(
			&e.ID, &e.WorkspaceID, &e.ProviderID, &e.WorkloadID, &e.WorkloadType,
			&e.Quantity, &e.CostCents, &e.Currency, &e.RecordedAt,
		); err != nil {
			return nil, 0, err
		}
		subtotalCents += e.CostCents
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, subtotalCents, nil
}

// ── Tax report rows ─────────────────────────────────────────────────

// TaxReport mirrors the tax_report row.
type TaxReport struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	TaxYear    int
	Quarter    int
	FormType   string
	CashCents  int64
	TokenCents int64
	PDFBytes   []byte
	IssuedAt   time.Time
}

// UpsertTaxReport stores a generated quarterly report PDF.
func (s *Store) UpsertTaxReport(ctx context.Context, r TaxReport) error {
	const q = `
INSERT INTO tax_report (
    id, user_id, tax_year, quarter, form_type,
    cash_cents, token_cents, pdf_bytes, issued_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT (user_id, tax_year, quarter, form_type) DO UPDATE SET
    cash_cents  = EXCLUDED.cash_cents,
    token_cents = EXCLUDED.token_cents,
    pdf_bytes   = EXCLUDED.pdf_bytes,
    issued_at   = now()`
	if r.ID == uuid.Nil {
		r.ID = uuid.New()
	}
	if r.IssuedAt.IsZero() {
		r.IssuedAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx, q,
		r.ID, r.UserID, r.TaxYear, r.Quarter, r.FormType,
		r.CashCents, r.TokenCents, r.PDFBytes, r.IssuedAt,
	)
	return err
}

// ── ApiKey rows ─────────────────────────────────────────────────────

// ApiKey mirrors proto iogrid.billing.v1.ApiKey. The plaintext token is
// NEVER stored — only sha256 hex in key_hash + the last four characters
// for UI display.
type ApiKey struct {
	ID                uuid.UUID
	WorkspaceID       uuid.UUID
	Label             string
	KeyHash           string
	LastFour          string
	Tier              string
	AllowedCategories string // comma-separated; "" = inherit
	GeoTarget         string
	KYCVerified       bool
	CreatedAt         time.Time
	LastUsedAt        *time.Time
	RevokedAt         *time.Time
	Scope             string     // the one thing it is good for; "" = everything
	UserID            *uuid.UUID // who has made it; nil when nobody knows
	DailyLimit        *int64     // what its builds may cost in 24 hours, in nano-GRID; nil = no limit of its own
}

// InsertApiKey persists a freshly-minted key. Caller is responsible for
// hashing the plaintext + populating LastFour.
func (s *Store) InsertApiKey(ctx context.Context, k ApiKey) error {
	const q = `
INSERT INTO api_key (
    id, workspace_id, label, key_hash, last_four, tier,
    allowed_categories, geo_target, kyc_verified,
    created_at, last_used_at, revoked_at, scope, user_id, daily_limit
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`
	if k.ID == uuid.Nil {
		k.ID = uuid.New()
	}
	if k.CreatedAt.IsZero() {
		k.CreatedAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx, q,
		k.ID, k.WorkspaceID, k.Label, k.KeyHash, k.LastFour, k.Tier,
		k.AllowedCategories, k.GeoTarget, k.KYCVerified,
		k.CreatedAt, k.LastUsedAt, k.RevokedAt, k.Scope, k.UserID, k.DailyLimit,
	)
	return err
}

// LookupApiKeyByHash is the hot-path used by ValidateApiKey. Returns
// ErrNotFound when no row matches OR the row is revoked.
func (s *Store) LookupApiKeyByHash(ctx context.Context, keyHash string) (*ApiKey, error) {
	const q = `
SELECT id, workspace_id, label, key_hash, last_four, tier,
       allowed_categories, geo_target, kyc_verified,
       created_at, last_used_at, revoked_at, scope, user_id, daily_limit
  FROM api_key
 WHERE key_hash = $1
   AND revoked_at IS NULL`
	var k ApiKey
	err := s.pool.QueryRow(ctx, q, keyHash).Scan(
		&k.ID, &k.WorkspaceID, &k.Label, &k.KeyHash, &k.LastFour, &k.Tier,
		&k.AllowedCategories, &k.GeoTarget, &k.KYCVerified,
		&k.CreatedAt, &k.LastUsedAt, &k.RevokedAt, &k.Scope, &k.UserID, &k.DailyLimit,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// ListApiKeysByWorkspace returns redacted keys (no plaintext) for the
// workspace, newest first. Includes revoked rows so the UI can show
// audit history.
func (s *Store) ListApiKeysByWorkspace(ctx context.Context, workspaceID uuid.UUID, limit, offset int) ([]ApiKey, error) {
	const q = `
SELECT id, workspace_id, label, key_hash, last_four, tier,
       allowed_categories, geo_target, kyc_verified,
       created_at, last_used_at, revoked_at, scope, user_id, daily_limit
  FROM api_key
 WHERE workspace_id = $1
 ORDER BY created_at DESC, id
 LIMIT $2 OFFSET $3`
	rows, err := s.pool.Query(ctx, q, workspaceID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ApiKey
	for rows.Next() {
		var k ApiKey
		if err := rows.Scan(
			&k.ID, &k.WorkspaceID, &k.Label, &k.KeyHash, &k.LastFour, &k.Tier,
			&k.AllowedCategories, &k.GeoTarget, &k.KYCVerified,
			&k.CreatedAt, &k.LastUsedAt, &k.RevokedAt, &k.Scope, &k.UserID, &k.DailyLimit,
		); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// GetApiKey returns the row by id, regardless of revoked state. Used by
// RevokeApiKey to fetch + echo the key being revoked.
func (s *Store) GetApiKey(ctx context.Context, id uuid.UUID) (*ApiKey, error) {
	const q = `
SELECT id, workspace_id, label, key_hash, last_four, tier,
       allowed_categories, geo_target, kyc_verified,
       created_at, last_used_at, revoked_at, scope, user_id, daily_limit
  FROM api_key
 WHERE id = $1`
	var k ApiKey
	err := s.pool.QueryRow(ctx, q, id).Scan(
		&k.ID, &k.WorkspaceID, &k.Label, &k.KeyHash, &k.LastFour, &k.Tier,
		&k.AllowedCategories, &k.GeoTarget, &k.KYCVerified,
		&k.CreatedAt, &k.LastUsedAt, &k.RevokedAt, &k.Scope, &k.UserID, &k.DailyLimit,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// RevokeApiKey marks the row revoked. Idempotent: calling twice is a
// no-op on the second call.
func (s *Store) RevokeApiKey(ctx context.Context, id uuid.UUID) error {
	const q = `UPDATE api_key SET revoked_at = COALESCE(revoked_at, now()) WHERE id = $1`
	tag, err := s.pool.Exec(ctx, q, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchApiKeyLastUsed bumps last_used_at. Fire-and-forget; failures are
// non-fatal for the auth path.
func (s *Store) TouchApiKeyLastUsed(ctx context.Context, id uuid.UUID) error {
	const q = `UPDATE api_key SET last_used_at = now() WHERE id = $1`
	_, err := s.pool.Exec(ctx, q, id)
	return err
}

// GuardClause prevents accidental use of an unconfigured store.
func GuardClause(s *Store) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("store not initialised")
	}
	return nil
}
