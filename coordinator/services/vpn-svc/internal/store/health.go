package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Health says how the connections did that phones began in one span of time. Connected, Failed and Unknown are all of them.
type Health struct {
	Connected int `json:"connected"`
	// Failed: the computer waited for the phone, and the two never agreed on keys.
	Failed int `json:"failed"`
	// Unknown: the computer has said nothing about it, because it never heard of it or because it has gone.
	Unknown int `json:"unknown"`
	// Timed is of how many it is known how long the phone took. Half of them took no longer than Half, nine of ten no
	// longer than Nine, in milliseconds and right to about a second. Without any the two are not there.
	Timed int      `json:"timed"`
	Half  *float64 `json:"half_ms,omitempty"`
	Nine  *float64 `json:"nine_ms,omitempty"`
}

const (
	// tooYoung: a computer reports once a minute, so of a younger connection nobody can say yet how it did.
	tooYoung = 2 * time.Minute
	// keysLast is how long two sides use the same keys at least. The computer tells only of the last time that they
	// agreed: up to here after the begin of a connection that was the first time.
	keysLast = 2 * time.Minute
)

// Health looks at the connections of the last span, but for those that are too young.
func (t *Traffic) Health(ctx context.Context, span time.Duration) (Health, error) {
	rows, err := t.pool.Query(ctx, `
		SELECT count(*) FILTER (WHERE v.agreed), count(*) FILTER (WHERE v.reports > 0 AND NOT v.agreed), count(*) FILTER (WHERE v.reports = 0),
		       count(*) FILTER (WHERE s.wg_establish_time_ms > 0),
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY s.wg_establish_time_ms) FILTER (WHERE s.wg_establish_time_ms > 0),
		       percentile_cont(0.9) WITHIN GROUP (ORDER BY s.wg_establish_time_ms) FILTER (WHERE s.wg_establish_time_ms > 0)
		FROM vpn_sessions s
		CROSS JOIN LATERAL (
			-- A phone can keep its key: an agreement from before the connection is not one of this connection.
			SELECT count(*) AS reports, COALESCE(bool_or(handshake_at >= s.created_at), false) AS agreed FROM vpn_traffic WHERE session_id = s.id
		) v
		WHERE s.created_at >= now() - $1::interval AND s.created_at < now() - $2::interval`, span, tooYoung)
	if err != nil {
		return Health{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Health])
}

// noteTimes writes down how long the phones took until the two sides agreed on keys, once for each connection. It comes
// before the report itself is added: only then can it be seen whether an earlier one had an agreement. A connection that
// somebody else is changing at this moment is left out rather than waited for, the next report has it again.
func noteTimes(ctx context.Context, tx pgx.Tx, provider uuid.UUID, ids []uuid.UUID, shakes []*time.Time) error {
	_, err := tx.Exec(ctx, `
		WITH first AS (
			SELECT s.id, x.shake - s.created_at AS took
			FROM unnest($2::uuid[], $3::timestamptz[]) AS x(id, shake)
			JOIN vpn_sessions s ON s.id = x.id AND $1 IN (s.current_provider_id, s.primary_provider_id)
			WHERE COALESCE(s.wg_establish_time_ms, 0) = 0 AND x.shake >= s.created_at
			  AND (x.shake < s.created_at + $4::interval OR (
			       SELECT count(*) > 0 AND count(*) FILTER (WHERE v.handshake_at >= s.created_at) = 0 FROM vpn_traffic v WHERE v.session_id = s.id))
			FOR UPDATE OF s SKIP LOCKED
		)
		UPDATE vpn_sessions s SET wg_establish_time_ms = GREATEST(1, LEAST(extract(epoch FROM first.took) * 1000, 2147483647))::int
		FROM first WHERE s.id = first.id`, provider, ids, shakes, keysLast)
	return err
}
