package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Measured is what a computer has counted of one connection since its program was started.
type Measured struct {
	SessionID uuid.UUID
	BytesIn   int64
	BytesOut  int64
	// HandshakeAt is when the two sides last agreed on keys; nil while they never have.
	HandshakeAt *time.Time
}

// Traffic keeps what the computers have measured and answers the operator from it. It has reads of its own beside
// Store, so that a page of ours never slows down or changes the way a phone connects.
type Traffic struct{ pool *pgxpool.Pool }

func NewTraffic(pool *pgxpool.Pool) *Traffic { return &Traffic{pool: pool} }

// Add takes the counts of one run of a computer and returns how many of the connections were its own; the others are
// left out. The counts only grow (of each run the largest one stays), so a report may come twice or in the wrong order.
func (t *Traffic) Add(ctx context.Context, provider, run uuid.UUID, all []Measured) (int, error) {
	ids, in, out, shakes := make([]uuid.UUID, len(all)), make([]int64, len(all)), make([]int64, len(all)), make([]*time.Time, len(all))
	for i, m := range all {
		ids[i], in[i], out[i], shakes[i] = m.SessionID, m.BytesIn, m.BytesOut, m.HandshakeAt
	}
	kept := 0
	err := pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		// Two reports of one computer at the same time would both add the same difference to the hour.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 10))`, provider); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			WITH told AS (
				SELECT DISTINCT ON (x.id) x.id, x.bytes_in, x.bytes_out, x.shake
				FROM unnest($3::uuid[], $4::bigint[], $5::bigint[], $6::timestamptz[]) AS x(id, bytes_in, bytes_out, shake)
				JOIN vpn_sessions s ON s.id = x.id AND $1 IN (s.current_provider_id, s.primary_provider_id)
				ORDER BY x.id, x.bytes_in + x.bytes_out DESC
			), before AS (
				SELECT v.session_id, v.bytes_in, v.bytes_out FROM vpn_traffic v JOIN told ON told.id = v.session_id
				WHERE v.provider_id = $1 AND v.run = $2
			), kept AS (
				INSERT INTO vpn_traffic AS v (session_id, provider_id, run, bytes_in, bytes_out, handshake_at)
				SELECT id, $1, $2, bytes_in, bytes_out, shake FROM told
				ON CONFLICT (session_id, provider_id, run) DO UPDATE SET
					bytes_in = GREATEST(v.bytes_in, EXCLUDED.bytes_in),
					bytes_out = GREATEST(v.bytes_out, EXCLUDED.bytes_out),
					handshake_at = GREATEST(v.handshake_at, EXCLUDED.handshake_at),
					last_at = now()
				RETURNING session_id, bytes_in, bytes_out
			), hour AS (
				INSERT INTO vpn_traffic_hours AS h (hour, provider_id, bytes_in, bytes_out)
				SELECT date_trunc($7, now()), $1, COALESCE(sum(k.bytes_in - COALESCE(b.bytes_in, 0)), 0), COALESCE(sum(k.bytes_out - COALESCE(b.bytes_out, 0)), 0)
				FROM kept k LEFT JOIN before b USING (session_id)
				ON CONFLICT (hour, provider_id) DO UPDATE SET
					bytes_in = h.bytes_in + EXCLUDED.bytes_in, bytes_out = h.bytes_out + EXCLUDED.bytes_out
			)
			SELECT count(*) FROM kept`, provider, run, ids, in, out, shakes, "hour").Scan(&kept)
	})
	if err != nil {
		return 0, fmt.Errorf("add traffic: %w", err)
	}
	return kept, nil
}

// Machine is one computer that gives the VPN, as the operator sees it.
type Machine struct {
	ID       uuid.UUID  `json:"id"`
	Region   string     `json:"region"`
	Status   string     `json:"status"`
	Online   bool       `json:"online"`
	Since    time.Time  `json:"since"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
	// Open are the connections that nobody has ended; Active those of them that the computer has heard of in the last
	// three minutes. Active is nil while the computer does not measure.
	Open   int  `json:"open"`
	Active *int `json:"active,omitempty"`
	Day    int  `json:"connections_24h"`
	// What it has measured this month (UTC). Nil: it does not measure, which is something else than nothing.
	MonthIn  *int64 `json:"month_bytes_in,omitempty"`
	MonthOut *int64 `json:"month_bytes_out,omitempty"`
}

const open = `(s.terminated_at IS NULL AND (s.expires_at IS NULL OR s.expires_at > now()))`

// Machines are all computers that have ever given the VPN, those that are there first.
func (t *Traffic) Machines(ctx context.Context) ([]Machine, error) {
	return list[Machine](ctx, t.pool, `
		SELECT p.id, p.region, p.status, (p.status = $1 AND p.last_seen_at > now() - $2::interval) AS online,
		       p.created_at, p.last_seen_at,
		       (SELECT count(*) FROM vpn_sessions s WHERE s.current_provider_id = p.id AND `+open+`),
		       CASE WHEN h.hours > 0 THEN (SELECT count(DISTINCT v.session_id) FROM vpn_traffic v JOIN vpn_sessions s ON s.id = v.session_id
		             WHERE v.provider_id = p.id AND v.handshake_at > now() - $3::interval AND `+open+`) END,
		       (SELECT count(*) FROM vpn_sessions s WHERE s.current_provider_id = p.id AND s.created_at > now() - $4::interval),
		       h.bytes_in, h.bytes_out
		FROM vpn_providers p
		LEFT JOIN LATERAL (
			SELECT count(*) AS hours, sum(bytes_in)::bigint AS bytes_in, sum(bytes_out)::bigint AS bytes_out FROM vpn_traffic_hours
			WHERE provider_id = p.id AND hour >= date_trunc($5, now(), $6)
		) h ON true
		ORDER BY online DESC, p.region, p.created_at`,
		"healthy", ProviderStaleAfter, 3*time.Minute, 24*time.Hour, "month", "UTC")
}

// Connection is one connection of a customer to a computer. No key and no address of anybody is in it.
type Connection struct {
	ID       uuid.UUID  `json:"id"`
	Customer uuid.UUID  `json:"customer"`
	Machine  uuid.UUID  `json:"machine"`
	Region   string     `json:"region"`
	Began    time.Time  `json:"began"`
	Ended    *time.Time `json:"ended,omitempty"`
	Why      string     `json:"why,omitempty"`
	Open     bool       `json:"open"`
	// LastSeen is the last handshake that the computer has reported.
	LastSeen *time.Time `json:"last_seen,omitempty"`
	BytesIn  *int64     `json:"bytes_in,omitempty"`
	BytesOut *int64     `json:"bytes_out,omitempty"`
}

// Which narrows down Connections. The zero value is all of them, the newest first.
type Which struct {
	Customer, Machine *uuid.UUID
	OnlyOpen          bool
	Before            *time.Time
	Limit             int
}

func (t *Traffic) Connections(ctx context.Context, w Which) ([]Connection, error) {
	return list[Connection](ctx, t.pool, `
		SELECT s.id, s.customer_id, s.current_provider_id, s.region, s.created_at, s.terminated_at, COALESCE(s.exit_reason, $6),
		       `+open+`, v.handshake_at, v.bytes_in, v.bytes_out
		FROM vpn_sessions s
		LEFT JOIN LATERAL (
			SELECT max(handshake_at) AS handshake_at, sum(bytes_in)::bigint AS bytes_in, sum(bytes_out)::bigint AS bytes_out
			FROM vpn_traffic WHERE session_id = s.id
		) v ON true
		WHERE ($1::uuid IS NULL OR s.customer_id = $1) AND ($2::uuid IS NULL OR s.current_provider_id = $2)
		  AND (NOT $3 OR `+open+`) AND ($4::timestamptz IS NULL OR s.created_at < $4)
		ORDER BY s.created_at DESC, s.id LIMIT $5`,
		w.Customer, w.Machine, w.OnlyOpen, w.Before, w.Limit, "")
}

// Customer is who has used the VPN, by the number of the account.
type Customer struct {
	ID       uuid.UUID `json:"id"`
	Open     int       `json:"open"`
	Month    int       `json:"connections_month"`
	Last     time.Time `json:"last"`
	Regions  []string  `json:"regions"`
	MonthIn  *int64    `json:"month_bytes_in,omitempty"`
	MonthOut *int64    `json:"month_bytes_out,omitempty"`
}

// Customers are those with a connection this month, the newest first. What went through counts for the month in which
// the connection began, as it does for the limit of a free account.
func (t *Traffic) Customers(ctx context.Context, limit int) ([]Customer, error) {
	return list[Customer](ctx, t.pool, `
		SELECT s.customer_id, count(*) FILTER (WHERE `+open+`), count(*), max(s.created_at), array_agg(DISTINCT s.region ORDER BY s.region),
		       sum(v.bytes_in)::bigint, sum(v.bytes_out)::bigint
		FROM vpn_sessions s
		LEFT JOIN (SELECT session_id, sum(bytes_in) AS bytes_in, sum(bytes_out) AS bytes_out FROM vpn_traffic GROUP BY session_id) v ON v.session_id = s.id
		WHERE s.created_at >= date_trunc($1, now(), $2) OR `+open+`
		GROUP BY s.customer_id ORDER BY max(s.created_at) DESC LIMIT $3`, "month", "UTC", limit)
}

// Day is what one day (UTC) had in one region.
type Day struct {
	Day         time.Time `json:"day"`
	Region      string    `json:"region"`
	Connections int       `json:"connections"`
	Customers   int       `json:"customers"`
	BytesIn     int64     `json:"bytes_in"`
	BytesOut    int64     `json:"bytes_out"`
}

func (t *Traffic) Days(ctx context.Context, days int) ([]Day, error) {
	return list[Day](ctx, t.pool, `
		WITH since AS (SELECT date_trunc($1, now(), $2) - make_interval(days => $3 - 1) AS at),
		c AS (
			SELECT date_trunc($1, s.created_at, $2) AS day, s.region, count(*) AS connections, count(DISTINCT s.customer_id) AS customers
			FROM vpn_sessions s, since WHERE s.created_at >= since.at GROUP BY 1, 2
		), b AS (
			SELECT date_trunc($1, h.hour, $2) AS day, p.region, sum(h.bytes_in)::bigint AS bytes_in, sum(h.bytes_out)::bigint AS bytes_out
			FROM vpn_traffic_hours h JOIN vpn_providers p ON p.id = h.provider_id, since WHERE h.hour >= since.at GROUP BY 1, 2
		)
		SELECT day, region, COALESCE(connections, 0), COALESCE(customers, 0), COALESCE(bytes_in, 0), COALESCE(bytes_out, 0)
		FROM c FULL JOIN b USING (day, region) ORDER BY day, region`, "day", "UTC", days)
}

func list[T any](ctx context.Context, pool *pgxpool.Pool, query string, args ...any) ([]T, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if all == nil {
		all = []T{}
	}
	return all, err
}
