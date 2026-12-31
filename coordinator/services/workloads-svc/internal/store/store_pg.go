package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgStore is the Postgres-backed Store. Unlike memStore (process-local, lost on
// restart AND not shared across replicas), pgStore persists workloads +
// assignments in the shared CNPG `workloads` database so ANY replica can
// resolve GetWorkload / GetAssignment.
//
// This is the #771 fix: the poll-dispatch path (#705) is split-brain across
// replicas with the in-memory store — a build's terminal-status POST can land
// on a different replica than the one that created the assignment, 404ing the
// GetAssignment lookup and skipping the build-gateway ForwardStatus (→ build
// stuck "running", no metering / $GRID settle). With a shared Postgres store
// the terminal POST resolves the assignment on any replica and the build
// settles.
//
// Workload-event SUBSCRIPTIONS (SSE live tail) stay process-local: they are a
// best-effort within-replica convenience, not part of the assignment→settle
// durability contract. A subscriber only sees events appended by the replica
// it is connected to — same behaviour the dispatch-stream path already has.
type pgStore struct {
	pool     *pgxpool.Pool
	watchers watchers

	subsMu sync.Mutex
	subs   map[string][]chan Event
}

// NewPostgres builds a Postgres-backed Store over the given pool.
func NewPostgres(pool *pgxpool.Pool) Store {
	return &pgStore{
		pool: pool,
		subs: make(map[string][]chan Event),
	}
}

// --- workloads ---------------------------------------------------------------

func (p *pgStore) CreateWorkload(ctx context.Context, w *Workload) error {
	if w.ID == "" {
		w.ID = uuid.NewString()
	}
	if w.SubmittedAt.IsZero() {
		w.SubmittedAt = time.Now().UTC()
	}
	if w.Status == "" {
		w.Status = StatusQueued
	}
	if w.Priority == "" {
		w.Priority = "normal"
	}

	labels, err := marshalJSON(w.Labels)
	if err != nil {
		return fmt.Errorf("marshal labels: %w", err)
	}
	bw, err := marshalSpec(w.Bandwidth)
	if err != nil {
		return fmt.Errorf("marshal bandwidth spec: %w", err)
	}
	dk, err := marshalSpec(w.Docker)
	if err != nil {
		return fmt.Errorf("marshal docker spec: %w", err)
	}
	gp, err := marshalSpec(w.GPU)
	if err != nil {
		return fmt.Errorf("marshal gpu spec: %w", err)
	}
	ios, err := marshalSpec(w.IOSBuild)
	if err != nil {
		return fmt.Errorf("marshal ios_build spec: %w", err)
	}
	android, err := marshalSpec(w.AndroidBuild)
	if err != nil {
		return fmt.Errorf("marshal android_build spec: %w", err)
	}
	program, err := marshalSpec(w.Program)
	if err != nil {
		return fmt.Errorf("marshal program spec: %w", err)
	}
	res, err := marshalSpec(w.Result)
	if err != nil {
		return fmt.Errorf("marshal result: %w", err)
	}

	const q = `
		INSERT INTO workloads (
			id, workspace_id, submitted_by_user_id, type, priority, status,
			submitted_at, started_at, finished_at, labels,
			bandwidth_spec, docker_spec, gpu_spec, ios_build_spec, android_build_spec, program_spec, result
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13, $14, $15, $16, $17
		)
		ON CONFLICT (id) DO NOTHING
	`
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, q,
			w.ID, w.WorkspaceID, w.SubmittedByUserID, w.Type, w.Priority, string(w.Status),
			w.SubmittedAt, nullTime(w.StartedAt), nullTime(w.FinishedAt), labels,
			bw, dk, gp, ios, android, program, res,
		); err != nil {
			return fmt.Errorf("insert workload: %w", err)
		}
		return notify(ctx, tx, concerned(w, nil))
	})
}

const workloadCols = `
	id, workspace_id, submitted_by_user_id, type, priority, status,
	submitted_at, started_at, finished_at, labels,
	bandwidth_spec, docker_spec, gpu_spec, ios_build_spec, android_build_spec, program_spec, result, given_back, not_begun, given_back_at`

// builds are the types of Workload.IsBuild, noPrograms those without customers' programs, and machineImage
// is Workload.BuildImage.
const (
	builds       = `('ios_build', 'android_build', 'program')`
	noPrograms   = `('ios_build', 'android_build')`
	onlyPrograms = `('program')`
	machineImage = `COALESCE(ios_build_spec->>'TartImage', android_build_spec->>'Image', program_spec->>'Image', '')`
)

// typesOf are the types of what a question is about.
var typesOf = map[Part]string{PartAll: builds, PartBuilds: noPrograms, PartPrograms: onlyPrograms}

func (p *pgStore) GetWorkload(ctx context.Context, id string) (*Workload, error) {
	wid, err := uuid.Parse(id)
	if err != nil {
		// Non-UUID id can never be in the table → mirror memStore's
		// not-found rather than surfacing a SQL error.
		return nil, ErrNotFound
	}
	row := p.pool.QueryRow(ctx, `SELECT `+workloadCols+` FROM workloads WHERE id = $1`, wid)
	return scanWorkload(row)
}

func (p *pgStore) ListWorkloads(ctx context.Context, opts ListOptions) ([]*Workload, string, error) {
	// Build a parameterised filter mirroring memStore's predicates.
	args := []any{}
	where := "WHERE 1=1"
	add := func(clause string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(" AND %s $%d", clause, len(args))
	}
	if opts.WorkspaceID != "" {
		add("workspace_id =", opts.WorkspaceID)
	}
	if opts.Type != "" {
		add("type =", opts.Type)
	}
	if opts.Status != "" {
		add("status =", string(opts.Status))
	}
	if !opts.From.IsZero() {
		add("submitted_at >=", opts.From)
	}
	if !opts.To.IsZero() {
		add("submitted_at <", opts.To)
	}

	size := opts.PageSize
	if size <= 0 || size > 200 {
		size = 50
	}
	// Keyset pagination on id (memStore sorts by submitted_at but pages by
	// id > PageToken; we page by id for a stable cursor and fetch size+1 to
	// compute the next token).
	if opts.PageToken != "" {
		add("id >", opts.PageToken)
	}
	args = append(args, size+1)
	q := `SELECT ` + workloadCols + ` FROM workloads ` + where +
		fmt.Sprintf(" ORDER BY id ASC LIMIT $%d", len(args))

	rows, err := p.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, "", fmt.Errorf("query workloads: %w", err)
	}
	defer rows.Close()

	out := []*Workload{}
	for rows.Next() {
		w, err := scanWorkload(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	next := ""
	if len(out) > size {
		next = out[size-1].ID
		out = out[:size]
	}
	return out, next, nil
}

func (p *pgStore) UpdateWorkloadStatus(ctx context.Context, id string, s Status, note string) error {
	wid, err := uuid.Parse(id)
	if err != nil {
		return ErrNotFound
	}
	// COALESCE the timestamp columns so we only stamp started_at/finished_at
	// on the FIRST transition into running/terminal — same as memStore's
	// IsZero() guards.
	var startedAt, finishedAt any
	switch s {
	case StatusRunning:
		startedAt = time.Now().UTC()
	case StatusSucceeded, StatusFailed, StatusTimedOut, StatusCancelled, StatusRejected:
		finishedAt = time.Now().UTC()
	}
	const q = `
		UPDATE workloads
		SET status = $1,
		    started_at  = COALESCE(started_at,  $2::timestamptz),
		    finished_at = COALESCE(finished_at, $3::timestamptz)
		WHERE id = $4
	`
	tag, err := p.pool.Exec(ctx, q, string(s), startedAt, finishedAt, wid)
	if err != nil {
		return fmt.Errorf("update workload status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return p.AppendEvent(ctx, Event{WorkloadID: id, NewStatus: string(s), Note: note})
}

func (p *pgStore) SetWorkloadResult(ctx context.Context, id string, r *Result) error {
	wid, err := uuid.Parse(id)
	if err != nil {
		return ErrNotFound
	}
	if r != nil && r.CompletedAt.IsZero() {
		r.CompletedAt = time.Now().UTC()
	}
	blob, err := marshalSpec(r)
	if err != nil {
		return fmt.Errorf("marshal result: %w", err)
	}
	tag, err := p.pool.Exec(ctx, `UPDATE workloads SET result = $1 WHERE id = $2`, blob, wid)
	if err != nil {
		return fmt.Errorf("set workload result: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *pgStore) CancelWorkload(ctx context.Context, id, reason string) error {
	return cancelWorkload(ctx, p, id, reason)
}

// --- assignments -------------------------------------------------------------

func (p *pgStore) CreateAssignment(ctx context.Context, a *Assignment) error {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.LatestStatus == "" {
		a.LatestStatus = StatusDispatched
	}
	const q = `
		INSERT INTO workload_assignments (
			id, workload_id, provider_id, created_at, deadline,
			accepted, latest_status, rejection_reason
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (id) DO NOTHING
	`
	_, err := p.pool.Exec(ctx, q,
		a.ID, a.WorkloadID, a.ProviderID, a.CreatedAt, nullTime(a.Deadline),
		a.Accepted, string(a.LatestStatus), a.RejectionReason,
	)
	if err != nil {
		return fmt.Errorf("insert assignment: %w", err)
	}
	return nil
}

const assignmentCols = `
	id, workload_id, provider_id, created_at, deadline,
	accepted, latest_status, rejection_reason, delivered_at, last_seen_at, image, stage`

func (p *pgStore) GetAssignment(ctx context.Context, id string) (*Assignment, error) {
	aid, err := uuid.Parse(id)
	if err != nil {
		return nil, ErrNotFound
	}
	row := p.pool.QueryRow(ctx, `SELECT `+assignmentCols+` FROM workload_assignments WHERE id = $1`, aid)
	return scanAssignment(row)
}

func (p *pgStore) UpdateAssignment(ctx context.Context, a *Assignment) error {
	aid, err := uuid.Parse(a.ID)
	if err != nil {
		return ErrNotFound
	}
	const q = `
		UPDATE workload_assignments
		SET workload_id = $2, provider_id = $3, deadline = $4,
		    accepted = $5, latest_status = $6, rejection_reason = $7
		WHERE id = $1
	`
	tag, err := p.pool.Exec(ctx, q,
		aid, a.WorkloadID, a.ProviderID, nullTime(a.Deadline),
		a.Accepted, string(a.LatestStatus), a.RejectionReason,
	)
	if err != nil {
		return fmt.Errorf("update assignment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *pgStore) AssignmentsForWorkload(ctx context.Context, workloadID string) ([]*Assignment, error) {
	wid, err := uuid.Parse(workloadID)
	if err != nil {
		return []*Assignment{}, nil
	}
	rows, err := p.pool.Query(ctx,
		`SELECT `+assignmentCols+` FROM workload_assignments WHERE workload_id = $1 ORDER BY created_at ASC`, wid)
	if err != nil {
		return nil, fmt.Errorf("query assignments: %w", err)
	}
	defer rows.Close()
	return scanAssignments(rows)
}

func (p *pgStore) DeliverAssignments(ctx context.Context, providerID string, part Part, runs []string) ([]*Assignment, error) {
	// One UPDATE both stamps and returns the rows, so an attempt is either
	// delivered here or released by the sweep (UpdateAttempt), never both: the
	// loser waits on the row lock and then no longer matches. Mirrors memStore.
	rows, err := p.pool.Query(ctx, `
		UPDATE workload_assignments
		   SET last_seen_at = CASE WHEN $3::text[] IS NULL OR latest_status = 'dispatched' OR id::text = ANY ($3) THEN $2 ELSE last_seen_at END,
		       delivered_at = COALESCE(delivered_at, $2)
		 WHERE provider_id = $1
		   AND latest_status IN ('dispatched', 'running')
		   AND workload_id IN (
		       SELECT id FROM workloads
		        WHERE type IN `+typesOf[part]+` AND status IN ('dispatched', 'running'))
		RETURNING `+assignmentCols,
		providerID, time.Now().UTC(), runs)
	if err != nil {
		return nil, fmt.Errorf("deliver assignments: %w", err)
	}
	defer rows.Close()
	out, err := scanAssignments(rows)
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (p *pgStore) LastBuildAttempts(ctx context.Context, providerID string, n int) ([]BuildAttempt, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT `+assignmentCols+`,
		       (SELECT `+machineImage+` FROM workloads w WHERE w.id = workload_id),
		       (SELECT started_at IS NOT NULL FROM workloads w WHERE w.id = workload_id)
		  FROM workload_assignments
		 WHERE provider_id = $1 AND workload_id IN (SELECT id FROM workloads WHERE type IN `+noPrograms+`)
		 ORDER BY created_at DESC LIMIT $2`, providerID, n)
	if err != nil {
		return nil, fmt.Errorf("query last assignments: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (BuildAttempt, error) {
		var b BuildAttempt
		var named string
		var err error
		if b.Assignment, err = scanAssignment(withMore{row, []any{&named, &b.Started}}); err != nil {
			return b, err
		}
		b.Image = cmp.Or(b.Image, named)
		return b, nil
	})
}

// withMore scans more columns than it is asked for.
type withMore struct {
	row  scannable
	more []any
}

func (r withMore) Scan(dest ...any) error { return r.row.Scan(append(dest, r.more...)...) }

func (p *pgStore) ClaimBuild(ctx context.Context, a *Assignment, max int) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// Two polls of one Mac may land on two replicas. This lock makes the second
		// one count the build that the first one takes.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build_macs ' || $1, 0))`, a.ProviderID); err != nil {
			return fmt.Errorf("lock the Mac: %w", err)
		}
		// The lock on the build keeps other Macs, the sweep and a cancellation out.
		var queued bool
		if err := tx.QueryRow(ctx,
			`SELECT status = 'queued' FROM workloads WHERE id = $1 AND type IN `+builds+` FOR UPDATE`,
			a.WorkloadID).Scan(&queued); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("lock the build: %w", err)
		}
		if !queued {
			return ErrInvalidState
		}
		// Another attempt is no obstacle only if it was taken back. The new one has to
		// be the newest, also if a replica whose clock is ahead made the last one.
		var live int
		var free bool
		var last *time.Time
		if err := tx.QueryRow(ctx, `
			SELECT (SELECT COUNT(*) FROM workload_assignments a JOIN workloads w ON w.id = a.workload_id
			         WHERE a.provider_id = $1 AND a.latest_status IN ('dispatched', 'running')
			           AND w.type IN `+noPrograms+` AND w.status IN ('dispatched', 'running')),
			       COALESCE(BOOL_AND(latest_status = 'rejected' AND delivered_at IS NULL), TRUE),
			       MAX(created_at)
			  FROM workload_assignments WHERE workload_id = $2`,
			a.ProviderID, a.WorkloadID).Scan(&live, &free, &last); err != nil {
			return fmt.Errorf("read attempts: %w", err)
		}
		if live >= max || !free {
			return ErrInvalidState
		}
		if last != nil && !a.CreatedAt.After(*last) {
			a.CreatedAt = last.Add(time.Millisecond)
		}
		if _, err := tx.Exec(ctx, `UPDATE workloads SET status = $2 WHERE id = $1`, a.WorkloadID, string(a.LatestStatus)); err != nil {
			return fmt.Errorf("update workload: %w", err)
		}
		return writeAttempt(ctx, tx, a)
	})
}

// The columns of a computer that each of its two questions sets.
const (
	setBuilds = `native = EXCLUDED.native, max_builds = EXCLUDED.max_builds,
		    cannot_build = EXCLUDED.cannot_build, cannot_fetch = EXCLUDED.cannot_fetch, images = EXCLUDED.images,
		    cannot_start = EXCLUDED.cannot_start, last_poll_at = EXCLUDED.last_poll_at, platforms = EXCLUDED.platforms,
		    memory_mib = EXCLUDED.memory_mib, off_done = GREATEST(build_macs.off_done, EXCLUDED.off_done), renews = EXCLUDED.renews`
	setPrograms = `processor = EXCLUDED.processor, program_cpus = EXCLUDED.program_cpus, program_memory_mib = EXCLUDED.program_memory_mib,
		    program_card_memory_mib = EXCLUDED.program_card_memory_mib, program_disk_mib = EXCLUDED.program_disk_mib,
		    program_internet = EXCLUDED.program_internet, country = CASE WHEN $26 THEN build_macs.country ELSE EXCLUDED.country END, address = EXCLUDED.address,
		    program_ai = EXCLUDED.program_ai, program_poll_at = EXCLUDED.program_poll_at, program_guard = EXCLUDED.program_guard,
		    program_only_ends = EXCLUDED.program_only_ends`
)

// saysNoMemory is the memory_mib of a Mac that did not say it.
const saysNoMemory = -1

func (p *pgStore) KindsOfBuilds(ctx context.Context, since time.Time) ([]*Workload, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT DISTINCT type, `+machineImage+`, COALESCE(labels->>'`+LabelAnyOf+`', '')
		  FROM workloads WHERE type IN `+noPrograms+` AND submitted_at >= $1`, since)
	if err != nil {
		return nil, fmt.Errorf("query kinds of builds: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Workload, error) {
		var typ, image, anyOf string
		err := row.Scan(&typ, &image, &anyOf)
		return kindOf(typ, image, anyOf), err
	})
}

func (p *pgStore) SaveMac(ctx context.Context, m *Mac) error {
	if !m.SetUpAt.IsZero() {
		if _, err := p.pool.Exec(ctx, `
			UPDATE build_macs
			   SET last_poll_at = CASE WHEN last_poll_at >= $2 THEN last_poll_at END,
			       program_poll_at = CASE WHEN program_poll_at >= $2 THEN program_poll_at END
			 WHERE provider_id = $1 AND (last_poll_at < $2 OR program_poll_at < $2)`, m.ProviderID, m.SetUpAt); err != nil {
			return fmt.Errorf("forget what the program from before has said: %w", err)
		}
	}
	mib := m.MemoryMiB
	if !m.SaysMemory {
		mib = saysNoMemory
	}
	// A new row has nothing of the part that did not ask, and an old one keeps what it has of it.
	platforms, builds, programs, sets := m.Platforms, &m.LastPollAt, &m.LastPollAt, setBuilds+`, `+setPrograms
	switch m.Part() {
	case PartPrograms:
		platforms, builds, sets = []string{}, nil, setPrograms
	case PartBuilds:
		programs, sets = nil, setBuilds
	case PartAll:
	}
	err := p.pool.QueryRow(ctx, `
		INSERT INTO build_macs (provider_id, protocol, native, max_builds, cannot_build, cannot_fetch, images, cannot_start, last_poll_at, trusted, owner_user_id, platforms, memory_mib, off_done, renews,
		                        processor, program_cpus, program_memory_mib, program_card_memory_mib, program_disk_mib, program_internet, country, address, program_ai, program_poll_at, program_guard, program_only_ends, back_at)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7::text[], '{}'), COALESCE($8::text[], '{}'), $9, $10, $11, COALESCE($12::text[], '{ios}'), $13, $14, $15,
		        $16, $17, $18, $19, $20, $21, $22, $23, COALESCE($24::text[], '{}'), $25, $27, $28, $29)
		ON CONFLICT (provider_id) DO UPDATE
		SET protocol = EXCLUDED.protocol,
		    back_at = EXCLUDED.back_at,
		    trusted = CASE WHEN $26 THEN build_macs.trusted ELSE EXCLUDED.trusted END,
		    owner_user_id = CASE WHEN $26 THEN build_macs.owner_user_id ELSE EXCLUDED.owner_user_id END, `+sets+`
		RETURNING macos, off_order, off_platforms, off_done`,
		m.ProviderID, m.Protocol, m.Native, m.MaxBuilds, m.CannotBuild, m.CannotFetch, m.Images, m.CannotStart, builds,
		m.Trusted, m.OwnerUserID, platforms, mib, m.OffDone, m.Renews,
		m.Program.Processor, m.Program.CPUs, m.Program.MemoryMiB, m.Program.CardMemoryMiB, m.Program.DiskMiB, m.Program.Internet,
		m.Country, m.Address, m.Program.AI, programs, m.TrustUnknown, m.Program.Guard, m.Program.OnlyEnds, nullTime(m.BackAt)).Scan(&m.MacOS, &m.OffOrder, &m.OffPlatforms, &m.OffDone)
	if err != nil {
		return fmt.Errorf("save Mac: %w", err)
	}
	return p.saveHour(ctx, m)
}

func (p *pgStore) SetMacOS(ctx context.Context, providerID string, version uint32) error {
	if _, err := p.pool.Exec(ctx, `
		INSERT INTO build_macs (provider_id, macos) VALUES ($1, $2)
		ON CONFLICT (provider_id) DO UPDATE SET macos = EXCLUDED.macos`, providerID, version); err != nil {
		return fmt.Errorf("save macOS version: %w", err)
	}
	return nil
}

func (p *pgStore) Macs(ctx context.Context, since time.Time) ([]Mac, error) {
	rows, err := p.pool.Query(ctx, selectMacs+` WHERE last_poll_at >= $1 OR program_poll_at >= $1`, since)
	if err != nil {
		return nil, fmt.Errorf("query Macs: %w", err)
	}
	macs, err := pgx.CollectRows(rows, scanMac)
	for i := range macs {
		macs[i], _ = macs[i].asked(since)
	}
	return macs, err
}

func (p *pgStore) Mac(ctx context.Context, providerID string) (Mac, error) {
	rows, err := p.pool.Query(ctx, selectMacs+` WHERE provider_id = $1 AND (last_poll_at IS NOT NULL OR program_poll_at IS NOT NULL)`, providerID)
	if err != nil {
		return Mac{}, fmt.Errorf("query a Mac: %w", err)
	}
	m, err := pgx.CollectExactlyOneRow(rows, scanMac)
	if errors.Is(err, pgx.ErrNoRows) {
		return Mac{}, ErrNotFound
	}
	m, _ = m.asked(time.Time{})
	return m, err
}

const selectMacs = `
		SELECT provider_id, protocol, native, max_builds, cannot_build, cannot_fetch, images, cannot_start, last_poll_at, trusted, owner_user_id, macos, platforms, memory_mib,
		       off_order, off_platforms, off_done, renews,
		       processor, program_cpus, program_memory_mib, program_card_memory_mib, program_disk_mib, program_internet, country, address,
		       program_ai, program_poll_at, program_guard, program_only_ends, back_at
		  FROM build_macs`

func scanMac(row pgx.CollectableRow) (Mac, error) {
	var m Mac
	var builds, programs, back *time.Time
	err := row.Scan(&m.ProviderID, &m.Protocol, &m.Native, &m.MaxBuilds, &m.CannotBuild, &m.CannotFetch, &m.Images,
		&m.CannotStart, &builds, &m.Trusted, &m.OwnerUserID, &m.MacOS, &m.Platforms, &m.MemoryMiB,
		&m.OffOrder, &m.OffPlatforms, &m.OffDone, &m.Renews,
		&m.Program.Processor, &m.Program.CPUs, &m.Program.MemoryMiB, &m.Program.CardMemoryMiB, &m.Program.DiskMiB, &m.Program.Internet,
		&m.Country, &m.Address, &m.Program.AI, &programs, &m.Program.Guard, &m.Program.OnlyEnds, &back)
	if builds != nil {
		m.LastPollAt = *builds
	}
	if programs != nil {
		m.ProgramPollAt = *programs
	}
	if back != nil {
		m.BackAt = *back
	}
	m.SaysMemory, m.MemoryMiB = m.MemoryMiB != saysNoMemory, max(m.MemoryMiB, 0)
	return m, err
}

func (p *pgStore) SwitchOff(ctx context.Context, providerID, ownerUserID string, platforms []string) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectMacs+` WHERE provider_id = $1 AND owner_user_id = $2 AND (last_poll_at IS NOT NULL OR program_poll_at IS NOT NULL) FOR UPDATE`,
			providerID, ownerUserID)
		if err != nil {
			return fmt.Errorf("query a Mac: %w", err)
		}
		m, err := pgx.CollectExactlyOneRow(rows, scanMac)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case !m.Hears():
			return ErrInvalidState
		}
		m.switchOff(platforms)
		if _, err = tx.Exec(ctx, `UPDATE build_macs SET off_order = $2, off_platforms = $3 WHERE provider_id = $1`,
			providerID, m.OffOrder, m.OffPlatforms); err != nil {
			return err
		}
		return notify(ctx, tx, []string{providerID})
	})
}

func (p *pgStore) UpdateAttempt(ctx context.Context, workloadID, attemptID string,
	fn func(w *Workload, a *Assignment) (*Assignment, error)) error {
	wid, err := uuid.Parse(workloadID)
	if err != nil {
		return ErrNotFound
	}
	sel := `SELECT ` + assignmentCols + ` FROM workload_assignments WHERE workload_id = $1`
	args := []any{wid}
	if attemptID != "" {
		aid, err := uuid.Parse(attemptID)
		if err != nil {
			return ErrNotFound
		}
		sel += ` AND id = $2`
		args = append(args, aid)
	}
	sel += ` ORDER BY created_at DESC, id DESC LIMIT 1 FOR UPDATE`

	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// The workload row is always locked first; it serialises every change
		// to the build across replicas.
		w, err := scanWorkload(tx.QueryRow(ctx, `SELECT `+workloadCols+` FROM workloads WHERE id = $1 FOR UPDATE`, wid))
		if err != nil {
			return err
		}
		a, err := scanAssignment(tx.QueryRow(ctx, sel, args...))
		if errors.Is(err, ErrNotFound) && attemptID == "" {
			a, err = nil, nil
		}
		if err != nil {
			return err
		}
		next, err := fn(w, a)
		if err != nil {
			return err
		}
		w.forget(next)
		res, err := marshalSpec(w.Result)
		if err != nil {
			return fmt.Errorf("marshal result: %w", err)
		}
		program, err := marshalSpec(w.Program)
		if err != nil {
			return fmt.Errorf("marshal the program: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE workloads SET status = $2, started_at = $3, finished_at = $4, result = $5, given_back = $6, not_begun = $7, given_back_at = $8,
			        program_spec = $9 WHERE id = $1`,
			wid, string(w.Status), nullTime(w.StartedAt), nullTime(w.FinishedAt), res, w.GivenBack, w.NotBegun, nullTime(w.GivenBackAt), program); err != nil {
			return fmt.Errorf("update workload: %w", err)
		}
		if next != nil {
			if err := writeAttempt(ctx, tx, next); err != nil {
				return err
			}
		}
		return notify(ctx, tx, concerned(w, next))
	})
}

func writeAttempt(ctx context.Context, tx pgx.Tx, a *Assignment) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO workload_assignments (`+assignmentCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (id) DO UPDATE
		SET accepted = EXCLUDED.accepted, latest_status = EXCLUDED.latest_status,
		    rejection_reason = EXCLUDED.rejection_reason, image = EXCLUDED.image,
		    delivered_at = EXCLUDED.delivered_at, last_seen_at = EXCLUDED.last_seen_at, stage = EXCLUDED.stage`,
		a.ID, a.WorkloadID, a.ProviderID, a.CreatedAt, nullTime(a.Deadline),
		a.Accepted, string(a.LatestStatus), a.RejectionReason,
		nullTime(a.DeliveredAt), nullTime(a.LastSeenAt), a.Image, a.Stage); err != nil {
		return fmt.Errorf("write assignment: %w", err)
	}
	return nil
}

func (p *pgStore) ListLiveBuilds(ctx context.Context) ([]*Workload, error) {
	// The predicate matches the partial index idx_workloads_live_orders.
	rows, err := p.pool.Query(ctx, `SELECT `+workloadCols+` FROM workloads
		 WHERE type IN `+builds+` AND status IN ('queued', 'dispatched', 'running')
		 ORDER BY submitted_at, id`)
	if err != nil {
		return nil, fmt.Errorf("query live builds: %w", err)
	}
	defer rows.Close()
	out := []*Workload{}
	for rows.Next() {
		w, err := scanWorkload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// --- events ------------------------------------------------------------------

func (p *pgStore) AppendEvent(ctx context.Context, e Event) error {
	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now().UTC()
	}
	// Events are advisory timeline rows; the SSE tail reads from the
	// in-process subscriber fanout (per-replica, best-effort — see the type
	// doc). We do not persist them: the durable record the settle path needs
	// is the workload status + result + assignment, all already persisted
	// above. Keeping the fanout matches memStore's observable behaviour for a
	// subscriber attached to THIS replica.
	p.subsMu.Lock()
	subs := append([]chan Event(nil), p.subs[e.WorkloadID]...)
	p.subsMu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- e:
		default:
		}
	}
	return nil
}

func (p *pgStore) SubscribeWorkloadEvents(workloadID string) (<-chan Event, func()) {
	ch := make(chan Event, 32)
	p.subsMu.Lock()
	p.subs[workloadID] = append(p.subs[workloadID], ch)
	p.subsMu.Unlock()
	cancel := func() {
		p.subsMu.Lock()
		defer p.subsMu.Unlock()
		remaining := p.subs[workloadID][:0]
		for _, c := range p.subs[workloadID] {
			if c != ch {
				remaining = append(remaining, c)
			}
		}
		p.subs[workloadID] = remaining
		close(ch)
	}
	return ch, cancel
}

// --- scan helpers ------------------------------------------------------------

type scannable interface {
	Scan(dest ...any) error
}

func scanWorkload(row scannable) (*Workload, error) {
	w := &Workload{}
	var (
		startedAt, finishedAt, back *time.Time
		labels                      []byte
		bwBlob, dkBlob, gpBlob      []byte
		iosBlob, androidBlob, prog  []byte
		resBlob                     []byte
		statusStr                   string
	)
	err := row.Scan(
		&w.ID, &w.WorkspaceID, &w.SubmittedByUserID, &w.Type, &w.Priority, &statusStr,
		&w.SubmittedAt, &startedAt, &finishedAt, &labels,
		&bwBlob, &dkBlob, &gpBlob, &iosBlob, &androidBlob, &prog, &resBlob, &w.GivenBack, &w.NotBegun, &back,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan workload: %w", err)
	}
	w.Status = Status(statusStr)
	if startedAt != nil {
		w.StartedAt = *startedAt
	}
	if finishedAt != nil {
		w.FinishedAt = *finishedAt
	}
	if back != nil {
		w.GivenBackAt = *back
	}
	if err := unmarshalJSON(labels, &w.Labels); err != nil {
		return nil, fmt.Errorf("unmarshal labels: %w", err)
	}
	if err := unmarshalInto(bwBlob, &w.Bandwidth); err != nil {
		return nil, fmt.Errorf("unmarshal bandwidth spec: %w", err)
	}
	if err := unmarshalInto(dkBlob, &w.Docker); err != nil {
		return nil, fmt.Errorf("unmarshal docker spec: %w", err)
	}
	if err := unmarshalInto(gpBlob, &w.GPU); err != nil {
		return nil, fmt.Errorf("unmarshal gpu spec: %w", err)
	}
	if err := unmarshalInto(iosBlob, &w.IOSBuild); err != nil {
		return nil, fmt.Errorf("unmarshal ios_build spec: %w", err)
	}
	if err := unmarshalInto(androidBlob, &w.AndroidBuild); err != nil {
		return nil, fmt.Errorf("unmarshal android_build spec: %w", err)
	}
	if err := unmarshalInto(prog, &w.Program); err != nil {
		return nil, fmt.Errorf("unmarshal program spec: %w", err)
	}
	if err := unmarshalInto(resBlob, &w.Result); err != nil {
		return nil, fmt.Errorf("unmarshal result: %w", err)
	}
	return w, nil
}

func scanAssignment(row scannable) (*Assignment, error) {
	a := &Assignment{}
	var (
		deadline, delivered, lastSeen *time.Time
		statusStr                     string
	)
	err := row.Scan(
		&a.ID, &a.WorkloadID, &a.ProviderID, &a.CreatedAt, &deadline,
		&a.Accepted, &statusStr, &a.RejectionReason, &delivered, &lastSeen, &a.Image, &a.Stage,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan assignment: %w", err)
	}
	a.LatestStatus = Status(statusStr)
	if deadline != nil {
		a.Deadline = *deadline
	}
	if delivered != nil {
		a.DeliveredAt = *delivered
	}
	if lastSeen != nil {
		a.LastSeenAt = *lastSeen
	}
	return a, nil
}

// rowsScanner is the subset of pgx.Rows the multi-row scanners use.
type rowsScanner interface {
	scannable
	Next() bool
	Err() error
}

func scanAssignments(rows rowsScanner) ([]*Assignment, error) {
	out := []*Assignment{}
	for rows.Next() {
		a, err := scanAssignment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- json helpers ------------------------------------------------------------

// marshalSpec marshals a possibly-nil *Spec / *Result pointer to a JSONB value,
// returning a nil interface (→ SQL NULL) when the pointer is nil so the
// type-discriminated columns stay NULL for the specs that don't apply.
func marshalSpec(v any) (any, error) {
	if isNilPtr(v) {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// marshalJSON marshals a value to bytes (used for labels — always written, as
// the column is NOT NULL DEFAULT '{}').
func marshalJSON(v any) ([]byte, error) {
	if v == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(v)
}

func unmarshalJSON(b []byte, dst any) error {
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, dst)
}

// unmarshalInto unmarshals a JSONB blob into **T, leaving the pointer nil when
// the column was SQL NULL (len 0) — preserving the "exactly one spec non-nil"
// invariant on read-back.
func unmarshalInto[T any](b []byte, dst **T) error {
	if len(b) == 0 {
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*dst = &v
	return nil
}

// isNilPtr reports whether v is a typed-nil pointer (so a nil *Spec passed
// through the `any` interface still maps to SQL NULL).
func isNilPtr(v any) bool {
	switch p := v.(type) {
	case nil:
		return true
	case *BandwidthSpec:
		return p == nil
	case *DockerSpec:
		return p == nil
	case *GPUSpec:
		return p == nil
	case *IOSBuildSpec:
		return p == nil
	case *AndroidBuildSpec:
		return p == nil
	case *ProgramSpec:
		return p == nil
	case *Result:
		return p == nil
	default:
		return false
	}
}

// nullTime maps a zero time.Time to nil (SQL NULL) so the nullable timestamp
// columns stay NULL rather than storing 0001-01-01.
func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
