package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

// Silent is a computer that is there and takes what phones send, and of which nothing comes back.
type Silent struct {
	ID     uuid.UUID
	Region string
}

// Exits says whether the VPN has computers through which it goes out, and whether they pass anything on.
type Exits struct {
	// Known are all that were ever there, Here those that a phone can get now, Last is when the last of all was heard of.
	Known, Here int
	Last        *time.Time
	Silent      []Silent
}

// asked: a phone that sends so many bytes has asked for something, and gets at least a sign of it. Those that connect to
// a computer without internet go away after a few seconds, so it is not much.
const asked = 4_000

// Exits looks at the newest hour, of this one and the one before, in which phones have sent something through a computer.
// Whoever sends large files gets back one byte for each fifty or hundred of his, so less than one for a thousand is nothing.
func (t *Traffic) Exits(ctx context.Context) (Exits, error) {
	var is Exits
	rows, err := t.pool.Query(ctx, `
		SELECT count(*), count(*) FILTER (WHERE status = $1 AND last_seen_at > now() - $2::interval), max(last_seen_at) FROM vpn_providers`,
		"healthy", ProviderStaleAfter)
	if err != nil {
		return is, err
	}
	if is, err = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (is Exits, err error) {
		return is, row.Scan(&is.Known, &is.Here, &is.Last)
	}); err != nil {
		return is, err
	}
	is.Silent, err = list[Silent](ctx, t.pool, `
		SELECT p.id, p.region FROM vpn_providers p
		CROSS JOIN LATERAL (
			SELECT bytes_in, bytes_out FROM vpn_traffic_hours
			WHERE provider_id = p.id AND hour >= date_trunc('hour', now()) - interval '1 hour' AND bytes_in >= $3
			ORDER BY hour DESC LIMIT 1
		) h
		WHERE p.status = $1 AND p.last_seen_at > now() - $2::interval AND h.bytes_out < h.bytes_in / 1000
		ORDER BY p.region, p.id`, "healthy", ProviderStaleAfter, asked)
	return is, err
}

// TellOfExits raises an alarm, once a day for each of the two, when the VPN has no computer to go out through and when
// some of them pass nothing on. A system in which there never was one is not in use yet.
func (t *Traffic) TellOfExits(ctx context.Context, raise goal.Raise) error {
	is, err := t.Exits(ctx)
	if err != nil {
		return err
	}
	const guide = ` What to do: docs/RUNBOOKS.md, "The VPN has no exit".`
	today := time.Now().UTC().Format(time.DateOnly)
	var errs []error
	if is.Known > 0 && is.Here == 0 {
		last := ""
		if is.Last != nil {
			last = " The last one was heard of at " + is.Last.UTC().Format("2006-01-02 15:04") + " UTC."
		}
		errs = append(errs, raise(ctx, "vpn_no_exit", today, "The VPN has no exit: no computer gives it, and nobody can connect."+last+guide))
	}
	if n := len(is.Silent); n > 0 {
		names := make([]string, 0, 10)
		for _, s := range is.Silent[:min(n, cap(names))] {
			names = append(names, s.Region+" ("+s.ID.String()+")")
		}
		if n > len(names) {
			names = append(names, "and others")
		}
		errs = append(errs, raise(ctx, "vpn_exits_silent", today, fmt.Sprintf(
			"Exits of the VPN carry nothing: phones send through %d of the %d computers that are there, and nothing comes back. They are: %s.%s",
			n, is.Here, strings.Join(names, ", "), guide)))
	}
	return errors.Join(errs...)
}
