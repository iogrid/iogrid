package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Closer is what both stores can do for a workspace whose owner has deleted the account: whatever
// runs for it is cancelled, and everything in its orders that says who the customer was goes.
// Nobody can order there any more by then. It can be repeated.
type Closer interface {
	CloseWorkspace(ctx context.Context, workspace string) error
	// EndPerson cancels what a person has ordered and what is not over yet, in whatever workspace:
	// that of somebody else would pay for it. Builds and programs are not here: build-gateway has
	// ordered them for the person, and ends them itself. A program that only the queue has ended would
	// get another computer.
	EndPerson(ctx context.Context, person string) error
}

// stays names what is left of a workload when that which names the customer goes: how much, how long
// and on what kind of machine. Status, times and ids have columns of their own. Everything else goes,
// also a field that is added later, until somebody names it here. A new column with an order in it
// belongs here too.
var stays = map[string][]string{
	"bandwidth_spec":     {"Method", "PreferredRegion", "Category", "MaxSpendCurrency", "MaxSpendMicros"},
	"docker_spec":        {"Timeout", "MinCPUCores", "MinMemoryMiB", "MinGPUMemoryMiB"},
	"gpu_spec":           {"Timeout", "MinVRAMMiB", "AllowedVendors"},
	"ios_build_spec":     {"TartImage", "CPU", "MemoryMiB", "BootTimeoutSecs"},
	"android_build_spec": {"Image", "CPU", "MemoryMiB", "TimeoutSecs", "AnyOwner", "Demo", "Upload"},
	// ProgramID leads to nothing any more. With HandedBack it says which computers do not finish what they take.
	"program_spec": {"ProgramID", "Copy", "Copies", "Processor", "CPUs", "MemoryMiB", "CardMemoryMiB", "EndsAfterSecs", "Port", "Internet", "Checked", "Country", "ImageMiB"},
	"result":       {"TerminalStatus", "ExitCode", "BytesIn", "BytesOut", "Currency", "CostMicros", "CompletedAt", "Abandoned", "Retry", "HandedBack"},
}

var stillLive = []string{string(StatusQueued), string(StatusDispatched), string(StatusRunning)}

// --- in memory ---------------------------------------------------------------

func (m *memStore) CloseWorkspace(ctx context.Context, workspace string) error {
	m.mu.Lock()
	var open []string
	for id, w := range m.workloads {
		if w.WorkspaceID == workspace && !w.Status.Terminal() {
			open = append(open, id)
		}
	}
	m.mu.Unlock()
	if err := cancelAll(ctx, m, open); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.workloads {
		if w.WorkspaceID != workspace {
			continue
		}
		w.Labels = nil
		if err := errors.Join(reduce(&w.Bandwidth, "bandwidth_spec"), reduce(&w.Docker, "docker_spec"), reduce(&w.GPU, "gpu_spec"),
			reduce(&w.IOSBuild, "ios_build_spec"), reduce(&w.AndroidBuild, "android_build_spec"), reduce(&w.Program, "program_spec"),
			reduce(&w.Result, "result")); err != nil {
			return err
		}
		for _, a := range m.assignments {
			if a.WorkloadID == w.ID {
				a.RejectionReason = ""
			}
		}
	}
	return nil
}

func (m *memStore) EndPerson(ctx context.Context, person string) error {
	m.mu.Lock()
	var open []string
	for id, w := range m.workloads {
		if w.SubmittedByUserID == person && !w.Status.Terminal() && !w.IsBuild() {
			open = append(open, id)
		}
	}
	m.mu.Unlock()
	return cancelAll(ctx, m, open)
}

func cancelAll(ctx context.Context, s Store, ids []string) error {
	for _, id := range ids {
		if err := s.CancelWorkload(ctx, id, ""); err != nil && !errors.Is(err, ErrInvalidState) {
			return err
		}
	}
	return nil
}

// reduce leaves of *v what stays of column. It writes a new value: a caller may hold the old one.
func reduce[T any](v **T, column string) error {
	if *v == nil {
		return nil
	}
	b, err := json.Marshal(*v)
	if err != nil {
		return err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	maps.DeleteFunc(fields, func(name string, _ json.RawMessage) bool { return !slices.Contains(stays[column], name) })
	if b, err = json.Marshal(fields); err != nil {
		return err
	}
	*v = new(T)
	return json.Unmarshal(b, *v)
}

// --- PostgreSQL --------------------------------------------------------------

func (p *pgStore) EndPerson(ctx context.Context, person string) error {
	return p.cancelThese(ctx, `submitted_by_user_id = $2 AND type NOT IN ('`+TypeIOSBuild+`', '`+TypeAndroidBuild+`', '`+TypeProgram+`')`, person)
}

// cancelThese cancels the live orders that where names, with $2 for of.
func (p *pgStore) cancelThese(ctx context.Context, where, of string) error {
	rows, err := p.pool.Query(ctx, `SELECT id::text FROM workloads WHERE status = ANY($1) AND `+where, stillLive, of)
	if err != nil {
		return fmt.Errorf("live orders: %w", err)
	}
	orders, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("live orders: %w", err)
	}
	return cancelAll(ctx, p, orders)
}

func (p *pgStore) CloseWorkspace(ctx context.Context, workspace string) error {
	// An order that a machine works on ends as if its customer had cancelled it, so the machine hears
	// of it. A proxy connection has nobody to tell, and there may be very many.
	if err := p.cancelThese(ctx, `workspace_id = $2 AND type <> '`+TypeBandwidth+`'`, workspace); err != nil {
		return err
	}

	// There may be a workload for every connection through the proxy, so it goes in short steps, the
	// newest first. Each step holds when the next one fails, and the next call passes over what is done.
	at, id := time.Now().Add(24*time.Hour), uuid.Max
	args := []any{at, id, stillLive, workspace}
	var set, names []string
	for _, column := range slices.Sorted(maps.Keys(stays)) {
		args = append(args, stays[column])
		n := len(args)
		less := fmt.Sprintf(`(SELECT jsonb_object_agg(key, value) FROM jsonb_each(w.%s) WHERE key = ANY($%d))`, column, n)
		if column == "result" {
			less = `CASE WHEN these.ends THEN jsonb_build_object('TerminalStatus', 'cancelled', 'ExitCode', -1, 'CompletedAt', now()) ELSE ` + less + ` END`
		}
		set = append(set, column+" = "+less)
		names = append(names, fmt.Sprintf(`EXISTS (SELECT 1 FROM jsonb_object_keys(%s) AS key WHERE key <> ALL($%d))`, column, n))
	}
	step := `
		WITH these AS (
			SELECT id, submitted_at, status = ANY($3) AS ends FROM workloads
			WHERE workspace_id = $4 AND (submitted_at, id) < ($1, $2)
			  AND (labels <> '{}' OR status = ANY($3) OR ` + strings.Join(names, " OR ") + `)
			ORDER BY submitted_at DESC, id DESC LIMIT 5000
			FOR UPDATE
		), attempts AS (
			UPDATE workload_assignments a
			SET rejection_reason = '',
			    latest_status = CASE WHEN these.ends AND a.latest_status = ANY($3) THEN 'cancelled' ELSE a.latest_status END
			FROM these WHERE a.workload_id = these.id
		), emptied AS (
			UPDATE workloads w
			SET labels = '{}', ` + strings.Join(set, ", ") + `,
			    status = CASE WHEN these.ends THEN 'cancelled' ELSE w.status END,
			    finished_at = CASE WHEN these.ends THEN COALESCE(w.finished_at, now()) ELSE w.finished_at END
			FROM these WHERE w.id = these.id
		)
		SELECT submitted_at, id FROM these ORDER BY submitted_at, id LIMIT 1`
	for {
		err := p.pool.QueryRow(ctx, step, args...).Scan(&at, &id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("take the names out of workloads: %w", err)
		}
		args[0], args[1] = at, id
	}
}
