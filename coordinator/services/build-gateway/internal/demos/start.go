package demos

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// State is a demo as its visitor sees it. It is also what demo-gateway passes on.
type State struct {
	State Status `json:"state"`
	App   string `json:"app"`
	// Reason is there once it has ended.
	Reason Reason `json:"reason,omitempty"`
	// Place is 1 for the one that is next. Machine: it is his turn, and he waits for a Mac.
	Place   int  `json:"place,omitempty"`
	Machine bool `json:"machine,omitempty"`
	// Waited is how long ago he pressed "Start".
	Waited int `json:"waited_seconds"`
	// Typical is the middle of what the last starts took, from the order to the picture,
	// and OfStarts how many those are. Without any there is no number.
	Typical  int `json:"typical_start_seconds,omitempty"`
	OfStarts int `json:"typical_of_starts,omitempty"`
	// Left is how long a running demo still lasts.
	Left int `json:"left_seconds,omitempty"`
}

// Started is the answer to a visitor who has pressed "Start".
type Started struct {
	ID        string `json:"id"`
	ViewerKey string `json:"viewer_key"`
	State
}

// Start begins a demo for whoever has the reference of a link. address is where he comes
// from.
func (s *Service) Start(ctx context.Context, reference, address string) (*Started, error) {
	if !s.on {
		return nil, ErrOff
	}
	if !isKey(reference) {
		return nil, ErrNoLink
	}
	d := &Started{ID: newID()}
	var viewer []byte
	d.ViewerKey, viewer = newKey()
	err := s.oneAtATime(ctx, func(tx pgx.Tx) error {
		var link, workspace string
		var live bool
		var left, open int
		err := tx.QueryRow(ctx, `
SELECT id, workspace_id, app, ended_at IS NULL AND expires_at > now(), starts_left,
       (SELECT count(*) FROM build_gateway_demos d WHERE d.link_id = l.id AND d.status <> 'ended')
  FROM build_gateway_demo_links l WHERE reference_sha256 = $1 FOR UPDATE`, hashOf(reference)).Scan(&link, &workspace, &d.App, &live, &left, &open)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNoLink
		case err != nil:
			return err
		case !live:
			return ErrLinkExpired
		case open > 0:
			return ErrRunning
		case left == 0:
			return ErrLinkUsedUp
		}
		today, both, err := s.hashAddress(ctx, tx, address)
		if err != nil {
			return err
		}
		if err := s.room(ctx, tx, workspace, both); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE build_gateway_demo_links SET starts_left = starts_left - 1 WHERE id = $1`, link); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
INSERT INTO build_gateway_demos (id, link_id, workspace_id, viewer_key_sha256, address) VALUES ($1, $2, $3, $4, $5)`,
			d.ID, link, workspace, viewer, today)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("demo started", slog.String("demo_id", d.ID))
	st, err := s.state(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	d.State = *st
	return d, nil
}

// room counts what is open and what was started in the last day. The order of the checks
// is that of who can do something about it.
func (s *Service) room(ctx context.Context, tx pgx.Tx, workspace string, addresses []string) error {
	var all, openSpace, daySpace, openAddress, dayAddress int
	if err := tx.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE status <> 'ended'),
       count(*) FILTER (WHERE status <> 'ended' AND workspace_id = $1),
       count(*) FILTER (WHERE workspace_id = $1),
       count(*) FILTER (WHERE status <> 'ended' AND address = ANY($2)),
       count(*) FILTER (WHERE address = ANY($2))
  FROM build_gateway_demos WHERE created_at > now() - interval '1 day'`, workspace, addresses).Scan(&all, &openSpace, &daySpace, &openAddress, &dayAddress); err != nil {
		return err
	}
	switch l := s.limits; {
	case l.OpenPerAddress > 0 && openAddress >= l.OpenPerAddress, l.DayPerAddress > 0 && dayAddress >= l.DayPerAddress:
		return ErrAddress
	case openSpace >= l.OpenPerSpace, daySpace >= l.DayPerSpace:
		return ErrWorkspace
	case all >= l.Open:
		return ErrBusy
	}
	return nil
}

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

// visitor returns what counts as one visitor: an IPv4 address, or the /64 of an IPv6 one,
// which one household has. ok is false for an address that no visitor has, but a proxy or
// a node of ours: all of them would look alike, and one could shut out the others.
func visitor(address string) (string, bool) {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return "", false
	}
	ip = ip.Unmap().WithZone("")
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || carrierNAT.Contains(ip) {
		return "", false
	}
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.String(), true
	}
	return ip.String(), true
}

// hashAddress returns the address as it is stored today, and as it is stored today or was
// yesterday. Both are empty if it is not known: then no limit per address applies.
func (s *Service) hashAddress(ctx context.Context, tx pgx.Tx, address string) (today string, both []string, err error) {
	who, ok := visitor(address)
	if !ok {
		if now := time.Now().Unix(); now-s.warned.Load() > 3600 {
			s.warned.Store(now)
			s.log.Warn("the address of a visitor is not known, so no limit per address applies; does the entry pass X-Forwarded-For on, and is TRUSTED_PROXY_HOPS right?")
		}
		return "", nil, nil
	}
	var fresh [32]byte
	_, _ = rand.Read(fresh[:])
	if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_demo_days (day, key) VALUES ((now() AT TIME ZONE 'utc')::date, $1) ON CONFLICT DO NOTHING`, fresh[:]); err != nil {
		return "", nil, err
	}
	rows, err := tx.Query(ctx, `
SELECT key FROM build_gateway_demo_days WHERE day >= (now() AT TIME ZONE 'utc')::date - 1 ORDER BY day DESC`)
	if err != nil {
		return "", nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return "", nil, err
	}
	for _, k := range keys {
		mac := hmac.New(sha256.New, k)
		mac.Write([]byte(who))
		both = append(both, hex.EncodeToString(mac.Sum(nil)))
	}
	return both[0], both, nil
}

// StateFor answers a visitor who shows the key of his demo.
func (s *Service) StateFor(ctx context.Context, id, viewerKey string) (*State, error) {
	if !isKey(viewerKey) {
		return nil, ErrNoDemo
	}
	var known bool
	err := s.pool.QueryRow(ctx, `SELECT TRUE FROM build_gateway_demos WHERE id = $1 AND viewer_key_sha256 = $2`, id, hashOf(viewerKey)).Scan(&known)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoDemo
	}
	if err != nil {
		return nil, err
	}
	return s.state(ctx, id)
}

func (s *Service) state(ctx context.Context, id string) (*State, error) {
	return s.stateIn(ctx, s.pool, id)
}

// querier is a pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var (
	_ querier = (*pgxpool.Pool)(nil)
	_ querier = (pgx.Tx)(nil)
)

func (s *Service) stateIn(ctx context.Context, q querier, id string) (*State, error) {
	st := &State{}
	var ordered bool
	var orderPlace, before, left int
	err := q.QueryRow(ctx, `
SELECT d.status, d.reason, l.app, d.ordered_at IS NOT NULL, d.order_place,
       (SELECT count(*) FROM build_gateway_demos o WHERE o.status <> 'ended' AND (o.created_at, o.id) < (d.created_at, d.id)),
       extract(epoch FROM COALESCE(d.picture_at, d.ended_at, now()) - d.created_at)::int,
       COALESCE(extract(epoch FROM d.picture_at + $2::interval - now())::int, 0)
  FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id WHERE d.id = $1`, id, s.limits.Run).
		Scan(&st.State, &st.Reason, &st.App, &ordered, &orderPlace, &before, &st.Waited, &left)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoDemo
	}
	if err != nil {
		return nil, err
	}
	switch st.State {
	case Ended:
		return st, nil
	case Running:
		st.Left = max(left, 0)
		return st, nil
	case Waiting:
		if st.Machine = ordered; ordered {
			st.Place = max(orderPlace, 1)
		} else {
			st.Place = before + 1
		}
	}
	err = q.QueryRow(ctx, `
SELECT count(*), COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM picture_at - ordered_at)), 0)::int
  FROM (SELECT picture_at, ordered_at FROM build_gateway_demos
         WHERE picture_at IS NOT NULL AND ordered_at IS NOT NULL ORDER BY picture_at DESC LIMIT 20) t`).Scan(&st.OfStarts, &st.Typical)
	return st, err
}
