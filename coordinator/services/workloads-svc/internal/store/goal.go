package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

// Goals of the builds: 95 of 100 that nothing of their customer stops go well, and a computer begins nine of ten within
// ten minutes. How long one runs is the customer's own.
var Goals = []goal.Goal{
	{Kind: "ios_build", Answered: 95, First: 600_000},
	{Kind: "android_build", Answered: 95, First: 600_000},
}

// BuildsDid says how the builds did that were ordered since then, against their goal. One that failed at its customer's
// own command, source or time limit is not one of them, and neither is one that is still at work. One that waits longer
// for a computer than its goal is late for as long as it waits.
func (p *pgStore) BuildsDid(ctx context.Context, since time.Time) ([]goal.Did, error) {
	first := map[string]int64{}
	for _, g := range Goals {
		first[g.Kind] = g.First
	}
	rows, err := p.pool.Query(ctx, `
		SELECT type, count(*) FILTER (WHERE status = 'succeeded'), count(*) FILTER (WHERE bad AND whose <> 'theirs'), count(*) FILTER (WHERE status = 'cancelled'),
		       count(*) FILTER (WHERE status = ANY ($2) AND started_at IS NULL AND extract(epoch FROM now() - submitted_at) * 1000 > ($3::jsonb->>type)::bigint),
		       COALESCE(percentile_disc(0.5) WITHIN GROUP (ORDER BY waited * 1000) FILTER (WHERE waited IS NOT NULL), 0)::bigint,
		       COALESCE(percentile_disc(0.9) WITHIN GROUP (ORDER BY waited * 1000) FILTER (WHERE waited IS NOT NULL), 0)::bigint
		  FROM (`+buildsSince("$1")+`) b
		 GROUP BY type ORDER BY type DESC`, since, stillLive, first)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (goal.Did, error) {
		var d goal.Did
		if err := row.Scan(&d.Kind, &d.Answered, &d.Broken, &d.Left, &d.Late, &d.FirstHalf, &d.FirstNine); err != nil {
			return d, err
		}
		d.Asked = d.Answered + d.Broken + d.Left + d.Late
		d.Judge(Goals)
		return d, nil
	})
}

// Goal is what is looked at for the alarm.
func (p *pgStore) Goal() goal.Service {
	words := func(what string) goal.Words {
		return goal.Words{
			Title: "The builds " + what + " miss their goal.", Asked: "were ordered", Got: "went well", Late: "they wait longer for a computer than the goal",
			First: "began", Guide: `docs/RUNBOOKS.md, "The builds miss their goal"`,
		}
	}
	return goal.Service{Alarm: "builds_miss_their_goal", Goals: Goals, Did: p.BuildsDid, Today: true,
		Words: map[string]goal.Words{"ios_build": words("for iPhones"), "android_build": words("for Android")}}
}
