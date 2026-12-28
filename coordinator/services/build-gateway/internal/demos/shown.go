package demos

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Shown is a link with what has become of it, for the people of its workspace. It has no URL: nobody can say that a second time.
type Shown struct {
	Link
	// Over says why it starts no phone any more: app_does_not_start, link_expired or link_used_up. Empty: it works.
	Over string `json:"over,omitempty"`
	// Visits is how often it has shown the app, as far as that is kept, see Limits.KeepStatistics.
	Visits int `json:"visits"`
	// Open is the phone that it has started and that has not ended: one at a time.
	Open *Visit `json:"open,omitempty"`
	// Orders are those of its Visits.
	Orders []string `json:"-"`
}

// Visit is a phone that a link has started.
type Visit struct {
	ID string `json:"id"`
	// Since is when it showed its first picture. Not there: it still starts, and costs nothing.
	Since *time.Time `json:"since,omitempty"`
}

// overFor is how long a link stays on the list that has ended by itself.
const overFor = 7 * 24 * time.Hour

// ShownBy returns the links of a workspace, those that work first and then the newest. One that its maker has ended is not among
// them, and one that has ended by itself is for overFor longer. A phone that still runs keeps its link there: it costs something.
func (s *Service) ShownBy(ctx context.Context, workspaceID string) ([]Shown, error) {
	rows, err := s.pool.Query(ctx, `
SELECT l.id, l.build_id, l.artifact, l.app, l.platform, l.size, l.created_at, l.expires_at, l.starts_left, l.idle_seconds, l.max_minutes, l.ended_at, l.ended_why,
       CASE WHEN l.ended_at IS NOT NULL THEN l.ended_why WHEN l.expires_at <= now() THEN $3 WHEN l.starts_left = 0 THEN $4 ELSE '' END,
       count(*) FILTER (WHERE d.picture_at IS NOT NULL),
       COALESCE(array_agg(d.order_id) FILTER (WHERE d.picture_at IS NOT NULL AND d.order_id IS NOT NULL), '{}'),
       max(d.id) FILTER (WHERE d.status <> 'ended'), max(d.picture_at) FILTER (WHERE d.status <> 'ended')
  FROM build_gateway_demo_links l LEFT JOIN build_gateway_demos d ON d.link_id = l.id
 WHERE l.workspace_id = $1 AND NOT l.owned
 GROUP BY l.id
HAVING count(*) FILTER (WHERE d.status <> 'ended') > 0
    OR (l.ended_at IS NULL OR l.ended_why <> '') AND LEAST(l.ended_at, l.expires_at) > now() - $2::interval
 ORDER BY l.ended_at IS NOT NULL OR l.expires_at <= now() OR l.starts_left = 0, l.created_at DESC, l.id LIMIT 200`, workspaceID, overFor, ErrLinkExpired.Code, ErrLinkUsedUp.Code)
	if err != nil {
		return nil, err
	}
	links, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (l Shown, err error) {
		var expires time.Time
		var starts int
		var open *string
		var since *time.Time
		err = row.Scan(&l.ID, &l.BuildID, &l.Artifact, &l.App, &l.Platform, &l.Size, &l.CreatedAt, &expires, &starts, &l.IdleSeconds, &l.MaxMinutes, &l.EndedAt, &l.EndedWhy,
			&l.Over, &l.Visits, &l.Orders, &open, &since)
		l.setLimits(expires, starts)
		l.Size = l.Size.OfLink(l.Platform)
		if open != nil {
			l.Open = &Visit{ID: *open, Since: since}
		}
		return l, err
	})
	if links == nil {
		links = []Shown{}
	}
	return links, err
}

// CountsFor is how long a visit is counted after its end.
func (s *Service) CountsFor() time.Duration { return s.limits.KeepStatistics }

// EndShown is EndLink for somebody who knows only the link.
func (s *Service) EndShown(ctx context.Context, workspaceID, id string) error {
	var build string
	err := s.pool.QueryRow(ctx, `
SELECT build_id FROM build_gateway_demo_links WHERE id = $1 AND workspace_id = $2 AND NOT owned`, id, workspaceID).Scan(&build)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoLink
	}
	if err != nil {
		return err
	}
	return s.EndLink(ctx, workspaceID, build, id)
}

// EndVisit ends one phone that a link has started, and leaves the link alone. Ending it again changes nothing.
func (s *Service) EndVisit(ctx context.Context, workspaceID, link, visit string) error {
	var its bool
	if err := s.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
                WHERE d.id = $1 AND l.id = $2 AND l.workspace_id = $3 AND NOT l.owned)`, visit, link, workspaceID).Scan(&its); err != nil {
		return err
	}
	if !its {
		return ErrNoDemo
	}
	return s.end(ctx, visit, EndedByMaker)
}
