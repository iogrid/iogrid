package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

// Overseer is what the store in Postgres tells the people who look after ioGrid.
type Overseer interface {
	Offers(ctx context.Context, since time.Time) ([]Does, error)
	Orders(ctx context.Context, w WhichOrders) ([]Order, error)
	ConnectionsKnownSince(ctx context.Context) (*time.Time, error)
	OrderDays(ctx context.Context, days int) ([]OrderDay, error)
	BuildHealth(ctx context.Context, span time.Duration) ([]BuildHealth, error)
	BuildsDid(ctx context.Context, since time.Time) ([]goal.Did, error)
	Goal() goal.Service
}

// Does is what one computer does for others besides the VPN: builds and phones, programs, AI.
type Does struct {
	ID string `json:"id"`
	// Platforms of the apps that it builds, none when it did not ask for builds lately.
	Platforms []string `json:"platforms"`
	// CannotBuild says why it takes no build now.
	CannotBuild string `json:"cannot_build,omitempty"`
	// Programs: it asked for programs lately. AI are the models that it runs.
	Programs bool     `json:"programs,omitempty"`
	AI       []string `json:"ai"`
	Country  string   `json:"country,omitempty"`
	// Open orders are on it now. Month and Seconds are those of the last 30 days, and how long they ran.
	Open    int   `json:"open"`
	Month   int   `json:"orders_month"`
	Seconds int64 `json:"seconds_month"`
}

// Offers are the computers that asked for work since then, or had any in the last 30 days.
func (p *pgStore) Offers(ctx context.Context, since time.Time) ([]Does, error) {
	rows, err := p.pool.Query(ctx, `
		WITH work AS (
			SELECT a.provider_id,
			       count(*) FILTER (WHERE a.latest_status IN ('dispatched', 'running')) AS open,
			       count(*) FILTER (WHERE a.created_at >= now() - interval '30 days') AS month,
			       COALESCE(sum(extract(epoch FROM w.finished_at - w.started_at)) FILTER (WHERE a.created_at >= now() - interval '30 days'
			         AND a.latest_status = w.status AND w.finished_at > w.started_at), 0)::bigint AS seconds
			  FROM workload_assignments a JOIN workloads w ON w.id = a.workload_id
			 WHERE a.latest_status IN ('dispatched', 'running') OR a.created_at >= now() - interval '30 days'
			 GROUP BY a.provider_id)
		SELECT COALESCE(m.provider_id, work.provider_id),
		       CASE WHEN m.last_poll_at >= $1 THEN CASE WHEN m.platforms = '{}' THEN ARRAY['ios'] ELSE m.platforms END ELSE ARRAY[]::text[] END,
		       CASE WHEN m.last_poll_at >= $1 THEN m.cannot_build ELSE '' END,
		       COALESCE(m.program_poll_at >= $1, false),
		       CASE WHEN m.program_poll_at >= $1 THEN m.program_ai ELSE ARRAY[]::text[] END,
		       COALESCE(m.country, ''), COALESCE(work.open, 0), COALESCE(work.month, 0), COALESCE(work.seconds, 0)
		  FROM build_macs m FULL JOIN work ON work.provider_id = m.provider_id
		 WHERE work.provider_id IS NOT NULL OR m.last_poll_at >= $1 OR m.program_poll_at >= $1
		 ORDER BY 1`, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Does])
}

// WhichOrders chooses orders. What is empty chooses nothing out.
type WhichOrders struct {
	OnlyOpen          bool
	Customer, Machine string
	// Order is one by its number.
	Order string
	// Before is when an order was given at the latest. Since leaves out those that had ended by then, those that never
	// used a computer, and a computer that an order could not be sent to. Of a proxy connection without a beginning
	// nobody knows when it ended, if it did not end here: it is from before that was written down (connections.go), and
	// had a wrong end from its computer, or it never came. It counts as gone an hour after it was ordered.
	Before, Since *time.Time
	Limit         int
}

// Order is one order of a customer, with the computer that has it, or had it last.
type Order struct {
	ID       string `json:"id"`
	Customer string `json:"customer"` // the workspace
	Person   string `json:"person,omitempty"`
	Machine  string `json:"machine,omitempty"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	// Computers is how many it was given to, one after another.
	Computers int        `json:"computers"`
	Ordered   time.Time  `json:"ordered"`
	Began     *time.Time `json:"began,omitempty"`
	Ended     *time.Time `json:"ended,omitempty"` // not of a proxy connection when nobody knows it
}

// Orders are the newest first.
func (p *pgStore) Orders(ctx context.Context, w WhichOrders) ([]Order, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT w.id::text, w.workspace_id, w.submitted_by_user_id, COALESCE(a.provider_id, ''), w.type, w.status,
		       (SELECT count(*) FROM workload_assignments n WHERE n.workload_id = w.id), w.submitted_at, w.started_at,
		       CASE WHEN w.type <> '`+TypeBandwidth+`' OR w.started_at IS NOT NULL OR w.status = 'succeeded' THEN w.finished_at END
		  FROM workloads w
		  LEFT JOIN LATERAL (SELECT provider_id FROM workload_assignments n WHERE n.workload_id = w.id ORDER BY n.created_at DESC, n.id LIMIT 1) a ON true
		 WHERE (NOT $1 OR w.status = ANY ($2)) AND ($3 = '' OR w.workspace_id = $3)
		   AND ($4 = '' OR EXISTS (SELECT 1 FROM workload_assignments n WHERE n.workload_id = w.id AND n.provider_id = $4
		                        AND ($8::timestamptz IS NULL OR n.latest_status <> 'rejected')))
		   AND ($5::timestamptz IS NULL OR w.submitted_at < $5)
		   AND ($7 = '' OR w.id = NULLIF($7, '')::uuid)
		   AND ($8::timestamptz IS NULL OR CASE
		        WHEN w.type <> '`+TypeBandwidth+`' OR w.status = 'running' THEN w.finished_at IS NULL OR w.finished_at >= $8
		        WHEN w.started_at IS NOT NULL THEN w.finished_at >= $8
		        ELSE w.status <> 'succeeded' AND w.submitted_at >= $8 - interval '1 hour' END)
		 ORDER BY w.submitted_at DESC, w.id LIMIT $6`, w.OnlyOpen, stillLive, w.Customer, w.Machine, w.Before, w.Limit, w.Order, w.Since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Order])
}

// OrderDay counts the orders of one kind that were given on one day, in UTC.
type OrderDay struct {
	Day       time.Time `json:"day"`
	Kind      string    `json:"kind"`
	Orders    int       `json:"orders"`
	Failed    int       `json:"failed"`
	Customers int       `json:"customers"`
	Seconds   int64     `json:"seconds"`
}

func (p *pgStore) OrderDays(ctx context.Context, days int) ([]OrderDay, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT date_trunc('day', submitted_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', type, count(*),
		       count(*) FILTER (WHERE status IN ('failed', 'timed_out', 'rejected')), count(DISTINCT workspace_id),
		       COALESCE(sum(extract(epoch FROM finished_at - started_at)) FILTER (WHERE finished_at > started_at), 0)::bigint
		  FROM workloads
		 WHERE submitted_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' - make_interval(days => $1 - 1)
		 GROUP BY 1, 2 ORDER BY 1, 2`, days)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[OrderDay])
}
