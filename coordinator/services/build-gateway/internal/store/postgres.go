// Postgres-backed Store implementation for the build-gateway.
//
// Builds MUST survive a pod restart in production: a customer who submits an
// iOS build and then polls GET /v1/builds/{id} must not get a 404 because the
// gateway pod rolled.
//
// EnsureSchema creates the tables on every start. A build is one row: `record`
// holds what every release knows, `job` (builds.Job) what ADR 0003 added. They are
// two columns because a pod of the release before writes `record` back without the
// keys it does not know, and never touches `job`; `credit` (builds.Hold) is a third one
// for the same reason. workspace_id, status and
// submitted_at are columns so that the database can filter by them.
package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Postgres is a durable Store backed by a single `builds` table. Safe for
// concurrent use (pgxpool is concurrency-safe; per-build mutations run inside
// a serialisable-by-row UPDATE … RETURNING transaction).
type Postgres struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// persistedBuild is the on-disk JSONB shape. It mirrors builds.Build but
// serialises EVERY field — including the ones builds.Build hides from the
// customer-facing HTTP JSON via `json:"-"` (ProviderAttemptID, Webhook.Secret).
// Persisting via the public json tags would silently drop those. We keep this DTO
// private to the store so the redaction guarantees on the public model stay intact.
// builds.Job has its own, persistedJob.
type persistedBuild struct {
	ID                string            `json:"id"`
	WorkspaceID       string            `json:"workspace_id"`
	SubmittedByUserID string            `json:"submitted_by_user_id"`
	GitURL            string            `json:"git_url"`
	GitRef            string            `json:"git_ref"`
	XcodeVersion      string            `json:"xcode_version"`
	BuildCommand      string            `json:"build_command"`
	SigningTeamID     string            `json:"signing_team_id"`
	EnvVars           map[string]string `json:"env_vars"`
	Status            builds.Status     `json:"status"`
	StatusNote        string            `json:"status_note"`
	ExitCode          int32             `json:"exit_code"`
	Webhook           *persistedWebhook `json:"webhook"`
	SubmittedAt       time.Time         `json:"submitted_at"`
	StartedAt         *time.Time        `json:"started_at"`
	FinishedAt        *time.Time        `json:"finished_at"`
	ProviderAttemptID string            `json:"provider_attempt_id"`
	ProviderID        string            `json:"provider_id,omitempty"`
	SettleDue         *time.Time        `json:"settle_due,omitempty"`
	SettledAt         *time.Time        `json:"settled_at,omitempty"`
	WithdrawDue       bool              `json:"withdraw_due,omitempty"`
}

// persistedJob is the shape of the column `job`. Keys that ListOpen, ListExpired and
// ListUnclosed ask for are left out when not set.
type persistedJob struct {
	// Platform is missing in what was stored before there were builds for Android.
	Platform      string              `json:"platform,omitempty"`
	Source        string              `json:"source"`
	SourceKey     string              `json:"source_key,omitempty"`
	SourceSHA256  string              `json:"source_sha256,omitempty"`
	SourceSize    int64               `json:"source_size,omitempty"`
	SourceSeenAt  *time.Time          `json:"source_seen_at,omitempty"`
	QueuedAt      *time.Time          `json:"queued_at,omitempty"`
	TimeoutSecs   int                 `json:"timeout_secs"`
	LeaseSecs     int                 `json:"lease_secs,omitempty"`
	SeenAt        *time.Time          `json:"seen_at,omitempty"`
	Nonce         string              `json:"nonce,omitempty"`
	ArtifactPaths []string            `json:"artifact_paths"`
	ResultsNote   string              `json:"results_note,omitempty"`
	Artifacts     []persistedArtifact `json:"artifacts,omitempty"`
	Statement     *builds.Envelope    `json:"statement,omitempty"`
	// A pod of a release that does not know these five drops them when it writes a build
	// back, as it does with those that this one does not know.
	ArtifactPathsOnFailure []string            `json:"artifact_paths_on_failure,omitempty"`
	ArtifactsOnFailure     []persistedArtifact `json:"artifacts_on_failure,omitempty"`
	Failure                builds.Failure      `json:"failure,omitempty"`
	Measured               *builds.Measured    `json:"measured,omitempty"`
	Errors                 []builds.BuildError `json:"errors,omitempty"`
	HasSecrets             bool                `json:"has_secrets,omitempty"`
	NeedsVM                bool                `json:"needs_vm,omitempty"`
	AnyXcode               bool                `json:"any_xcode,omitempty"`
	DemoID                 string              `json:"demo_id,omitempty"`
	KeepUntil              *time.Time          `json:"keep_until,omitempty"`
	StoreFailed            map[string]string   `json:"store_failed,omitempty"`
	GivenBack              int                 `json:"given_back,omitempty"`
	Purging                bool                `json:"purging,omitempty"`
	PurgedAt               *time.Time          `json:"purged_at,omitempty"`
	OwnerGone              bool                `json:"owner_gone,omitempty"`
}

type persistedArtifact struct {
	Name        string    `json:"name"`
	SizeBytes   int64     `json:"size_bytes"`
	Key         string    `json:"key"`
	ContentType string    `json:"content_type"`
	SHA256      string    `json:"sha256"`
	UploadedAt  time.Time `json:"uploaded_at"`
	BuildID     string    `json:"build_id,omitempty"`
	ProviderID  string    `json:"provider_id,omitempty"`
	AttemptID   string    `json:"attempt_id,omitempty"`
	Round       int       `json:"round"`
}

func toPersistedJob(j *builds.Job) *persistedJob {
	p := &persistedJob{
		Platform: j.Platform, Source: j.Source, SourceKey: j.SourceKey, SourceSHA256: j.SourceSHA256, SourceSize: j.SourceSize,
		SourceSeenAt: j.SourceSeenAt, QueuedAt: j.QueuedAt, TimeoutSecs: j.TimeoutSecs,
		LeaseSecs: j.LeaseSecs, SeenAt: j.SeenAt, Nonce: j.Nonce,
		ArtifactPaths: j.ArtifactPaths, ResultsNote: j.ResultsNote, Statement: j.Statement,
		HasSecrets: j.HasSecrets, NeedsVM: j.NeedsVM, AnyXcode: j.AnyXcode, DemoID: j.DemoID, KeepUntil: j.KeepUntil, StoreFailed: j.StoreFailed, GivenBack: j.GivenBack, Purging: j.Purging, PurgedAt: j.PurgedAt, OwnerGone: j.OwnerGone,
		ArtifactPathsOnFailure: j.ArtifactPathsOnFailure, Failure: j.Failure, Measured: j.Measured, Errors: j.Errors,
	}
	for _, a := range j.Artifacts {
		p.Artifacts = append(p.Artifacts, persistedArtifact(a))
	}
	for _, a := range j.ArtifactsOnFailure {
		p.ArtifactsOnFailure = append(p.ArtifactsOnFailure, persistedArtifact(a))
	}
	return p
}

func (p *persistedJob) toJob() builds.Job {
	j := builds.Job{
		Platform: cmp.Or(p.Platform, builds.PlatformIOS), Source: p.Source, SourceKey: p.SourceKey, SourceSHA256: p.SourceSHA256, SourceSize: p.SourceSize,
		SourceSeenAt: p.SourceSeenAt, QueuedAt: p.QueuedAt, TimeoutSecs: p.TimeoutSecs,
		LeaseSecs: p.LeaseSecs, SeenAt: p.SeenAt, Nonce: p.Nonce,
		ArtifactPaths: p.ArtifactPaths, ResultsNote: p.ResultsNote, Statement: p.Statement,
		HasSecrets: p.HasSecrets, NeedsVM: p.NeedsVM, AnyXcode: p.AnyXcode, DemoID: p.DemoID, KeepUntil: p.KeepUntil, StoreFailed: p.StoreFailed, GivenBack: p.GivenBack, Purging: p.Purging, PurgedAt: p.PurgedAt, OwnerGone: p.OwnerGone,
		ArtifactPathsOnFailure: p.ArtifactPathsOnFailure, Failure: p.Failure, Measured: p.Measured, Errors: p.Errors,
	}
	for _, a := range p.Artifacts {
		j.Artifacts = append(j.Artifacts, builds.Artifact(a))
	}
	for _, a := range p.ArtifactsOnFailure {
		j.ArtifactsOnFailure = append(j.ArtifactsOnFailure, builds.Artifact(a))
	}
	return j
}

type persistedWebhook struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

func toPersisted(b *builds.Build) *persistedBuild {
	p := &persistedBuild{
		ID:                b.ID,
		WorkspaceID:       b.WorkspaceID,
		SubmittedByUserID: b.SubmittedByUserID,
		GitURL:            b.GitURL,
		GitRef:            b.GitRef,
		XcodeVersion:      b.XcodeVersion,
		BuildCommand:      b.BuildCommand,
		SigningTeamID:     b.SigningTeamID,
		EnvVars:           b.EnvVars,
		Status:            b.Status,
		StatusNote:        b.StatusNote,
		ExitCode:          b.ExitCode,
		SubmittedAt:       b.SubmittedAt,
		StartedAt:         b.StartedAt,
		FinishedAt:        b.FinishedAt,
		ProviderAttemptID: b.ProviderAttemptID,
		ProviderID:        b.ProviderID,
		SettleDue:         b.SettleDue,
		SettledAt:         b.SettledAt,
		WithdrawDue:       b.WithdrawDue,
	}
	if b.Webhook != nil {
		p.Webhook = &persistedWebhook{URL: b.Webhook.URL, Secret: b.Webhook.Secret}
	}
	return p
}

func (p *persistedBuild) toBuild() *builds.Build {
	b := &builds.Build{
		ID:                p.ID,
		WorkspaceID:       p.WorkspaceID,
		SubmittedByUserID: p.SubmittedByUserID,
		GitURL:            p.GitURL,
		GitRef:            p.GitRef,
		XcodeVersion:      p.XcodeVersion,
		BuildCommand:      p.BuildCommand,
		SigningTeamID:     p.SigningTeamID,
		EnvVars:           p.EnvVars,
		Status:            p.Status,
		StatusNote:        p.StatusNote,
		ExitCode:          p.ExitCode,
		SubmittedAt:       p.SubmittedAt,
		StartedAt:         p.StartedAt,
		FinishedAt:        p.FinishedAt,
		ProviderAttemptID: p.ProviderAttemptID,
		ProviderID:        p.ProviderID,
		SettleDue:         p.SettleDue,
		SettledAt:         p.SettledAt,
		WithdrawDue:       p.WithdrawDue,
	}
	if p.Webhook != nil {
		b.Webhook = &builds.Webhook{URL: p.Webhook.URL, Secret: p.Webhook.Secret}
	}
	return b
}

// NewPostgres wires a Postgres-backed store over an existing pool. Callers
// SHOULD call EnsureSchema once at boot before serving traffic. now is the
// clock source — pass nil for time.Now.
func NewPostgres(pool *pgxpool.Pool, now func() time.Time) *Postgres {
	if now == nil {
		now = time.Now
	}
	return &Postgres{pool: pool, now: now}
}

var _ builds.Store = (*Postgres)(nil)

// EnsureSchema creates what is missing. It is idempotent and safe to call on every
// boot, also while pods of the release before are still running.
func (s *Postgres) EnsureSchema(ctx context.Context) error {
	if err := EnsureClosed(ctx, s.pool); err != nil {
		return err
	}
	// One pod after the other: IF NOT EXISTS does not help two that create the same table
	// at the same moment. One text is one transaction, and the lock ends with it.
	const ddl = `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS build_gateway_builds (
    id            TEXT PRIMARY KEY,
    workspace_id  TEXT NOT NULL,
    status        TEXT NOT NULL,
    submitted_at  TIMESTAMPTZ NOT NULL,
    record        JSONB NOT NULL
);
-- This takes the strongest lock on the table, so it comes first: after the index, which
-- takes a weaker one, two pods that start together, or one of them and a request, would
-- wait for each other.
ALTER TABLE build_gateway_builds ADD COLUMN IF NOT EXISTS job JSONB;
ALTER TABLE build_gateway_builds ADD COLUMN IF NOT EXISTS credit JSONB;
CREATE INDEX IF NOT EXISTS idx_build_gateway_builds_ws_submitted
    ON build_gateway_builds (workspace_id, submitted_at DESC);

-- Customers' secrets, encrypted (builds.Sealer). A row goes when its build ends.
CREATE TABLE IF NOT EXISTS build_gateway_secrets (
    build_id  TEXT PRIMARY KEY REFERENCES build_gateway_builds (id) ON DELETE CASCADE,
    sealed    BYTEA NOT NULL
);

-- total_bytes is what the log takes up to and including the line, see LogLine.Fit.
CREATE TABLE IF NOT EXISTS build_gateway_logs (
    build_id     TEXT NOT NULL REFERENCES build_gateway_builds (id) ON DELETE CASCADE,
    seq          BIGINT NOT NULL,
    stream       TEXT NOT NULL,
    text         TEXT NOT NULL,
    at           TIMESTAMPTZ NOT NULL,
    total_bytes  BIGINT NOT NULL,
    PRIMARY KEY (build_id, seq)
);

-- What the object store holds and what is on its way there. Its sums decide whether a file
-- is taken. A row goes when the object is deleted.
CREATE TABLE IF NOT EXISTS build_gateway_files (
    key           TEXT PRIMARY KEY,
    build_id      TEXT NOT NULL,
    place         TEXT NOT NULL,
    workspace_id  TEXT NOT NULL,
    bytes         BIGINT NOT NULL,
    touched_at    TIMESTAMPTZ NOT NULL
);

-- Which order with an Idempotency-Key is which build (builds.Order).
CREATE TABLE IF NOT EXISTS build_gateway_orders (
    workspace_id  TEXT NOT NULL,
    key           TEXT NOT NULL,
    fingerprint   BYTEA NOT NULL,
    build_id      TEXT NOT NULL REFERENCES build_gateway_builds (id) ON DELETE CASCADE,
    ordered_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (workspace_id, key)
);
` + installSchema
	if _, err := s.pool.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("build-gateway: ensure schema: %w", err)
	}
	return nil
}

// EnsureClosed creates the table of the closed workspaces alone. program-gateway asks it as well (Closed),
// and may be there first.
func EnsureClosed(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
-- The workspaces whose owners have deleted their accounts. A row stays: an id is not used twice.
CREATE TABLE IF NOT EXISTS build_gateway_closed_workspaces (
    workspace_id  TEXT PRIMARY KEY,
    closed_at     TIMESTAMPTZ NOT NULL
);`); err != nil {
		return fmt.Errorf("build-gateway: ensure the table of the closed workspaces: %w", err)
	}
	return nil
}

// Create implements Store.
func (s *Postgres) Create(ctx context.Context, b *builds.Build, maxOpen int) error {
	if b == nil || b.ID == "" {
		return errors.New("build: id required")
	}
	if b.WorkspaceID == "" {
		return errors.New("build: workspace_id required")
	}
	if b.SubmittedAt.IsZero() {
		b.SubmittedAt = s.now()
	}
	if b.Status == "" {
		b.Status = builds.StatusQueued
	}
	record, job, hold, err := encode(b)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// One new build of a customer at a time, or two of them would both be the last.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build-open:' || lower($1::text), 0))`, b.WorkspaceID); err != nil {
			return err
		}
		if err := mayBegin(ctx, tx, b.WorkspaceID); err != nil {
			return err
		}
		if b.Order != nil {
			if before, err := s.ordered(ctx, tx, b.WorkspaceID, b.Order.Key); err != nil {
				return err
			} else if before != nil {
				return before
			}
		}
		var open int
		if err := tx.QueryRow(ctx, `
SELECT count(*) FROM build_gateway_builds WHERE workspace_id = $1 AND status NOT IN `+terminalStatuses, b.WorkspaceID).Scan(&open); err != nil {
			return err
		}
		if open >= maxOpen {
			return builds.ErrTooManyBuilds
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_builds (id, workspace_id, status, submitted_at, record, job, credit)
VALUES ($1, $2, $3, $4, $5, $6, $7)
`, b.ID, b.WorkspaceID, string(b.Status), b.SubmittedAt, record, job, hold); err != nil {
			return err
		}
		if b.Order != nil { // the key may be there from longer ago
			if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_orders (workspace_id, key, fingerprint, build_id, ordered_at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (workspace_id, key) DO UPDATE
   SET fingerprint = EXCLUDED.fingerprint, build_id = EXCLUDED.build_id, ordered_at = EXCLUDED.ordered_at`,
				b.WorkspaceID, b.Order.Key, b.Order.Fingerprint, b.ID, s.now()); err != nil {
				return err
			}
		}
		if !b.HasSecrets {
			return nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO build_gateway_secrets (build_id, sealed) VALUES ($1, $2)`, b.ID, b.SealedSecrets)
		return err
	})
	if err != nil {
		// pgx surfaces a unique_violation as a *pgconn.PgError; we keep the
		// error message stable with the InMemory store ("id collision") so
		// the service layer's branching stays backend-agnostic.
		return fmt.Errorf("build: insert (possible id collision): %w", err)
	}
	return nil
}

// RemoveUnpaid implements Store. Its key and its secrets go with it.
func (s *Postgres) RemoveUnpaid(ctx context.Context, id string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM build_gateway_builds WHERE id = $1 AND status = $2`,
		id, string(builds.StatusAwaitingCredit)); err != nil {
		return fmt.Errorf("build: remove a refused order: %w", err)
	}
	return nil
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Postgres) ordered(ctx context.Context, q queryRower, workspaceID, key string) (*builds.OrderedBefore, error) {
	var o builds.OrderedBefore
	err := q.QueryRow(ctx, `
SELECT build_id, fingerprint FROM build_gateway_orders WHERE workspace_id = $1 AND key = $2 AND ordered_at > $3`,
		workspaceID, key, s.now().Add(-builds.KeyLife)).Scan(&o.BuildID, &o.Fingerprint)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("build: order with a key: %w", err)
	}
	return &o, nil
}

// Ordered implements Store.
func (s *Postgres) Ordered(ctx context.Context, workspaceID, key string) (*builds.OrderedBefore, error) {
	return s.ordered(ctx, s.pool, workspaceID, key)
}

// ForgetOrders implements Store.
func (s *Postgres) ForgetOrders(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM build_gateway_orders WHERE ordered_at <= $1`, s.now().Add(-builds.KeyLife)); err != nil {
		return fmt.Errorf("build: forget old orders: %w", err)
	}
	return nil
}

// CountOpen implements Store.
func (s *Postgres) CountOpen(ctx context.Context, workspaceID string) (n int, err error) {
	err = s.pool.QueryRow(ctx, `
SELECT count(*) FROM build_gateway_builds
 WHERE workspace_id = $1 AND status NOT IN `+terminalStatuses+`
   AND (job->>'artifact_paths' <> '[]' OR job ? 'artifact_paths_on_failure')`, workspaceID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("build: count open: %w", err)
	}
	return n, nil
}

// AwayBefore implements Store.
func (s *Postgres) AwayBefore(ctx context.Context, workspaceID string, from, to time.Time) (time.Duration, error) {
	var seconds int64
	err := s.pool.QueryRow(ctx, `
SELECT COALESCE(sum((credit->>'away_seconds')::bigint), 0)::bigint FROM build_gateway_builds
 WHERE workspace_id = $1 AND submitted_at < $3 AND status IN `+terminalStatuses+` AND credit ? 'away_seconds' AND credit->>'end' IS DISTINCT FROM 'own'
   AND (record->>'finished_at')::timestamptz > $2 AND (record->>'finished_at')::timestamptz <= $3`, workspaceID, from, to).Scan(&seconds)
	if err != nil {
		return 0, fmt.Errorf("build: away before: %w", err)
	}
	return time.Duration(seconds) * time.Second, nil
}

// persistedHold is the column credit. Its fields are those of builds.Hold, in that order.
type persistedHold struct {
	Open bool `json:"open,omitempty"` // asked for by its name: ListOpen, ListExpired
	credit.Hold
	APIKey  string         `json:"api_key"`
	AskedAt time.Time      `json:"asked_at"`
	End     builds.HoldEnd `json:"end,omitempty"`

	Slice         int        `json:"slice,omitempty"`
	NoAnswerSince *time.Time `json:"no_answer_since,omitempty"`
	Refused       string     `json:"refused,omitempty"`
	CountsFrom    *time.Time `json:"counts_from,omitempty"`
	CountsUntil   *time.Time `json:"counts_until,omitempty"`
	AwaySeconds   *int       `json:"away_seconds,omitempty"`

	Owner string `json:"owner,omitempty"`
}

func encode(b *builds.Build) (record, job, hold []byte, err error) {
	if record, err = json.Marshal(toPersisted(b)); err == nil {
		job, err = json.Marshal(toPersistedJob(&b.Job))
	}
	if err == nil && b.Hold != nil {
		hold, err = json.Marshal(persistedHold(*b.Hold))
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("build: marshal: %w", err)
	}
	return record, job, hold, nil
}

// Get implements Store — workspace-scoped for tenancy.
func (s *Postgres) Get(ctx context.Context, workspaceID, id string) (*builds.Build, error) {
	row := s.pool.QueryRow(ctx, `
SELECT record, job, credit FROM build_gateway_builds WHERE id = $1 AND workspace_id = $2
`, id, workspaceID)
	return scanBuild(row)
}

// GetByIDInternal implements Store — no workspace check (dispatch-token /
// mTLS callers only).
func (s *Postgres) GetByIDInternal(ctx context.Context, id string) (*builds.Build, error) {
	row := s.pool.QueryRow(ctx, `
SELECT record, job, credit FROM build_gateway_builds WHERE id = $1
`, id)
	return scanBuild(row)
}

// Update implements Store. The mutator runs inside a transaction that selects
// the current record FOR UPDATE, applies the mutation in Go, and writes the
// new record back — giving the same read-modify-write atomicity the InMemory
// store gets from its mutex.
func (s *Postgres) Update(ctx context.Context, id string, mutator func(*builds.Build) error) (*builds.Build, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("build: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row := tx.QueryRow(ctx, `
SELECT record, job, credit FROM build_gateway_builds WHERE id = $1 FOR UPDATE
`, id)
	b, err := scanBuild(row)
	if err != nil {
		return nil, err
	}
	before := b.Status
	if err := mutator(b); err != nil {
		return nil, err
	}
	record, job, hold, err := encode(b)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
UPDATE build_gateway_builds
   SET workspace_id = $2, status = $3, record = $4, job = $5, credit = $6
 WHERE id = $1
`, b.ID, b.WorkspaceID, string(b.Status), record, job, hold); err != nil {
		return nil, fmt.Errorf("build: update: %w", err)
	}
	if neverOrdered(before, b.Status) {
		if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_orders WHERE build_id = $1`, b.ID); err != nil {
			return nil, fmt.Errorf("build: free the key of an order: %w", err)
		}
	}
	if b.HasSecrets && b.Status.Terminal() {
		if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_secrets WHERE build_id = $1`, b.ID); err != nil {
			return nil, fmt.Errorf("build: delete secrets: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("build: commit: %w", err)
	}
	return clone(b), nil
}

// List implements Store — newest-first, optionally filtered by status.
func (s *Postgres) List(ctx context.Context, workspaceID string, status builds.Status, limit int) ([]*builds.Build, error) {
	return s.list(ctx, workspaceID, status, limit, "")
}

// ListForKeys implements Store.
func (s *Postgres) ListForKeys(ctx context.Context, workspaceID string, status builds.Status, limit int) ([]*builds.Build, error) {
	return s.list(ctx, workspaceID, status, limit, ` AND COALESCE(credit->>'phone_id', '') = ''`)
}

func (s *Postgres) list(ctx context.Context, workspaceID string, status builds.Status, limit int, and string) ([]*builds.Build, error) {
	q := `SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE ($1 = '' OR workspace_id = $1) AND job->>'source' IS DISTINCT FROM 'device'` + and
	args := []any{workspaceID}
	if status != "" {
		q += ` AND status = $2`
		args = append(args, string(status))
	}
	q += ` ORDER BY submitted_at DESC`
	if limit > 0 {
		q += fmt.Sprintf(` LIMIT %d`, limit)
	}
	return s.query(ctx, q, args...)
}

// ListReturned implements Store.
func (s *Postgres) ListReturned(ctx context.Context, workspaceID string, limit int) ([]*builds.Build, error) {
	return s.query(ctx, `
SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE workspace_id = $1 AND status = 'succeeded' AND job ? 'artifacts'
   AND NOT job ?| ARRAY['demo_id', 'purging', 'purged_at']
 ORDER BY submitted_at DESC LIMIT $2`, workspaceID, limit)
}

// ListOrdered implements Store.
func (s *Postgres) ListOrdered(ctx context.Context, workspaceID string, limit int) ([]*builds.Build, error) {
	return s.query(ctx, `
SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE workspace_id = $1 AND job->>'source' IS DISTINCT FROM 'device' AND NOT job ? 'demo_id'
 ORDER BY submitted_at DESC LIMIT $2`, workspaceID, limit)
}

// Holds implements Store.
func (s *Postgres) Holds(ctx context.Context, workspaceID string, ids []string) (map[string]*builds.Hold, error) {
	return s.holds(ctx, `id = ANY($1::text[]) AND workspace_id = $2 AND credit IS NOT NULL`, ids, workspaceID)
}

// PhoneHolds implements Store.
func (s *Postgres) PhoneHolds(ctx context.Context, workspaceID string, since time.Time) (map[string]*builds.Hold, error) {
	return s.holds(ctx, `workspace_id = $1 AND COALESCE(credit->>'phone_id', '') <> '' AND NOT COALESCE((credit->>'open')::boolean, false)
   AND (credit->>'counts_until')::timestamptz > $2`, workspaceID, since)
}

func (s *Postgres) holds(ctx context.Context, which string, args ...any) (map[string]*builds.Hold, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, credit FROM build_gateway_builds WHERE `+which, args...)
	if err != nil {
		return nil, fmt.Errorf("build: holds: %w", err)
	}
	out := map[string]*builds.Hold{}
	var id string
	var hold []byte
	if _, err := pgx.ForEachRow(rows, []any{&id, &hold}, func() error {
		h, err := holdOf(hold)
		out[id] = h
		return err
	}); err != nil {
		return nil, fmt.Errorf("build: holds: %w", err)
	}
	return out, nil
}

// ListRunningOn implements Store.
func (s *Postgres) ListRunningOn(ctx context.Context, providerIDs []string) ([]*builds.Build, error) {
	return s.query(ctx, `
SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE status = 'running' AND record->>'provider_id' = ANY($1::text[])
 ORDER BY submitted_at DESC`, providerIDs)
}

// ListLiveOf implements Store.
func (s *Postgres) ListLiveOf(ctx context.Context, person string) ([]*builds.Build, error) {
	return s.query(ctx, `
SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE status NOT IN `+terminalStatuses+` AND record->>'submitted_by_user_id' = $1 AND NOT COALESCE(job ? 'demo_id', FALSE)
 ORDER BY submitted_at DESC`, person)
}

func (s *Postgres) query(ctx context.Context, q string, args ...any) ([]*builds.Build, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("build: list: %w", err)
	}
	defer rows.Close()
	out := make([]*builds.Build, 0)
	for rows.Next() {
		b, err := scanBuild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("build: list rows: %w", err)
	}
	return out, nil
}

// ListOpen implements Store — every build across all workspaces the reaper has
// work with, oldest-first so it handles the longest-stuck rows first (#811). The
// keys it asks for are left out of the JSON when not set.
func (s *Postgres) ListOpen(ctx context.Context) ([]*builds.Build, error) {
	// The secrets of a build that a pod of the release before has ended.
	if _, err := s.pool.Exec(ctx, `
DELETE FROM build_gateway_secrets s USING build_gateway_builds b
 WHERE b.id = s.build_id AND b.status IN `+terminalStatuses); err != nil {
		return nil, fmt.Errorf("build: delete secrets: %w", err)
	}
	return s.query(ctx, `
SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE status NOT IN `+terminalStatuses+`
    OR record ? 'settle_due' OR record ? 'withdraw_due' OR job ? 'source_key'
    OR credit ? 'open'
 ORDER BY submitted_at ASC`)
}

const terminalStatuses = `('succeeded','failed','timed_out','cancelled','rejected')`

// ListExpired implements Store.
func (s *Postgres) ListExpired(ctx context.Context, before time.Time, limit int) ([]*builds.Build, error) {
	return s.query(ctx, `
SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE status IN `+terminalStatuses+`
   AND NOT COALESCE(job ? 'purged_at', FALSE) AND NOT COALESCE(credit ? 'open', FALSE)
   AND (COALESCE(job ? 'owner_gone', FALSE)
        OR submitted_at < $1 AND (record->>'finished_at')::timestamptz < $1
           AND COALESCE((job->>'keep_until')::timestamptz < $3, TRUE))
 ORDER BY submitted_at ASC LIMIT $2`, before, limit, s.now())
}

// Close implements Store. What begins in the workspace holds the same lock (Create, KeepOpen):
// it is there when Close returns, for its caller to end, or it finds the mark. The mark has small letters: a key that is
// a setting may write its workspace in capitals.
func (s *Postgres) Close(ctx context.Context, workspaceID string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build-open:' || lower($1::text), 0))`, workspaceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_closed_workspaces (workspace_id, closed_at) VALUES (lower($1), $2) ON CONFLICT (workspace_id) DO NOTHING`, workspaceID, s.now()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM build_gateway_orders WHERE workspace_id = $1`, workspaceID)
		return err
	})
	if err != nil {
		return fmt.Errorf("build: close a workspace: %w", err)
	}
	return nil
}

// Closed implements Store.
func (s *Postgres) Closed(ctx context.Context, workspaceID string) (bool, error) {
	return Closed(s.pool)(ctx, workspaceID)
}

// Closed says whether the owner of a workspace has deleted the account, for auth.WhileOpen.
func Closed(pool *pgxpool.Pool) func(ctx context.Context, workspaceID string) (bool, error) {
	return func(ctx context.Context, workspaceID string) (bool, error) {
		err := mayBegin(ctx, pool, workspaceID)
		if errors.Is(err, builds.ErrWorkspaceClosed) {
			return true, nil
		}
		return false, err
	}
}

// KeepOpen is for something that begins in a workspace with tx: Close waits until tx has ended, for its
// caller to end it. For a workspace that is closed it returns builds.ErrWorkspaceClosed.
func KeepOpen(ctx context.Context, tx pgx.Tx, workspaceID string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('build-open:' || lower($1::text), 0))`, workspaceID); err != nil {
		return err
	}
	return mayBegin(ctx, tx, workspaceID)
}

// mayBegin returns builds.ErrWorkspaceClosed for a closed workspace.
func mayBegin(ctx context.Context, q queryRower, workspaceID string) error {
	var closed bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM build_gateway_closed_workspaces WHERE workspace_id = lower($1))`, workspaceID).Scan(&closed); err != nil {
		return fmt.Errorf("build: is a workspace closed: %w", err)
	}
	if closed {
		return builds.ErrWorkspaceClosed
	}
	return nil
}

// ListUnclosed implements Store.
func (s *Postgres) ListUnclosed(ctx context.Context, workspaceID string, limit int) ([]*builds.Build, error) {
	return s.query(ctx, `
SELECT record - 'env_vars', job - 'statement' - 'measured' - 'errors', credit FROM build_gateway_builds
 WHERE workspace_id = $1 AND NOT COALESCE(job ? 'owner_gone', FALSE)
 ORDER BY submitted_at DESC LIMIT $2`, workspaceID, limit)
}

// Secrets implements Store.
func (s *Postgres) Secrets(ctx context.Context, id string) ([]byte, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT sealed FROM build_gateway_secrets WHERE build_id = $1`, id).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("build: read secrets: %w", err)
	}
	return sealed, nil
}

// AppendLogs implements Store. Lines of one build may arrive at several replicas at
// once; the lock gives them their numbers one after another.
func (s *Postgres) AppendLogs(ctx context.Context, id string, lines []builds.LogLine) (uint64, error) {
	var last, total int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build-log:' || $1::text, 0))`, id); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
SELECT seq, total_bytes FROM build_gateway_logs WHERE build_id = $1 ORDER BY seq DESC LIMIT 1`, id).Scan(&last, &total)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var rows [][]any
		for _, l := range lines {
			if !l.Fit(&total) {
				break
			}
			last++
			rows = append(rows, []any{id, last, l.Stream, l.Text, l.At, total})
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"build_gateway_logs"},
			[]string{"build_id", "seq", "stream", "text", "at", "total_bytes"}, pgx.CopyFromRows(rows))
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("build: append log: %w", err)
	}
	return uint64(last), nil
}

// Logs implements Store. The numbers have no gaps, and total_bytes is a running sum.
func (s *Postgres) Logs(ctx context.Context, id string, after uint64) ([]builds.LogLine, error) {
	rows, err := s.pool.Query(ctx, `
SELECT seq, stream, text, at FROM build_gateway_logs
 WHERE build_id = $1 AND seq > $2 AND (seq = $2 + 1 OR total_bytes <= $4 + COALESCE(
       (SELECT total_bytes FROM build_gateway_logs WHERE build_id = $1 AND seq = $2), 0))
 ORDER BY seq LIMIT $3`, id, int64(after), builds.LogPage, int64(builds.LogPageBytes))
	return logLines(rows, err)
}

// LogTail implements Store.
func (s *Postgres) LogTail(ctx context.Context, id string, n int) ([]builds.LogLine, error) {
	rows, err := s.pool.Query(ctx, `
WITH last AS (SELECT seq, stream, text, at, total_bytes FROM build_gateway_logs WHERE build_id = $1 ORDER BY seq DESC LIMIT $2)
SELECT seq, stream, text, at FROM last
 WHERE (SELECT max(total_bytes) FROM last) - total_bytes < $3
 ORDER BY seq`, id, n, int64(builds.LogTailBytes))
	return logLines(rows, err)
}

func logLines(rows pgx.Rows, err error) ([]builds.LogLine, error) {
	if err != nil {
		return nil, fmt.Errorf("build: read log: %w", err)
	}
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (l builds.LogLine, err error) {
		var seq int64
		err = row.Scan(&seq, &l.Stream, &l.Text, &l.At)
		l.Seq = uint64(seq)
		return l, err
	})
	if err != nil {
		return nil, fmt.Errorf("build: read log: %w", err)
	}
	return lines, nil
}

// DeleteLogs implements Store.
func (s *Postgres) DeleteLogs(ctx context.Context, id string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM build_gateway_logs WHERE build_id = $1`, id); err != nil {
		return fmt.Errorf("build: delete log: %w", err)
	}
	return nil
}

// Reserve implements Store.
func (s *Postgres) Reserve(ctx context.Context, f builds.StoredFile, may func(builds.Usage) error) error {
	var refused error
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build-files', 0))`); err != nil {
			return err
		}
		with, err := usage(ctx, tx, f.WorkspaceID, f)
		if err != nil {
			return err
		}
		with.Add(f)
		if refused = may(with); refused != nil {
			return refused
		}
		_, err = tx.Exec(ctx, `
INSERT INTO build_gateway_files (key, build_id, place, workspace_id, bytes, touched_at) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (key) DO UPDATE SET bytes = EXCLUDED.bytes, touched_at = EXCLUDED.touched_at`,
			f.Key, f.BuildID, f.Place, f.WorkspaceID, f.Bytes, s.now())
		return err
	})
	if refused != nil {
		return refused
	}
	if err != nil {
		return fmt.Errorf("build: reserve room: %w", err)
	}
	return nil
}

// noFile is none in particular, for usage.
var noFile builds.StoredFile

// usage counts the files for iPhones as well, in what all have together.
func usage(ctx context.Context, q queryRower, workspaceID string, except builds.StoredFile) (u builds.Usage, err error) {
	err = q.QueryRow(ctx, `
SELECT COALESCE(sum(bytes) FILTER (WHERE workspace_id = $1), 0)::bigint,
       (COALESCE(sum(bytes), 0) + (SELECT COALESCE(sum(bytes), 0) FROM build_gateway_install_files))::bigint,
       COALESCE(sum(bytes) FILTER (WHERE workspace_id = $1 AND starts_with(place, $4)), 0)::bigint,
       COALESCE(sum(bytes) FILTER (WHERE starts_with(place, $4)), 0)::bigint
  FROM (SELECT workspace_id, place, max(bytes) AS bytes FROM build_gateway_files
         WHERE NOT (build_id = $2 AND place = $3) GROUP BY workspace_id, build_id, place) AS each_file`,
		workspaceID, except.BuildID, except.Place, builds.PlaceDevice).Scan(&u.Customer, &u.All, &u.CustomerApps, &u.AllApps)
	return u, err
}

// Touch implements Store.
func (s *Postgres) Touch(ctx context.Context, key string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE build_gateway_files SET touched_at = $2 WHERE key = $1`, key, s.now()); err != nil {
		return fmt.Errorf("build: touch a file: %w", err)
	}
	return nil
}

// Usage implements Store.
func (s *Postgres) Usage(ctx context.Context, workspaceID string) (builds.Usage, error) {
	u, err := usage(ctx, s.pool, workspaceID, builds.StoredFile{})
	if err != nil {
		return u, fmt.Errorf("build: stored files: %w", err)
	}
	return u, nil
}

// Release implements Store.
func (s *Postgres) Release(ctx context.Context, prefix string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM build_gateway_files WHERE starts_with(key, $1)`, prefix); err != nil {
		return fmt.Errorf("build: release room: %w", err)
	}
	return nil
}

// Unclaimed implements Store.
func (s *Postgres) Unclaimed(ctx context.Context, before time.Time, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT f.key FROM build_gateway_files f LEFT JOIN build_gateway_builds b ON b.id = f.build_id
 WHERE f.touched_at < $1 AND b.job->>'source_key' IS DISTINCT FROM f.key
   AND NOT COALESCE(b.job->'artifacts' @> jsonb_build_array(jsonb_build_object('key', f.key)), FALSE)
   AND NOT COALESCE(b.job->'artifacts_on_failure' @> jsonb_build_array(jsonb_build_object('key', f.key)), FALSE)
 ORDER BY f.touched_at LIMIT $2`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("build: unclaimed files: %w", err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("build: unclaimed files: %w", err)
	}
	return keys, nil
}

// scanRow is the minimal surface shared by pgx.Row and pgx.Rows.
type scanRow interface {
	Scan(dest ...any) error
}

// scanBuild decodes the two JSONB columns into a *builds.Build,
// translating pgx's no-rows sentinel into the store's ErrNotFound so the HTTP
// layer keeps mapping it to 404.
func scanBuild(row scanRow) (*builds.Build, error) {
	var record, job, hold []byte
	if err := row.Scan(&record, &job, &hold); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("build: scan: %w", err)
	}
	var p persistedBuild
	if err := json.Unmarshal(record, &p); err != nil {
		return nil, fmt.Errorf("build: unmarshal: %w", err)
	}
	b := p.toBuild()
	j := persistedJob{Source: builds.SourceGit} // written before ADR 0003
	if job != nil {
		if err := json.Unmarshal(job, &j); err != nil {
			return nil, fmt.Errorf("build: unmarshal job: %w", err)
		}
	}
	b.Job = j.toJob()
	if hold != nil {
		h, err := holdOf(hold)
		if err != nil {
			return nil, err
		}
		b.Hold = h
	}
	return b, nil
}

func holdOf(credit []byte) (*builds.Hold, error) {
	var h persistedHold
	if err := json.Unmarshal(credit, &h); err != nil {
		return nil, fmt.Errorf("build: unmarshal credit: %w", err)
	}
	v := builds.Hold(h)
	return &v, nil
}
