package demos

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

const (
	// payAtOnce phones are looked at together, so that a billing-svc that hangs costs a round
	// the time of one question for every eight of them.
	payAtOnce = 8
	// lastMinute is how long before the end that the maker of the link has set his visitor hears
	// of it. That the credit runs out he hears as soon as it is known, see builds.Quota.
	lastMinute = time.Minute
	// toEnd is what the end itself may take: a phone that may cost its maker ten minutes must not
	// begin the eleventh while its machine stops.
	toEnd = 10 * time.Second
)

// pay lets every phone go on for as long as its owner can pay for it, and as the maker of its link
// wants it. It ends the others, and takes down when one will end, for the visitor. A question to
// billing-svc is rare: a phone is paid some minutes ahead.
func (s *Service) pay(ctx context.Context) error {
	type phone struct {
		ID, Workspace, Order string
		EndsAt               *time.Time
		EndsWhy              Reason
		MaxMinutes           *int
		PictureAt            *time.Time
	}
	// Nobody writes down that a phone is away while no pod of demo-gateway runs, and those minutes would bring its
	// end nearer. After a time without us or the database each pod first gets the time to say that it is there.
	settled := s.awake(time.Now()) >= s.limits.settle
	if settled {
		if err := s.allAway(ctx); err != nil {
			s.sleeps()
			return err
		}
	}
	// Until then a phone without a pod is left out: nobody has written down how long it was away, and what a slice has
	// charged stays charged.
	rows, err := s.pool.Query(ctx, `
SELECT d.id, d.workspace_id, d.order_id, d.ends_at, d.ends_why, l.max_minutes, d.picture_at
  FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
 WHERE d.order_id IS NOT NULL AND NOT d.order_done AND d.status <> 'ended'
   AND ($1 OR d.again_key_sha256 IS NULL OR d.lease_until > now())`, settled)
	if err != nil {
		return err
	}
	phones, err := pgx.CollectRows(rows, pgx.RowToStructByPos[phone])
	if err != nil {
		return err
	}
	one := func(p phone) error {
		b, err := s.builds.Get(ctx, p.Workspace, p.Order)
		if errors.Is(err, store.ErrNotFound) {
			return nil // follow ends it
		}
		if err != nil {
			return err
		}
		if b.StartedAt == nil || b.Status.Terminal() {
			return nil
		}
		quota, err := s.builds.Renew(ctx, b)
		if err != nil {
			return err
		}
		if quota.Over && quota.NoAnswer {
			return s.end(ctx, p.ID, Interrupted)
		}
		if quota.Over {
			return s.end(ctx, p.ID, NoCredit)
		}
		ends, why := quota.Until, Reason("")
		if ends != nil {
			why = NoCredit
		}
		if p.MaxMinutes != nil && p.PictureAt != nil {
			limit := p.PictureAt.Add(time.Duration(*p.MaxMinutes)*time.Minute - toEnd + quota.Away)
			left := time.Until(limit)
			if left <= 0 {
				return s.end(ctx, p.ID, TimeOver)
			}
			if left <= lastMinute && (ends == nil || limit.Before(*ends)) {
				ends, why = &limit, TimeOver
			}
		}
		if why == p.EndsWhy && (ends == nil || p.EndsAt != nil && ends.Sub(*p.EndsAt).Abs() < time.Millisecond) {
			return nil
		}
		_, err = s.pool.Exec(ctx, `
UPDATE build_gateway_demos SET ends_at = $2, ends_why = $3 WHERE id = $1 AND status <> 'ended'`, p.ID, ends, string(why))
		return err
	}
	failed := make([]error, len(phones))
	free := make(chan struct{}, payAtOnce)
	var all sync.WaitGroup
	for i, p := range phones {
		free <- struct{}{}
		all.Go(func() {
			defer func() { <-free }()
			if err := one(p); err != nil {
				failed[i] = fmt.Errorf("credit of demo %s: %w", p.ID, err)
			}
		})
	}
	all.Wait()
	return errors.Join(failed...)
}
