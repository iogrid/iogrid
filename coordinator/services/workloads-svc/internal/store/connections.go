package store

import (
	"context"
	"time"
)

// The connections of the proxy: when each began and ended, so that nobody is taken for a user of a computer at a time
// at which he was gone. Each is an order with one attempt, and lives in the pod that carries its bytes.

// ConnectionsAreOpen notes that these attempts carry a connection now. Their pod says it when they begin and again each
// minute. One that EndLostConnections has given up, because its pod could not say it, is open again. One whose customer
// has gone stays cancelled, and its end moves along for as long as it is open.
func (p *pgStore) ConnectionsAreOpen(ctx context.Context, attempts []string) error {
	_, err := p.pool.Exec(ctx, `
		WITH these AS (
			UPDATE workloads w
			   SET status = CASE w.status WHEN 'cancelled' THEN w.status ELSE 'running' END,
			       started_at = COALESCE(w.started_at, now()), seen_at = now(),
			       finished_at = CASE w.status WHEN 'cancelled' THEN now() END
			  FROM workload_assignments a
			 WHERE a.id = ANY ($1::uuid[]) AND a.workload_id = w.id AND w.type = '`+TypeBandwidth+`'
			   AND w.status IN ('dispatched', 'running', 'succeeded', 'cancelled')
			 RETURNING a.id, w.status)
		UPDATE workload_assignments a SET latest_status = 'running'
		  FROM these
		 WHERE a.id = these.id AND these.status = 'running' AND a.latest_status <> 'running'`, attempts)
	return err
}

// ConnectionEnded notes that this attempt carries nothing any more. What had an end keeps it. Without a beginning
// nobody has used the computer; used says that somebody has, and then it began when it was ordered, if nobody could
// write that down.
func (p *pgStore) ConnectionEnded(ctx context.Context, attempt string, used bool) error {
	return p.endConnections(ctx, `a.id = $1::uuid`, `now()`, attempt, used)
}

// EndLostConnections ends those that no pod has called open for so long. They ended when one did last.
func (p *pgStore) EndLostConnections(ctx context.Context, silent time.Duration) error {
	return p.endConnections(ctx, `w.status = 'running' AND w.seen_at < now() - $1::interval`, `w.seen_at`, silent, true)
}

// ConnectionsKnownSince is when the first connection was written down in this way. nil: none was yet.
func (p *pgStore) ConnectionsKnownSince(ctx context.Context) (*time.Time, error) {
	var since *time.Time
	return since, p.pool.QueryRow(ctx, `SELECT min(started_at) FROM workloads WHERE type = '`+TypeBandwidth+`' AND seen_at IS NOT NULL`).Scan(&since)
}

func (p *pgStore) endConnections(ctx context.Context, which, at string, arg any, used bool) error {
	_, err := p.pool.Exec(ctx, `
		WITH these AS (
			UPDATE workloads w SET status = 'succeeded', finished_at = COALESCE(w.finished_at, `+at+`),
			       started_at = COALESCE(w.started_at, CASE WHEN $2 THEN w.submitted_at END)
			  FROM workload_assignments a
			 WHERE a.workload_id = w.id AND w.type = '`+TypeBandwidth+`' AND w.status IN ('dispatched', 'running') AND `+which+`
			 RETURNING w.id)
		UPDATE workload_assignments a SET latest_status = 'succeeded'
		  FROM these
		 WHERE a.workload_id = these.id AND a.latest_status IN ('dispatched', 'running')`, arg, used)
	return err
}
