package store

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// What the queue knows for customers' programs (docs/adr/0014), in both stores.

// Offer is what a computer can give to one more program now. It says so in its poll; what it needs itself
// and what runs there is already taken off.
type Offer struct {
	// Processor is amd64 or arm64.
	Processor string
	CPUs      int
	MemoryMiB int
	// CardMemoryMiB is 0 without a graphics card, and while another program has it.
	CardMemoryMiB int
	DiskMiB       int
	// Internet: its owner has said yes to the use of his line.
	Internet bool
	// Guard is how far the program there protects its owner and the customer from each other, 0 if it does not say
	// (docs/contracts/programs-v1.md, 3).
	Guard int
	// OnlyEnds: it takes programs that end by themselves within an hour, and none that stays. Our own models come all the same.
	OnlyEnds bool
	// AI are the models that it could begin with now, by our own programs outside of any place for customers'
	// code (docs/adr/0019). What such an order needs beside the name the computer knows itself.
	AI []string
}

// OwnAI begins the image of an order for a model of ours that is no image of a registry; its name follows.
const OwnAI = "iogrid.org/ai/"

// How far a run is. Empty: its computer has not said a word about it yet.
const (
	StageFetching = "fetching"
	StageStarting = "starting"
	StageReady    = "ready"
)

// SteadyFor is the time that is looked at to find out whether a computer is there most of the time.
const SteadyFor = 14 * 24 * time.Hour

// ProgramRun is a run of a program that a computer has or had.
type ProgramRun struct {
	WorkloadID, ProviderID string
	// OwnerUserID and Address are the last known ones of the computer.
	OwnerUserID, Address string
	Live                 bool
	// HandedBack is that of Result.
	HandedBack bool
	EndedAt    time.Time
}

// MaybeSame reports whether two owners may be the same one: what is not known counts as the same.
func MaybeSame(a, b string) bool { return a == "" || b == "" || a == b }

// oneHome is what a provider of internet gives one customer at most of IPv6 (RIPE-690). Two networks of one home, that
// for guests for example, have two /64 of it.
const oneHome = 48

// MaybeOneHome reports whether two addresses, as shared/server.Caller writes them, may be those of one home. What is
// not known counts as the same, and that is also so for one address of IPv4 and one of IPv6: a home may have both.
func MaybeOneHome(a, b string) bool {
	if MaybeSame(a, b) {
		return true
	}
	one, err := homeOf(a)
	if err != nil {
		return false
	}
	other, err := homeOf(b)
	return err == nil && (one == other || one.Addr().Is4() != other.Addr().Is4())
}

func homeOf(address string) (netip.Prefix, error) {
	net, err := netip.ParsePrefix(address)
	if err != nil {
		ip, err := netip.ParseAddr(address)
		if err != nil {
			return net, err
		}
		net = netip.PrefixFrom(ip, ip.BitLen())
	}
	if net.Addr().Is4() {
		return net, nil
	}
	return netip.PrefixFrom(net.Addr(), min(net.Bits(), oneHome)).Masked(), nil
}

// mayHave reports whether the computer m of ClaimProgram may have a run beside one that is on the computer has.
func mayHave(providerID, owner, address string, has ProgramRun) bool {
	return has.ProviderID != providerID && !MaybeSame(has.OwnerUserID, owner) && !MaybeOneHome(has.Address, address)
}

// ProgramStore is the part of Store for programs.
type ProgramStore interface {
	// ClaimProgram writes a, the attempt with which a computer gets the queued run a.WorkloadID. It returns
	// ErrInvalidState, and changes nothing, if the run is not in the queue any more, if the computer has a
	// run that it has not begun, or if a copy of the same program is at the same owner or in the same home, or
	// may be (MaybeSame, MaybeOneHome). Any number of replicas may try at the same time.
	ClaimProgram(ctx context.Context, a *Assignment) error
	// ProgramRuns returns the runs of a program that a computer has or had since then.
	ProgramRuns(ctx context.Context, programID string, since time.Time) ([]ProgramRun, error)
	// HandedBack counts the customers whose programs a computer has handed back since then before they were ready,
	// and which were ready on another computer. So neither orders that no computer can take nor the orders of one
	// customer say anything about a computer.
	HandedBack(ctx context.Context, providerID string, since time.Time) (int, error)
	// HoursThere counts for each of the computers the hours since then in which it has asked for programs.
	HoursThere(ctx context.Context, providerIDs []string, since time.Time) (map[string]int, error)
}

// --- PostgreSQL ---------------------------------------------------------------

func (p *pgStore) ClaimProgram(ctx context.Context, a *Assignment) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// Always in this order: the computer (as ClaimBuild), the program, the run.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('build_macs ' || $1, 0))`, a.ProviderID); err != nil {
			return fmt.Errorf("lock the computer: %w", err)
		}
		// Two copies in the queue may go out at the same moment, from two replicas. This makes the second
		// one see where the first one went.
		var programID string
		err := tx.QueryRow(ctx, `SELECT program_spec->>'ProgramID' FROM workloads WHERE id = $1 AND type = 'program'`, a.WorkloadID).Scan(&programID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidState
		}
		if err != nil {
			return fmt.Errorf("read the run: %w", err)
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('program ' || $1, 0))`, programID); err != nil {
			return fmt.Errorf("lock the program: %w", err)
		}
		var queued bool
		if err := tx.QueryRow(ctx, `SELECT status = 'queued' FROM workloads WHERE id = $1 FOR UPDATE`, a.WorkloadID).Scan(&queued); err != nil {
			return fmt.Errorf("lock the run: %w", err)
		}
		var begins bool
		var owner, address string
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
			       SELECT 1 FROM workload_assignments a JOIN workloads w ON w.id = a.workload_id
			        WHERE w.type = 'program' AND a.provider_id = $1
			          AND a.latest_status = 'dispatched' AND w.status = 'dispatched'),
			       COALESCE((SELECT owner_user_id FROM build_macs WHERE provider_id = $1), ''),
			       COALESCE((SELECT address FROM build_macs WHERE provider_id = $1), '')`,
			a.ProviderID).Scan(&begins, &owner, &address); err != nil {
			return fmt.Errorf("read the computer: %w", err)
		}
		if !queued || begins {
			return ErrInvalidState
		}
		rows, err := tx.Query(ctx, `
			SELECT a.provider_id, COALESCE(has.owner_user_id, ''), COALESCE(has.address, '')
			  FROM workloads w JOIN workload_assignments a ON a.workload_id = w.id
			  LEFT JOIN build_macs has ON has.provider_id = a.provider_id
			 WHERE w.type = 'program' AND w.program_spec->>'ProgramID' = $1 AND w.id <> $2
			   AND w.status IN ('dispatched', 'running') AND a.latest_status IN ('dispatched', 'running')`,
			programID, a.WorkloadID)
		if err != nil {
			return fmt.Errorf("query the other copies: %w", err)
		}
		others, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (r ProgramRun, err error) {
			return r, row.Scan(&r.ProviderID, &r.OwnerUserID, &r.Address)
		})
		if err != nil {
			return fmt.Errorf("read the other copies: %w", err)
		}
		if slices.ContainsFunc(others, func(r ProgramRun) bool { return !mayHave(a.ProviderID, owner, address, r) }) {
			return ErrInvalidState
		}
		if _, err := tx.Exec(ctx, `UPDATE workloads SET status = $2 WHERE id = $1`, a.WorkloadID, string(a.LatestStatus)); err != nil {
			return fmt.Errorf("update the run: %w", err)
		}
		return writeAttempt(ctx, tx, a)
	})
}

func (p *pgStore) ProgramRuns(ctx context.Context, programID string, since time.Time) ([]ProgramRun, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT w.id::text, a.provider_id, COALESCE(m.owner_user_id, ''), COALESCE(m.address, ''),
		       w.status IN ('dispatched', 'running'), COALESCE((w.result->>'HandedBack')::boolean, false), w.finished_at
		  FROM workloads w JOIN workload_assignments a ON a.workload_id = w.id
		  LEFT JOIN build_macs m ON m.provider_id = a.provider_id
		 WHERE w.type = 'program' AND w.program_spec->>'ProgramID' = $1
		   AND (w.finished_at IS NULL OR w.finished_at >= $2)`, programID, since)
	if err != nil {
		return nil, fmt.Errorf("query the runs of a program: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (r ProgramRun, err error) {
		var ended *time.Time
		err = row.Scan(&r.WorkloadID, &r.ProviderID, &r.OwnerUserID, &r.Address, &r.Live, &r.HandedBack, &ended)
		if ended != nil {
			r.EndedAt = *ended
		}
		return r, err
	})
}

func (p *pgStore) HandedBack(ctx context.Context, providerID string, since time.Time) (n int, err error) {
	err = p.pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT w.workspace_id)
		  FROM workload_assignments a JOIN workloads w ON w.id = a.workload_id
		 WHERE a.provider_id = $1 AND a.created_at >= $2::timestamptz - interval '1 day'
		   AND w.type = 'program' AND w.finished_at >= $2 AND (w.result->>'HandedBack')::boolean AND w.started_at IS NULL
		   AND EXISTS (
		       SELECT 1 FROM workloads o JOIN workload_assignments oa ON oa.workload_id = o.id
		        WHERE o.type = 'program' AND o.program_spec->>'ProgramID' = w.program_spec->>'ProgramID'
		          AND o.started_at IS NOT NULL AND oa.provider_id <> $1)`, providerID, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count what a computer gave back: %w", err)
	}
	return n, nil
}

func (p *pgStore) HoursThere(ctx context.Context, providerIDs []string, since time.Time) (map[string]int, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT provider_id, COUNT(*) FROM computer_hours
		 WHERE provider_id = ANY ($1) AND hour >= $2 GROUP BY provider_id`, providerIDs, since)
	if err != nil {
		return nil, fmt.Errorf("query the hours: %w", err)
	}
	out := map[string]int{}
	var id string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&id, &n}, func() error {
		out[id] = n
		return nil
	})
	return out, err
}

// saveHour notes that a computer for programs is there. It writes once in an hour.
func (p *pgStore) saveHour(ctx context.Context, m *Mac) error {
	if !m.Takes(PlatformProgram) {
		return nil
	}
	if _, err := p.pool.Exec(ctx, `
		WITH first AS (INSERT INTO computer_hours (provider_id, hour) VALUES ($1, $2) ON CONFLICT DO NOTHING RETURNING 1)
		DELETE FROM computer_hours WHERE provider_id = $1 AND hour < $3 AND EXISTS (SELECT 1 FROM first)`,
		m.ProviderID, m.LastPollAt.UTC().Truncate(time.Hour), m.LastPollAt.Add(-SteadyFor-time.Hour)); err != nil {
		return fmt.Errorf("save the hour: %w", err)
	}
	return nil
}

func (p *pgStore) ForgetPlace(ctx context.Context, providerID string) error {
	if _, err := p.pool.Exec(ctx, `
		WITH hours AS (DELETE FROM computer_hours WHERE provider_id = $1)
		UPDATE build_macs SET address = '', country = '' WHERE provider_id = $1 AND (address <> '' OR country <> '')`, providerID); err != nil {
		return fmt.Errorf("forget where a computer was: %w", err)
	}
	return nil
}

// --- in memory ----------------------------------------------------------------

func (m *memStore) ForgetPlace(_ context.Context, providerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mac, ok := m.macs[providerID]; ok {
		mac.Address, mac.Country = "", ""
		m.macs[providerID] = mac
	}
	delete(m.hours, providerID)
	return nil
}

func (m *memStore) ClaimProgram(_ context.Context, a *Assignment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.workloads[a.WorkloadID]
	if w == nil || w.Program == nil || w.Status != StatusQueued {
		return ErrInvalidState
	}
	gets := m.macs[a.ProviderID]
	for _, other := range m.assignments {
		ow := m.workloads[other.WorkloadID]
		if ow == nil || ow.Program == nil || ow.ID == w.ID || other.LatestStatus.Terminal() || ow.Status.Terminal() {
			continue
		}
		has := m.macs[other.ProviderID]
		if other.ProviderID == a.ProviderID && other.LatestStatus == StatusDispatched {
			return ErrInvalidState
		}
		if ow.Program.ProgramID == w.Program.ProgramID && !mayHave(a.ProviderID, gets.OwnerUserID, gets.Address,
			ProgramRun{ProviderID: other.ProviderID, OwnerUserID: has.OwnerUserID, Address: has.Address}) {
			return ErrInvalidState
		}
	}
	w.Status = a.LatestStatus
	cp := *a
	m.assignments[a.ID] = &cp
	return nil
}

func (m *memStore) ProgramRuns(_ context.Context, programID string, since time.Time) ([]ProgramRun, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []ProgramRun
	for _, a := range m.assignments {
		w := m.workloads[a.WorkloadID]
		if w == nil || w.Program == nil || w.Program.ProgramID != programID || !w.FinishedAt.IsZero() && w.FinishedAt.Before(since) {
			continue
		}
		mac := m.macs[a.ProviderID]
		out = append(out, ProgramRun{WorkloadID: w.ID, ProviderID: a.ProviderID, OwnerUserID: mac.OwnerUserID, Address: mac.Address,
			Live: !w.Status.Terminal(), HandedBack: w.Result != nil && w.Result.HandedBack, EndedAt: w.FinishedAt})
	}
	return out, nil
}

func (m *memStore) HandedBack(_ context.Context, providerID string, since time.Time) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	elsewhere, customers := map[string]bool{}, map[string]bool{} // programs that were ready on another computer
	for _, a := range m.assignments {
		if w := m.workloads[a.WorkloadID]; a.ProviderID != providerID && w != nil && w.Program != nil && !w.StartedAt.IsZero() {
			elsewhere[w.Program.ProgramID] = true
		}
	}
	for _, a := range m.assignments {
		w := m.workloads[a.WorkloadID]
		if a.ProviderID == providerID && w != nil && w.Program != nil && w.StartedAt.IsZero() && elsewhere[w.Program.ProgramID] &&
			w.Result != nil && w.Result.HandedBack && !w.FinishedAt.Before(since) {
			customers[w.WorkspaceID] = true
		}
	}
	return len(customers), nil
}

func (m *memStore) HoursThere(_ context.Context, providerIDs []string, since time.Time) (map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for _, id := range providerIDs {
		for hour := range m.hours[id] {
			if !hour.Before(since) {
				out[id]++
			}
		}
	}
	return out, nil
}

// saveHour is that of pgStore. The caller has the lock.
func (m *memStore) saveHour(mac *Mac) {
	if !mac.Takes(PlatformProgram) {
		return
	}
	if m.hours[mac.ProviderID] == nil {
		m.hours[mac.ProviderID] = map[time.Time]bool{}
	}
	m.hours[mac.ProviderID][mac.LastPollAt.UTC().Truncate(time.Hour)] = true
}
