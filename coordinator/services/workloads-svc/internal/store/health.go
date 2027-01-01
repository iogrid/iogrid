package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// BuildHealth says how the builds of one kind did that were ordered in one span of time. The numbers from Succeeded to
// Open are all of them.
type BuildHealth struct {
	Kind      string `json:"kind"`
	Ordered   int    `json:"ordered"`
	Succeeded int    `json:"succeeded"`
	// Theirs: the customer's own command, source or time limit, or an order that nobody can carry out. Ours: a computer
	// or ioGrid. Unknown: nobody has said whose fault it was.
	Theirs    int `json:"failed_theirs"`
	Ours      int `json:"failed_ours"`
	Unknown   int `json:"failed_unknown"`
	Cancelled int `json:"cancelled"`
	Open      int `json:"open"`
	// Half of those that a computer began waited no longer for it than WaitHalf, nine of ten no longer than WaitNine.
	// Half of those that went well ran no longer than RunHalf. In seconds; not there without any such build.
	WaitHalf *float64 `json:"wait_half_s,omitempty"`
	WaitNine *float64 `json:"wait_nine_s,omitempty"`
	RunHalf  *float64 `json:"run_half_s,omitempty"`
	RunNine  *float64 `json:"run_nine_s,omitempty"`
}

// BuildHealth looks at the builds of the last span. A phone in the browser is ordered like a build and is none.
func (p *pgStore) BuildHealth(ctx context.Context, span time.Duration) ([]BuildHealth, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT type, count(*), count(*) FILTER (WHERE status = 'succeeded'),
		       count(*) FILTER (WHERE bad AND whose = 'theirs'), count(*) FILTER (WHERE bad AND whose = 'ours'), count(*) FILTER (WHERE bad AND whose = ''),
		       count(*) FILTER (WHERE status = 'cancelled'), count(*) FILTER (WHERE status = ANY ($2)),
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY waited) FILTER (WHERE waited IS NOT NULL),
		       percentile_cont(0.9) WITHIN GROUP (ORDER BY waited) FILTER (WHERE waited IS NOT NULL),
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY ran) FILTER (WHERE status = 'succeeded' AND ran IS NOT NULL),
		       percentile_cont(0.9) WITHIN GROUP (ORDER BY ran) FILTER (WHERE status = 'succeeded' AND ran IS NOT NULL)
		  FROM (`+buildsSince("now() - $1::interval")+`) b
		 GROUP BY type ORDER BY type DESC`, span, stillLive)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[BuildHealth])
}

// buildsSince are the builds that were ordered since then, with whose fault it was, and how long they waited and ran in seconds.
func buildsSince(since string) string {
	return `
			SELECT type, status, submitted_at, started_at, status IN ('failed', 'timed_out', 'rejected') AS bad,
			       CASE WHEN COALESCE((result->>'Abandoned')::boolean, false) OR result->>'Failure' IN ('machine', 'results') THEN 'ours'
			            WHEN result->>'Failure' IN ('command', 'time_limit', 'source', 'refused') THEN 'theirs' ELSE '' END AS whose,
			       CASE WHEN started_at >= submitted_at THEN extract(epoch FROM started_at - submitted_at)::float8 END AS waited,
			       CASE WHEN finished_at >= started_at THEN extract(epoch FROM finished_at - started_at)::float8 END AS ran
			  FROM workloads
			 WHERE submitted_at >= ` + since + ` AND type IN ('ios_build', 'android_build')
			   AND labels->>'demo' IS DISTINCT FROM 'true' AND android_build_spec->>'Demo' IS DISTINCT FROM 'true'`
}
