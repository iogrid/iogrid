package store

import (
	"context"
	"errors"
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

// Traffic keeps what the computers have measured and answers the operator from it. Only the computer itself measures, so
// a dishonest one can say wrong numbers about its own connections: nothing that costs may hang on them alone. The free
// share of a customer does (SumCustomerBytesThisMonth), and so does what a signed-in device pays (ToCharge): such a
// computer can use up either for whom it serves, no faster than a line carries, and gains nothing from it.
//
// Give it a small pool of its own. The phones connect through the pool of Store, and neither a page of ours nor a
// computer that reports without end may take their places in it.
type Traffic struct{ pool *pgxpool.Pool }

// TrafficConns is how large that pool is.
const TrafficConns = 3

// ErrReporting says that another report of the same computer is being added. Nothing is lost: the counts only grow, and
// the next report has them.
var ErrReporting = errors.New("another report of this computer is being added")

// mostRuns is how often the program of a computer can start anew during one connection. A report of one more run is left out.
const mostRuns = 100

// aLine is what a line of 1 Gbit/s carries in a second, both directions together.
const aLine = 1_000_000_000 / 8

// Added is what has become of a report.
type Added struct {
	Kept int // how many of the connections were the computer's own; the others are left out
	// Above is how many bytes were told and not taken, because no line carries them in the time that there was.
	// NewAbove is how many connections have that for the first time.
	Above    int64
	NewAbove int
}

// total sums up a column. No sum of what computers say, however wrong, may be too large for the page that shows it: it
// ends at 9 PB, which a browser still counts exactly. A sum of nothing stays nothing: not measured.
func total(column string) string {
	return "CASE WHEN sum(" + column + ") IS NOT NULL THEN LEAST(sum(" + column + "), 9000000000000000)::bigint END"
}

func NewTraffic(pool *pgxpool.Pool) *Traffic { return &Traffic{pool: pool} }

// Add takes the counts of one run of a computer. They only grow (of each run the largest one stays), so a report may come
// twice or in the wrong order. A connection grows by no more than aLine in the time since its last count, whichever
// computer that came from, or since its beginning, and not at all for the time after its end: a guest pays by these counts.
// What is above is never taken later, for the next count is compared with what was told.
func (t *Traffic) Add(ctx context.Context, provider, run uuid.UUID, all []Measured) (Added, error) {
	ids, in, out, shakes := make([]uuid.UUID, len(all)), make([]int64, len(all)), make([]int64, len(all)), make([]*time.Time, len(all))
	for i, m := range all {
		ids[i], in[i], out[i], shakes[i] = m.SessionID, m.BytesIn, m.BytesOut, m.HandshakeAt
	}
	var added Added
	err := pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		// Two reports of one computer at the same time would both add the same difference to the hour.
		// The second one does not wait: it would keep a connection to the database busy.
		var free bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1::text, 10))`, provider).Scan(&free); err != nil {
			return err
		}
		if !free {
			return ErrReporting
		}
		if err := noteTimes(ctx, tx, provider, ids, shakes); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			WITH told AS (
				SELECT DISTINCT ON (x.id) x.id, x.bytes_in, x.bytes_out, x.shake, GREATEST($9 * EXTRACT(EPOCH FROM
				       LEAST(now(), s.terminated_at, s.expires_at) - GREATEST(s.created_at, (SELECT max(v.last_at) FROM vpn_traffic v WHERE v.session_id = x.id))), 0) AS room
				FROM unnest($3::uuid[], $4::bigint[], $5::bigint[], $6::timestamptz[]) AS x(id, bytes_in, bytes_out, shake)
				JOIN vpn_sessions s ON s.id = x.id AND $1 IN (s.current_provider_id, s.primary_provider_id)
				WHERE EXISTS (SELECT FROM vpn_traffic v WHERE v.session_id = x.id AND v.provider_id = $1 AND v.run = $2)
				   OR (SELECT count(*) FROM vpn_traffic v WHERE v.session_id = x.id AND v.provider_id = $1) < $8
				ORDER BY x.id, x.bytes_in + x.bytes_out DESC
			), grown AS (
				SELECT told.*, COALESCE(v.bytes_in, 0) AS had_in, COALESCE(v.bytes_out, 0) AS had_out,
				       GREATEST(told.bytes_in - GREATEST(v.told_in, v.bytes_in, 0), 0)::numeric AS new_in,
				       GREATEST(told.bytes_out - GREATEST(v.told_out, v.bytes_out, 0), 0)::numeric AS new_out
				FROM told LEFT JOIN vpn_traffic v ON v.session_id = told.id AND v.provider_id = $1 AND v.run = $2
			), fits AS (
				SELECT *, CASE WHEN new_in + new_out > room THEN floor(new_in * room / (new_in + new_out)) ELSE new_in END::bigint AS take_in,
				          CASE WHEN new_in + new_out > room THEN floor(new_out * room / (new_in + new_out)) ELSE new_out END::bigint AS take_out
				FROM grown
			), kept AS (
				INSERT INTO vpn_traffic AS v (session_id, provider_id, run, bytes_in, bytes_out, told_in, told_out, handshake_at)
				SELECT id, $1, $2, had_in + take_in, had_out + take_out, bytes_in, bytes_out, shake FROM fits
				ON CONFLICT (session_id, provider_id, run) DO UPDATE SET
					bytes_in = GREATEST(v.bytes_in, EXCLUDED.bytes_in),
					bytes_out = GREATEST(v.bytes_out, EXCLUDED.bytes_out),
					told_in = GREATEST(v.told_in, EXCLUDED.told_in),
					told_out = GREATEST(v.told_out, EXCLUDED.told_out),
					handshake_at = GREATEST(v.handshake_at, EXCLUDED.handshake_at),
					last_at = now()
			), hour AS (
				INSERT INTO vpn_traffic_hours AS h (hour, provider_id, bytes_in, bytes_out, last_at)
				SELECT date_trunc($7, now()), $1, COALESCE(sum(take_in), 0), COALESCE(sum(take_out), 0), now() FROM fits
				ON CONFLICT (hour, provider_id) DO UPDATE SET
					bytes_in = h.bytes_in + EXCLUDED.bytes_in, bytes_out = h.bytes_out + EXCLUDED.bytes_out, last_at = now()
			)
			SELECT count(*), COALESCE(sum(new_in + new_out - take_in - take_out), 0)::bigint,
			       count(*) FILTER (WHERE new_in + new_out > take_in + take_out AND NOT EXISTS (
			           SELECT FROM vpn_traffic v WHERE v.session_id = fits.id AND (v.told_in > v.bytes_in OR v.told_out > v.bytes_out)))
			FROM fits`, provider, run, ids, in, out, shakes, "hour", mostRuns, int64(aLine)).Scan(&added.Kept, &added.Above, &added.NewAbove)
	})
	if err != nil {
		return Added{}, fmt.Errorf("add traffic: %w", err)
	}
	return added, nil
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
			SELECT count(*) AS hours, `+total("bytes_in")+` AS bytes_in, `+total("bytes_out")+` AS bytes_out FROM vpn_traffic_hours
			WHERE provider_id = p.id AND hour >= date_trunc($5, now(), $6)
		) h ON true
		ORDER BY online DESC, p.region, p.created_at`,
		"healthy", ProviderStaleAfter, 3*time.Minute, 24*time.Hour, "month", "UTC")
}

// Connection is one connection of a customer to a computer. No key and no address of anybody is in it. Customer is
// missing where the connection no longer says whose it was (Forget).
type Connection struct {
	ID       uuid.UUID  `json:"id"`
	Customer *uuid.UUID `json:"customer,omitempty"`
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
	// Before is when a connection began at the latest, Since leaves out those that had ended by then. With Since, a
	// computer has also those that another one took over from it later.
	Before, Since *time.Time
	Limit         int
}

func (t *Traffic) Connections(ctx context.Context, w Which) ([]Connection, error) {
	return list[Connection](ctx, t.pool, `
		SELECT s.id, CASE WHEN s.forgotten_at IS NULL THEN s.customer_id END, s.current_provider_id, s.region, s.created_at, s.terminated_at, COALESCE(s.exit_reason, $6),
		       `+open+`, v.handshake_at, v.bytes_in, v.bytes_out
		FROM vpn_sessions s
		LEFT JOIN LATERAL (
			SELECT max(handshake_at) AS handshake_at, `+total("bytes_in")+` AS bytes_in, `+total("bytes_out")+` AS bytes_out
			FROM vpn_traffic WHERE session_id = s.id
		) v ON true
		WHERE ($1::uuid IS NULL OR s.customer_id = $1)
		  AND ($2::uuid IS NULL OR s.current_provider_id = $2 OR ($7::timestamptz IS NOT NULL AND (s.primary_provider_id = $2
		       OR EXISTS (SELECT FROM vpn_traffic m WHERE m.session_id = s.id AND m.provider_id = $2))))
		  AND (NOT $3 OR `+open+`) AND ($4::timestamptz IS NULL OR s.created_at < $4)
		  AND ($7::timestamptz IS NULL OR COALESCE(LEAST(s.terminated_at, s.expires_at) >= $7, true))
		ORDER BY s.created_at DESC, s.id LIMIT $5`,
		w.Customer, w.Machine, w.OnlyOpen, w.Before, w.Limit, "", w.Since)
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
		       `+total("v.bytes_in")+`, `+total("v.bytes_out")+`
		FROM vpn_sessions s
		LEFT JOIN LATERAL (SELECT sum(bytes_in) AS bytes_in, sum(bytes_out) AS bytes_out FROM vpn_traffic WHERE session_id = s.id) v ON true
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
			SELECT date_trunc($1, h.hour, $2) AS day, p.region, `+total("h.bytes_in")+` AS bytes_in, `+total("h.bytes_out")+` AS bytes_out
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
