package demos

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Gap is a time in which nobody could use a phone, because the line of its machine was broken. Its maker pays
// for a phone, and not for this time. Here it is only written down: whoever counts the minutes of a demo
// leaves out what lies between lost_at and back_at of its rows in build_gateway_demo_gaps.
type Gap struct {
	From time.Time `json:"from"`
	// Until is nil as long as the machine is away.
	Until *time.Time `json:"until,omitempty"`
}

// writeGaps takes down what a pod of demo-gateway says. It says each gap until it has an answer, so the same one
// may come twice: its beginning is its key.
func writeGaps(ctx context.Context, tx pgx.Tx, id string, gaps []Gap) error {
	if len(gaps) == 0 {
		return nil
	}
	lost, back := make([]time.Time, len(gaps)), make([]*time.Time, len(gaps))
	for i, g := range gaps {
		lost[i], back[i] = g.From, g.Until
	}
	_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_demo_gaps AS g (demo_id, lost_at, back_at)
SELECT $1, lost, CASE WHEN back IS NOT NULL THEN GREATEST(lost, back) END FROM unnest($2::timestamptz[], $3::timestamptz[]) AS said (lost, back)
ON CONFLICT (demo_id, lost_at) DO UPDATE SET back_at = COALESCE(EXCLUDED.back_at, g.back_at)`, id, lost, back)
	return err
}

// away opens a gap for a phone that no pod has any more: from the last sign of the pod that had it. Its machine is
// on its way to another one, or has no line at all.
func (s *Service) away(ctx context.Context, tx pgx.Tx, id string) error {
	return openGap(ctx, tx, id, `GREATEST(d.lease_until - $2::interval, d.device_at)`, s.limits.Lease)
}

// released opens one for a phone that its pod gives away in this moment.
func released(ctx context.Context, tx pgx.Tx, id string) error {
	return openGap(ctx, tx, id, `now() - $2::interval`, 0)
}

func openGap(ctx context.Context, tx pgx.Tx, id, from string, lease time.Duration) error {
	_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_demo_gaps (demo_id, lost_at)
SELECT d.id, `+from+` FROM build_gateway_demos d
 WHERE d.id = $1 AND d.status <> 'ended' AND d.again_key_sha256 IS NOT NULL AND d.lease_until <= now()
   AND NOT EXISTS (SELECT FROM build_gateway_demo_gaps g WHERE g.demo_id = d.id AND g.back_at IS NULL)
ON CONFLICT DO NOTHING`, id, lease)
	return err
}

// gapSince is the beginning of the open gap of a demo, nil if there is none.
func gapSince(ctx context.Context, tx pgx.Tx, id string) (since *time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT min(lost_at) FROM build_gateway_demo_gaps WHERE demo_id = $1 AND back_at IS NULL`, id).Scan(&since)
	return since, err
}
