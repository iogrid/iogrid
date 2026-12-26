package demos

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Gap is a time in which nobody could use a phone, because the line of its machine was broken. Its maker pays
// for a phone, and not for this time: see Away.
type Gap struct {
	From time.Time `json:"from"`
	// Until is nil as long as the machine is away.
	Until *time.Time `json:"until,omitempty"`
}

// Shown is from when to when whoever opened the phone with this order had it (builds.Phones): from its first picture, not from the
// hello of its device. Our program says hello before the phone in its machine starts, and that takes half a minute to two.
func (s *Service) Shown(ctx context.Context, order string) (from, until *time.Time, err error) {
	err = s.pool.QueryRow(ctx, `SELECT picture_at, ended_at FROM build_gateway_demos WHERE order_id = $1`, order).Scan(&from, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	return from, until, err
}

// Away is how much of the time between two moments the phone with this order had no line (builds.Phones). A gap
// without an end lasts until the second one, and where two of them lie over each other the time counts once.
func (s *Service) Away(ctx context.Context, order string, from, to time.Time) (time.Duration, error) {
	if !from.Before(to) {
		return 0, nil
	}
	var seconds float64
	err := s.pool.QueryRow(ctx, `
SELECT COALESCE(SUM(EXTRACT(EPOCH FROM upper(away) - lower(away))), 0)::float8
  FROM unnest((SELECT range_agg(tstzrange(GREATEST(g.lost_at, $2), LEAST(COALESCE(g.back_at, $3), $3)))
                 FROM build_gateway_demo_gaps g JOIN build_gateway_demos d ON d.id = g.demo_id
                WHERE d.order_id = $1 AND g.lost_at < $3 AND COALESCE(g.back_at, $3) > $2)) AS away`, order, from, to).Scan(&seconds)
	return time.Duration(seconds * float64(time.Second)), err
}

// writeGaps takes down what a pod of demo-gateway says. It says each gap until it has an answer, so the same one
// may come twice, also in one call: its beginning is its key.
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
SELECT $1, lost, CASE WHEN bool_and(back IS NOT NULL) THEN GREATEST(lost, max(back)) END
  FROM unnest($2::timestamptz[], $3::timestamptz[]) AS said (lost, back) GROUP BY lost
ON CONFLICT (demo_id, lost_at) DO UPDATE SET back_at = COALESCE(EXCLUDED.back_at, g.back_at)`, id, lost, back)
	return err
}

// lastSign is when the pod that has a phone, or had it, said so for the last time. $1 is the length of a lease.
const lastSign = `GREATEST(d.lease_until - $1::interval, d.device_at)`

// away opens a gap for a phone that no pod has any more: from the last sign of the pod that had it. Its machine is
// on its way to another one, or has no line at all.
func (s *Service) away(ctx context.Context, tx pgx.Tx, id string) error {
	return openGap(ctx, tx, lastSign, `d.id = $2`, s.limits.Lease, id)
}

// allAway does it for every such phone. It locks each row, or a pod that says in the same moment that it still has the
// phone would leave a gap behind that nobody closes.
func (s *Service) allAway(ctx context.Context) error {
	return openGap(ctx, s.pool, lastSign, `true FOR UPDATE OF d SKIP LOCKED`, s.limits.Lease)
}

// stillHere takes that gap back: the pod had the phone all the time and did not reach us, so it could not say so.
// What was really a gap meanwhile it says itself.
func (s *Service) stillHere(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `
DELETE FROM build_gateway_demo_gaps g USING build_gateway_demos d
 WHERE d.id = $2 AND g.demo_id = d.id AND g.back_at IS NULL AND g.lost_at = `+lastSign, s.limits.Lease, id)
	return err
}

// released opens one for a phone that its pod gives away in this moment.
func released(ctx context.Context, tx pgx.Tx, id string) error {
	return openGap(ctx, tx, `now() - $1::interval`, `d.id = $2`, time.Duration(0), id)
}

func openGap(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, from, which string, args ...any) error {
	_, err := db.Exec(ctx, `
INSERT INTO build_gateway_demo_gaps (demo_id, lost_at)
SELECT d.id, `+from+` FROM build_gateway_demos d
 WHERE d.status <> 'ended' AND d.again_key_sha256 IS NOT NULL AND d.lease_until <= now()
   AND NOT EXISTS (SELECT FROM build_gateway_demo_gaps g WHERE g.demo_id = d.id AND g.back_at IS NULL)
   AND `+which+`
ON CONFLICT DO NOTHING`, args...)
	return err
}

// gapSince is the beginning of the open gap of a demo, nil if there is none.
func gapSince(ctx context.Context, tx pgx.Tx, id string) (since *time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT min(lost_at) FROM build_gateway_demo_gaps WHERE demo_id = $1 AND back_at IS NULL`, id).Scan(&since)
	return since, err
}
