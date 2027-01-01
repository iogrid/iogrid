package store

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/network"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// staysAfter is how long a computer has had the same address before we call it a fixed one. Many homes keep theirs for a
// week or so.
const staysAfter = 14 * 24 * time.Hour

// addressSince is an address, and since when we know that the computer has it.
type addressSince struct {
	address string
	since   time.Time
}

// addressStays says whether a computer keeps its address. had is what it had in the time that we keep addresses for. A
// home over IPv6 counts by its network, and one that has IPv4 as well does not change when it uses the other one.
func addressStays(address string, seen time.Time, had []addressSince) string {
	now := server.Caller(address)
	if now == "" {
		return uplink.Unknown
	}
	var first time.Time
	for _, h := range had {
		before := server.Caller(h.address)
		if before == "" || six(before) != six(now) {
			continue
		}
		if before != now {
			return uplink.Changing
		}
		if first.IsZero() || h.since.Before(first) {
			first = h.since
		}
	}
	if first.IsZero() || seen.Sub(first) < staysAfter {
		return uplink.Unknown
	}
	return uplink.Fixed
}

// six reports whether a caller of server.Caller has an IPv6 address: that is a whole network then.
func six(caller string) bool {
	_, err := netip.ParsePrefix(caller)
	return err == nil
}

func (p *pgStore) Uplinks(ctx context.Context, providerIDs ...string) (map[string]uplink.Uplink, error) {
	out := make(map[string]uplink.Uplink, len(providerIDs))
	if len(providerIDs) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `
		SELECT v.id::text, COALESCE(v.asn, 0), COALESCE(host(v.public_ip), ''), v.last_seen_at,
		       COALESCE(host(a.address), ''), COALESCE(a.since, a.noted_at, v.last_seen_at)
		  FROM providers v LEFT JOIN provider_addresses a ON a.provider_id = v.id
		 WHERE v.id = ANY($1::text[]::uuid[])`, providerIDs)
	if err != nil {
		return nil, fmt.Errorf("the uplinks of computers: %w", err)
	}
	type computer struct {
		asn     int64
		address string
		seen    time.Time
		had     []addressSince
	}
	computers := map[string]*computer{}
	var id string
	var one computer
	var had addressSince
	if _, err := pgx.ForEachRow(rows, []any{&id, &one.asn, &one.address, &one.seen, &had.address, &had.since}, func() error {
		c, ok := computers[id]
		if !ok {
			c = &computer{asn: one.asn, address: one.address, seen: one.seen}
			computers[id] = c
		}
		c.had = append(c.had, had)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("the uplinks of computers: %w", err)
	}
	for id, c := range computers {
		out[id] = uplink.Uplink{Kind: network.Kind(uint32(c.asn)), Address: addressStays(c.address, c.seen, c.had)}
	}
	return out, nil
}
