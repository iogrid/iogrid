package store

import (
	"context"
	"time"
)

// The connections of the proxy: when each began and ended, so that nobody is taken for a user of a computer at a time
// at which he was gone. Each is an order with one attempt, and lives in the pod that carries its bytes.

// ConnectionsAreOpen notes that these attempts carry a connection now. Their pod says it when they begin and again each
// minute. One that EndLostConnections has given up, because its pod could not say it, is open again.
func (p *pgStore) ConnectionsAreOpen(ctx context.Context, attempts []string) error {
	_, err := p.pool.Exec(ctx, `
		WITH these AS (
			UPDATE workloads w
			   SET status = 'running', started_at = COALESCE(w.started_at, now()), seen_at = now(), finished_at = NULL
			  FROM workload_assignments a
			 WHERE a.id = ANY ($1::uuid[]) AND a.workload_id = w.id AND w.type = '`+TypeBandwidth+`'
			   AND w.status IN ('dispatched', 'running', 'succeeded')
			 RETURNING a.id)
		UPDATE workload_assignments a SET latest_status = 'running'
		  FROM these
		 WHERE a.id = these.id AND a.latest_status <> 'running'`, attempts)
	return err
}

// ConnectionEnded notes that this attempt carries nothing any more, or never did. What had an end keeps it.
func (p *pgStore) ConnectionEnded(ctx context.Context, attempt string) error {
	return p.endConnections(ctx, `a.id = $1::uuid`, `now()`, attempt)
}

// EndLostConnections ends those that no pod has called open for so long. They ended when one did last.
func (p *pgStore) EndLostConnections(ctx context.Context, silent time.Duration) error {
	return p.endConnections(ctx, `w.status = 'running' AND w.seen_at < now() - $1::interval`, `w.seen_at`, silent)
}

func (p *pgStore) endConnections(ctx context.Context, which, at string, arg any) error {
	_, err := p.pool.Exec(ctx, `
		WITH these AS (
			UPDATE workloads w SET status = 'succeeded', finished_at = COALESCE(w.finished_at, `+at+`)
			  FROM workload_assignments a
			 WHERE a.workload_id = w.id AND w.type = '`+TypeBandwidth+`' AND w.status IN ('dispatched', 'running') AND `+which+`
			 RETURNING w.id)
		UPDATE workload_assignments a SET latest_status = 'succeeded'
		  FROM these
		 WHERE a.workload_id = these.id AND a.latest_status IN ('dispatched', 'running')`, arg)
	return err
}
