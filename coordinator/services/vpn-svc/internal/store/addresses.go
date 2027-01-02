package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// When a connection is dead. A device that vanishes never says so, but its exit does: once a minute it tells of every
// connection that is in its tunnel, and when the two sides last shook hands. While anything passes they do so every two
// minutes, and each of our apps sends a sign of life every 25 seconds.
const (
	// exitTells: an exit that has reported since then knows its connections. Of any other one nobody can say.
	exitTells = 5 * time.Minute
	// untoldAfter is how long an exit that reports has not told of a connection that is not in its tunnel any more, as
	// after a new start of its program. A new connection has as long to shake hands.
	untoldAfter = 30 * time.Minute
	// unshakenAfter is long enough for a device that sleeps. One that wakes later asks for a new connection by itself.
	unshakenAfter = 6 * time.Hour
)

// heldAddresses is the beginning of a query about the exits $1 with the networks $2: "held" has a row for each address
// that a connection holds there, and "dead" those that a new connection may take, with the time since when they are.
//
// An exit tells of a key, as the newest connection that has it, and a key is no secret: so the signs of life of one count
// for all with the same key. An address that two hold is nobody's to take (two exits can have the same network). Nobody is
// told of a connection that has moved to another exit, of one with mostRuns, or of any while the exit is silent: those keep
// their address until InnerIPReclaimAfter.
const heldAddresses = `WITH exits AS (
		SELECT e.id, e.network::inet AS network, EXISTS (
			SELECT FROM vpn_traffic_hours h
			WHERE h.provider_id = e.id AND h.hour > now() - interval '2 hours' AND h.last_at > now() - $3::interval
		) AS tells
		FROM unnest($1::uuid[], $2::text[]) AS e(id, network)
	), held AS (
		SELECT e.id AS exit_id, s.id, s.inner_ip, s.expires_at, e.tells AND s.current_provider_id = e.id AND t.runs < $7 AS is_told,
		       GREATEST(s.created_at, s.last_activity_at) AS begun,
		       max(t.told) OVER same_key AS told, max(t.shaken) OVER same_key AS shaken,
		       count(*) OVER (PARTITION BY e.id, s.inner_ip) AS holders
		FROM exits e
		JOIN vpn_sessions s ON s.terminated_at IS NULL AND s.inner_ip << e.network AND e.id IN (s.current_provider_id, s.primary_provider_id)
		LEFT JOIN LATERAL (
			SELECT max(last_at) AS told, max(handshake_at) AS shaken, count(*) AS runs FROM vpn_traffic WHERE session_id = s.id AND provider_id = e.id
		) t ON true
		WINDOW same_key AS (PARTITION BY e.id, s.customer_wg_public_key)
	), dead AS (
		SELECT exit_id, id, CASE WHEN is_told THEN COALESCE(shaken, begun) ELSE expires_at END AS since
		FROM held
		WHERE holders = 1 AND CASE
			WHEN is_told THEN begun < now() - $4::interval
			     AND (COALESCE(told, '-infinity') < now() - $4::interval OR COALESCE(shaken, '-infinity') < now() - $5::interval)
			ELSE expires_at < now() - $6::interval END
	)`

// of are the values of heldAddresses, and what the rest of the query needs.
func of(exits []uuid.UUID, rest ...any) []any {
	networks := make([]string, len(exits))
	for i, id := range exits {
		networks[i] = innerIPPrefix(id) + "0/24"
	}
	return append([]any{exits, networks, exitTells, untoldAfter, unshakenAfter, InnerIPReclaimAfter, mostRuns}, rest...)
}

// Left is how many more connections an exit can take: the addresses that are free, and those of dead connections.
type Left struct {
	ID        uuid.UUID
	Region    string
	Addresses int
}

// AddressesLeft says it of every exit that a phone can get now.
func (t *Traffic) AddressesLeft(ctx context.Context) ([]Left, error) {
	rows, err := t.pool.Query(ctx, `SELECT id FROM vpn_providers WHERE status = $1 AND last_seen_at > now() - $2::interval`, "healthy", ProviderStaleAfter)
	if err != nil {
		return nil, fmt.Errorf("the exits that are there: %w", err)
	}
	exits, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("the exits that are there: %w", err)
	}
	all, err := list[Left](ctx, t.pool, heldAddresses+`
		SELECT p.id, p.region, $8::bigint - count(DISTINCT held.inner_ip) + count(dead.id)
		FROM vpn_providers p
		JOIN exits USING (id)
		LEFT JOIN held ON held.exit_id = p.id
		LEFT JOIN dead ON dead.exit_id = held.exit_id AND dead.id = held.id
		GROUP BY p.id, p.region ORDER BY p.region, p.id`, of(exits, innerIPLastY-innerIPFirstY+1)...)
	if err != nil {
		return nil, fmt.Errorf("the addresses that are left: %w", err)
	}
	return all, nil
}
