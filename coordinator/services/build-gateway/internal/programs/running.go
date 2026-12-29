package programs

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// RunningOn returns the copies of programs that run on these computers of an owner, the newest first. One that
// is still being fetched or started has no minutes, nor has one with a port that has not answered yet.
func (s *Service) RunningOn(ctx context.Context, owner string, computers []string) ([]builds.Running, error) {
	rows, err := s.pool.Query(ctx, `
SELECT `+programColumns+`, `+runColumns+` FROM program_runs r JOIN programs p ON p.id = r.program_id
 WHERE r.provider_id = ANY ($1) AND r.ended_at IS NULL ORDER BY r.created_at DESC, r.id`, computers)
	if err != nil {
		return nil, fmt.Errorf("programs: what runs there: %w", err)
	}
	now := s.now()
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (builds.Running, error) {
		var p program
		var r run
		if err := row.Scan(append(p.columns(), r.columns()...)...); err != nil {
			return builds.Running{}, err
		}
		r.OwnerID = owner // the run knows it only from its first minute on
		one := builds.Running{BuildID: r.ID, ProviderID: r.ProviderID, Program: true, Own: r.onOwnComputer(&p), Charged: credit.Amount(r.costs(&p, now))}
		if r.begins(&p) != nil {
			one.Minutes = startedMinutes(r.counts(&p, now))
		}
		return one, nil
	})
	if err != nil {
		return nil, fmt.Errorf("programs: what runs there: %w", err)
	}
	return out, nil
}
