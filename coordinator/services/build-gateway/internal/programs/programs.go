// Package programs is a customer's own program on other people's computers (docs/adr/0014,
// docs/contracts/programs-v1.md). A program has one or more copies. A run is one copy on one computer: it is
// one order in the queue and one hold in the ledger. When its computer goes away the run is over and the copy
// gets another one.
//
// This file and order.go are the seam between those who work on it: the words of the routes, the tables, and
// how a door finds the runs that may answer a request.
package programs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// State of a run and of a program. The words are those of ProgramState in the proto. A program has the state
// of its best copy.
type State string

const (
	Waiting  State = "waiting"  // for a computer
	Fetching State = "fetching" // the computer fetches the image
	Starting State = "starting" // it runs and is not ready yet
	Ready    State = "ready"
	Stopping State = "stopping" // it has some seconds to end by itself

	Ended   State = "ended"   // by itself, with an exit code
	Stopped State = "stopped" // by its customer, or for want of credit
	Gone    State = "gone"    // only a run: its computer went away, or its owner took it back
	Failed  State = "failed"
)

// Live are the states in which something may still happen, the best first.
var Live = []State{Ready, Starting, Fetching, Waiting, Stopping}

// Over says whether nothing happens any more.
func (s State) Over() bool { return !slices.Contains(Live, s) }

// Program is what the routes answer about one. It never names a computer or its owner.
type Program struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Order Order  `json:"order"` // without the values of its settings
	State State  `json:"state"`
	// Key is the name of the key that has ordered it, never the key. "" for an order from the website.
	Key string `json:"key,omitempty"`
	// Reason is one sentence for people: why it waits, or why it is over.
	Reason string `json:"reason,omitempty"`
	Copies []Copy `json:"copies"`
	// URL is where requests go, "" without a port.
	URL string `json:"url,omitempty"`
	// PerMinute is what one started minute of all copies costs, and Charged what was taken so far, in GRID.
	PerMinute string     `json:"grid_per_minute"`
	Charged   string     `json:"grid_charged"`
	CreatedAt time.Time  `json:"created_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// Copy is the newest run of one copy.
type Copy struct {
	Copy     int        `json:"copy"` // 1 is the first
	State    State      `json:"state"`
	Reason   string     `json:"reason,omitempty"`
	ReadyAt  *time.Time `json:"ready_at,omitempty"`
	ExitCode *int       `json:"exit_code,omitempty"`
	// Runs is how many computers this copy has had.
	Runs int `json:"runs"`
}

// ErrNotFound: there is no such program in this workspace.
var ErrNotFound = errors.New("programs: no such program")

// ErrNoPort: the program takes no requests.
var ErrNoPort = errors.New("programs: the program has no port")

// Run is a run that may answer a request.
type Run struct{ ID, ProviderID string }

// Directory finds the runs of a program. The doors use it, and see nothing else of the tables.
type Directory interface {
	// Ready returns the runs that are ready, that of the lowest copy first. None is no error: the program is
	// there and cannot answer now. A program of another workspace is ErrNotFound, and one without a port ErrNoPort.
	Ready(ctx context.Context, workspaceID, programID string) ([]Run, error)
}

// Tables of the programs. Everything that writes to them is in this package.
type Tables struct{ pool *pgxpool.Pool }

func NewTables(pool *pgxpool.Pool) *Tables { return &Tables{pool: pool} }

// EnsureSchema makes the tables. Every pod of build-gateway and of program-gateway may call it at any time. A
// new column comes with its own ALTER TABLE ... ADD COLUMN IF NOT EXISTS below, never by a change up here.
func (t *Tables) EnsureSchema(ctx context.Context) error {
	_, err := t.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtextextended('build-schema', 0));
CREATE TABLE IF NOT EXISTS programs (
    id           TEXT PRIMARY KEY,          -- 32 hex
    workspace_id TEXT NOT NULL,
    user_id      TEXT NOT NULL,
    key_name     TEXT NOT NULL,             -- auth.Identity.KeyName, never the key
    order_key    TEXT,                      -- of the header Idempotency-Key
    spec         JSONB NOT NULL,            -- the order, the names of its settings without their values
    sealed       BYTEA,                     -- arguments and settings, encrypted; gone when it is over
    port         INTEGER NOT NULL,          -- 0: it takes no requests
    state        TEXT NOT NULL,
    reason       TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    stop_at      TIMESTAMPTZ,               -- its customer has stopped it
    ended_at     TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS programs_order_key ON programs (workspace_id, order_key) WHERE order_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS programs_workspace ON programs (workspace_id, created_at DESC);
CREATE TABLE IF NOT EXISTS program_runs (
    id           TEXT PRIMARY KEY,          -- 32 hex: the label build_id in the queue, the build_id of the hold
    program_id   TEXT NOT NULL REFERENCES programs (id) ON DELETE CASCADE,
    copy         INTEGER NOT NULL,
    workload_id  TEXT NOT NULL DEFAULT '',  -- of the queue
    provider_id  TEXT NOT NULL DEFAULT '',  -- the computer, from its first report on
    state        TEXT NOT NULL,
    reason       TEXT NOT NULL DEFAULT '',
    exit_code    INTEGER,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    ready_at     TIMESTAMPTZ,               -- from here on it is charged
    ended_at     TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS program_runs_live ON program_runs (program_id, copy) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS program_runs_provider ON program_runs (provider_id) WHERE ended_at IS NULL;
ALTER TABLE programs
    ADD COLUMN IF NOT EXISTS ours         BOOLEAN NOT NULL DEFAULT false; -- one of ioGrid's own: it goes first and costs nothing
ALTER TABLE program_runs                                            -- all by program-gateway, for one with a port (proof.go)
    ADD COLUMN IF NOT EXISTS answers_from TIMESTAMPTZ,              -- its first good answer
    ADD COLUMN IF NOT EXISTS answers_to   TIMESTAMPTZ,              -- its last one
    ADD COLUMN IF NOT EXISTS silent_secs  INTEGER NOT NULL DEFAULT 0, -- between the two, without any
    ADD COLUMN IF NOT EXISTS asked_since  TIMESTAMPTZ,              -- the first question in a row without a good answer
    ADD COLUMN IF NOT EXISTS asked_at     TIMESTAMPTZ;              -- the last question`)
	if err != nil {
		return fmt.Errorf("programs: ensure schema: %w", err)
	}
	return nil
}

// Ready implements Directory.
func (t *Tables) Ready(ctx context.Context, workspaceID, programID string) ([]Run, error) {
	var port int
	err := t.pool.QueryRow(ctx, `SELECT port FROM programs WHERE id = $1 AND workspace_id = $2`, programID, workspaceID).Scan(&port)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("programs: ready: %w", err)
	case port == 0:
		return nil, ErrNoPort
	}
	rows, err := t.pool.Query(ctx, `SELECT id, provider_id FROM program_runs
WHERE program_id = $1 AND state = $2 AND ended_at IS NULL AND provider_id <> '' ORDER BY copy`, programID, Ready)
	if err != nil {
		return nil, fmt.Errorf("programs: ready: %w", err)
	}
	runs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Run])
	if err != nil {
		return nil, fmt.Errorf("programs: ready: %w", err)
	}
	return runs, nil
}
