package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

// Connections is the kind of what a phone asks the VPN for.
const Connections = "connection"

// Goals of the VPN: 95 of 100 phones that ask are connected, nine of ten of them within five seconds.
var Goals = []goal.Goal{{Kind: Connections, Answered: 95, Whole: 5_000}}

// tooLate: a phone that is connected only after this had nobody waiting for it any more.
const tooLate = 30 * time.Second

// Did says how the connections did that phones asked for since then, against their goal. The last two minutes are left out
// (tooYoung). A phone whose free share is used up, or whose VPN is stopped, is not one of them: it got its answer.
//
// A connection that its computer never spoke of failed, for the computer has gone or never heard of it. Only where the
// phone had asked again, or gone, before the computer could speak nobody can say how it did.
func (t *Traffic) Did(ctx context.Context, since time.Time) ([]goal.Did, error) {
	rows, err := t.pool.Query(ctx, `
		WITH c AS (
			SELECT COALESCE(s.wg_establish_time_ms, 0) AS took, s.terminated_at < s.created_at + $2::interval AS short, v.reports, v.agreed
			FROM vpn_sessions s
			CROSS JOIN LATERAL (
				SELECT count(*) AS reports, COALESCE(bool_or(handshake_at >= s.created_at), false) AS agreed FROM vpn_traffic WHERE session_id = s.id
			) v
			WHERE s.created_at >= $1 AND s.created_at < now() - $2::interval
		), r AS (
			SELECT COALESCE(sum(times) FILTER (WHERE why = ANY($4)), 0)::bigint AS none, COALESCE(sum(times) FILTER (WHERE why = $5), 0)::bigint AS broken
			FROM vpn_refusal_hours WHERE hour >= date_trunc('hour', $1::timestamptz)
		), n AS (
			SELECT count(*) AS all, count(*) FILTER (WHERE agreed AND took <= $3) AS answered, count(*) FILTER (WHERE agreed AND took > $3) AS late,
			       count(*) FILTER (WHERE reports = 0 AND COALESCE(short, false)) AS gone,
			       percentile_disc(0.5) WITHIN GROUP (ORDER BY took) FILTER (WHERE took > 0) AS half,
			       percentile_disc(0.9) WITHIN GROUP (ORDER BY took) FILTER (WHERE took > 0) AS nine
			FROM c
		)
		SELECT n.all + r.none + r.broken, answered, none, broken + n.all - answered - late - gone, late, gone, COALESCE(half, 0)::bigint, COALESCE(nine, 0)::bigint
		FROM n, r`, since, tooYoung, tooLate.Milliseconds(), []string{RefusedNoComputer, RefusedNoKind, RefusedFull}, RefusedFault)
	if err != nil {
		return nil, err
	}
	d, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (goal.Did, error) {
		d := goal.Did{Kind: Connections}
		return d, row.Scan(&d.Asked, &d.Answered, &d.None, &d.Broken, &d.Late, &d.Left, &d.WholeHalf, &d.WholeNine)
	})
	if err != nil {
		return nil, err
	}
	d.Judge(Goals)
	return []goal.Did{d}, nil
}

// Goal is what is looked at for the alarm.
func (t *Traffic) Goal() goal.Service {
	return goal.Service{Alarm: "vpn_misses_its_goal", Goals: Goals, Did: t.Did, Today: true, Words: map[string]goal.Words{Connections: {
		Title: "The VPN misses its goal.", Asked: "phones asked for a connection", Got: "were connected",
		Broken: "their computer did not answer them, or ioGrid failed", Late: "it took longer than half a minute",
		Whole: "were connected", Guide: `docs/RUNBOOKS.md, "The VPN misses its goal"`,
	}}}
}
