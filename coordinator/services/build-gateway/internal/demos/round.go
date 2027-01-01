package demos

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

const (
	// Every is how often each pod calls Round.
	Every = 2 * time.Second
	// orderTimeout bounds one try to send an order. It is shorter than Limits.claim, so
	// that no second pod begins while the first is still at it.
	orderTimeout = 4 * time.Minute
	// comesWithin is how long a phone that has opened while nobody was at its page waits for somebody.
	comesWithin = 15 * time.Minute
)

// Round brings every open demo one step further, and every one that has to end to its
// end. It returns the first error; the rest is still done, and all of it again in the
// next round. Each step has a time limit: when one hangs, the others still end and cancel.
func (s *Service) Round(ctx context.Context) error {
	step := func(f func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(ctx, s.limits.step)
		defer cancel()
		return f(ctx)
	}
	return errors.Join(step(s.expire), step(s.follow), step(s.pay), step(s.adoptAll), s.promote(ctx), step(s.tidy))
}

// Run calls Round until ctx ends.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(Every)
	defer tick.Stop()
	for {
		if err := s.Round(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("demos: not everything was done, it is tried again", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.next:
		}
	}
}

// soon lets the next round of this pod begin at once: whoever has pressed "Open" reads within a few seconds whether a Mac can run it.
func (s *Service) soon() {
	select {
	case s.next <- struct{}{}:
	default:
	}
}

// expire ends what nobody else can: demo-gateway ends its sessions by itself, but not
// when it is gone. Whoever waits in the line does not lose his place by that: his page cannot
// come back before the lease is over, so his time to do it begins there. Who has an order keeps his
// phone also with a closed page: its maker pays for it, and ends it. No row here counts how long
// a phone has run. But when nobody has ever come (the answer to the start was lost, and the key with
// it) nobody should pay: viewer_seen_at is still the moment of the start then, and only then, because
// Hold and StateFor write down each first visit. Without the program for
// Android nobody waits for such a phone any more, but whoever has one keeps it.
//
// Each of these times goes on while this service or its database is away, and then nobody could say
// that he is still there. So for a while after that nothing ends because of them.
//
// A device that can come back tries for as long as its machine runs, and when that or its Mac is gone
// its order says so (see follow). So a phone that no pod has at the moment waits for it, and only the time
// that its maker has set for one that nobody touches goes on.
//
// While no connected Mac can run it, there is no line to wait in, and an order keeps until workloads-svc ends it. The time for a
// line begins when such a Mac is there. Nobody may be at the page by then: a phone that opens without anybody pauses after comesWithin,
// because it costs from its first picture on. And the visitor of a link has to stay, or nobody else could use it.
func (s *Service) expire(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
SELECT id, CASE
    WHEN NOT $1 OR NOT $5 AND ordered_at IS NULL
         AND (SELECT platform FROM build_gateway_demo_links l WHERE l.id = link_id) = 'android' THEN 'switched_off'
    WHEN NOT $6 THEN NULL
    WHEN device_at IS NOT NULL AND again_key_sha256 IS NULL AND lease_until < now() THEN 'interrupted'
    WHEN picture_at IS NOT NULL AND GREATEST(picture_at, lease_until)
         + (SELECT idle_seconds FROM build_gateway_demo_links l WHERE l.id = link_id) * interval '1 second' < now() THEN 'idle'
    WHEN none_at IS NOT NULL AND viewer_seen_at < picture_at AND picture_at + $7::interval < now() THEN 'idle'
    WHEN (order_id IS NULL OR `+stuck+` AND EXISTS (SELECT FROM build_gateway_demo_links l WHERE l.id = link_id AND NOT owned)) AND GREATEST(viewer_seen_at, lease_until) + $2::interval < now() THEN 'left'
    WHEN viewer_seen_at = created_at AND created_at + $2::interval < now() THEN 'left'
    WHEN picture_at IS NULL AND begun_at + $3::interval < now() THEN 'start_failed'
    WHEN NOT (`+stuck+`) AND begun_at IS NULL AND device_at IS NULL AND GREATEST(created_at, none_at) + $4::interval < now() THEN 'no_machine'
  END AS why, viewer_seen_at
  FROM build_gateway_demos WHERE status <> 'ended'`,
		s.on, s.limits.VisitorAway, s.limits.StartWithin, s.limits.WaitFor, s.kits[builds.PlatformAndroid] != nil, s.awake(time.Now()) >= s.limits.settle, comesWithin)
	if err != nil {
		s.sleeps()
		return err
	}
	type demo struct {
		ID   string
		Why  *string
		Seen time.Time
	}
	open, err := pgx.CollectRows(rows, pgx.RowToStructByPos[demo])
	if err != nil {
		s.sleeps()
		return err
	}
	var failed error
	for _, d := range open {
		switch {
		case d.Why == nil:
		case Reason(*d.Why) == Left:
			failed = errors.Join(failed, s.left(ctx, d.ID, d.Seen))
		default:
			failed = errors.Join(failed, s.end(ctx, d.ID, Reason(*d.Why)))
		}
	}
	return failed
}

// awake is for how long this pod has had an answer of the database in each round. A gap that is
// shorter than half a lease is none: every lease that was renewed before it is still good after it.
func (s *Service) awake(now time.Time) time.Duration {
	s.rounds.Lock()
	defer s.rounds.Unlock()
	if s.since.IsZero() || now.Sub(s.last) > s.limits.Lease/2 {
		s.since = now
	}
	s.last = now
	return now.Sub(s.since)
}

func (s *Service) sleeps() {
	s.rounds.Lock()
	defer s.rounds.Unlock()
	s.since = time.Time{}
}

// left ends a demo whose visitor is away, unless he has come since expire read when he was last seen:
// then he keeps his phone, or his place. A visit that is being written down is waited for.
func (s *Service) left(ctx context.Context, id string, seen time.Time) error {
	var came bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT viewer_seen_at <> $2 FROM build_gateway_demos WHERE id = $1 FOR UPDATE`, id, seen).Scan(&came)
		if err != nil || came {
			return err
		}
		return end(ctx, tx, id, Left)
	})
	if err == nil && !came {
		s.log.Info("demo ended", slog.String("demo_id", id), slog.String("reason", string(Left)))
	}
	return err
}

// toMove is how long a phone goes on when its Mac is needed. Whoever is at it has a minute to read that, after the
// up to 10 seconds that demo-gateway takes to hear it. A Mac that cannot wait counts this time in: whoever changes
// it changes GRACE in daemon/crates/core/src/program.rs too, or the last save has less than its three minutes.
const toMove = 70 * time.Second

// follow looks at the orders: how far they are, whether one has ended without its demo,
// and whether one runs on after it. That of a phone may do so until its data is saved.
func (s *Service) follow(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
SELECT id, workspace_id, order_id, status, picture_at IS NOT NULL, device_at IS NOT NULL, `+saving+`, COALESCE(moves_at <= now(), FALSE)
  FROM build_gateway_demos d WHERE order_id IS NOT NULL AND NOT order_done`, s.limits.SaveWithin)
	if err != nil {
		return err
	}
	type demo struct {
		ID, Workspace, Order string
		Status               Status
		Pictured             bool
		Used                 bool // its machine was there and has shown its key
		Saving               bool
		Due                  bool // its Mac is needed, and whoever is at it had his time to read that
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[demo])
	if err != nil {
		return err
	}
	var failed error
	for _, d := range all {
		failed = errors.Join(failed, func() error {
			b, err := s.builds.Get(ctx, d.Workspace, d.Order)
			if errors.Is(err, store.ErrNotFound) {
				return errors.Join(s.end(ctx, d.ID, StartFailed), s.done(ctx, d.ID)) // a database that was set back
			}
			if err != nil {
				return err
			}
			s.awake(time.Now()) // the database has answered. workloads-svc may take its time now, and that is no gap
			switch {
			case b.Status.Terminal():
				why := StartFailed
				switch {
				case d.Status == Ended:
					return s.done(ctx, d.ID)
				case d.Pictured:
					why = DeviceLost
				case b.Hold != nil && b.Hold.End == builds.EndNotGood:
					why = NoCredit
				case b.StartedAt == nil:
					why = NoMachine
				}
				return errors.Join(s.end(ctx, d.ID, why), s.done(ctx, d.ID))
			case d.Saving && !takenBack(s.builds.Views(ctx, b)[0]):
				return nil
			case d.Status == Ended:
				_, err := s.builds.Cancel(ctx, d.Workspace, d.Order, "the demo is over")
				if errors.Is(err, workloadclient.ErrAlreadyTerminal) {
					return nil // it is recorded as ended in a moment
				}
				return err
			case b.Status == builds.StatusAwaitingCredit, b.Status == builds.StatusAwaitingSource:
				return nil
			}
			v := s.builds.Views(ctx, b)[0]
			answers := v.BuildsBefore != nil || v.MacRenews // the status alone does not say so: it is the same while workloads-svc is away
			if d.Used && takenBack(v) {
				// Its machine was there before this question, and now no Mac has the order: that one is gone, or has lost the
				// machine. A build begins anew on another one. A phone was in its machine, and a new one is not this phone.
				return s.end(ctx, d.ID, DeviceLost)
			}
			if v.MacRenews && !d.Pictured || d.Due && (v.MacRenews || !answers) {
				return s.end(ctx, d.ID, Moving) // what it holds is saved, and it opens on another Mac
			}
			_, err = s.pool.Exec(ctx, `
UPDATE build_gateway_demos
   SET builds_before = $2, builds_before_next = $3,
       none_can = CASE WHEN $7 THEN $6 ELSE none_can END, could_run = CASE WHEN $7 THEN $8 ELSE could_run END,
       none_at = CASE WHEN $6 THEN now() ELSE none_at END,
       moves_at = CASE WHEN $9 THEN COALESCE(moves_at, now() + $10) WHEN $7 THEN NULL ELSE moves_at END,
       begun_at = CASE WHEN $4 THEN COALESCE(begun_at, now()) END,
       tell = CASE WHEN NOT $4 AND begun_at < now() - interval '2 minutes' THEN '' ELSE tell END, -- its Mac is gone again, and the mail has left: package news looks once a minute
       status = CASE WHEN status = 'running' THEN status WHEN $4 OR $5 OR device_at IS NOT NULL THEN 'starting' ELSE 'waiting' END
 WHERE id = $1 AND status <> 'ended'`, d.ID, v.BuildsBefore, v.BuildsBeforeNext, v.Status == builds.StatusRunning,
				v.Status == builds.StatusDispatched && answers, // his Mac makes the machine
				v.NoneCan, answers, v.CouldRun, v.MacRenews, toMove)
			return err
		}())
	}
	return failed
}

// takenBack says that no Mac has the order, now or any more. While workloads-svc is away nobody knows it.
func takenBack(v *builds.View) bool { return v.Status == builds.StatusQueued && v.BuildsBefore != nil }

// Used says of an order whether it is one of a phone whose machine was there. No other machine can be that phone, and
// its key is spent. So no Mac may get the order again (builds.Service.NotAnew), also not in the seconds until follow ends it.
func (s *Service) Used(ctx context.Context, order string) (used bool, err error) {
	err = s.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM build_gateway_demos WHERE order_id = $1 AND NOT order_done AND device_at IS NOT NULL)`, order).Scan(&used)
	return used, err
}

func (s *Service) done(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE build_gateway_demos SET order_done = TRUE WHERE id = $1`, id)
	return err
}

// promote gives an order to whoever is next in the line, if there is room for one. The
// app may be large, so that does not hold up the round.
func (s *Service) promote(ctx context.Context) error {
	if !s.on || s.sending.Load() >= int64(s.limits.Orders) {
		return nil
	}
	limit, cancel := context.WithTimeout(ctx, s.limits.step)
	defer cancel()
	c, ok, err := s.claim(limit)
	if err != nil || !ok {
		return err
	}
	s.sending.Add(1)
	go func() {
		defer s.sending.Add(-1)
		ctx, cancel := context.WithTimeout(ctx, orderTimeout)
		defer cancel()
		err := s.order(ctx, c)
		if err == nil {
			s.soon() // for follow
			return
		}
		s.log.Warn("demo not ordered", slog.String("demo_id", c.id), slog.String("error", err.Error()))
		ctx, cancelEnd := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancelEnd()
		var no *credit.Refusal
		var gone goneApp
		unpaid := errors.As(err, &no)
		if unpaid && no.Code != credit.TryLater {
			err = s.end(ctx, c.id, NoCredit)
		} else if errors.Is(err, builds.ErrTooMuchStored) {
			err = s.end(ctx, c.id, NoRoom)
		} else if errors.As(err, &gone) {
			err = errors.Join(s.missing(ctx, gone.id, gone.build), s.end(ctx, c.id, AppGone))
		} else if final(err) {
			err = s.end(ctx, c.id, StartFailed)
		} else {
			// The next one a little later, by whichever pod. If the maker has too many builds, or
			// no credit until one of them ends, others go first. Anything else is a fault of ours,
			// our database or billing-svc is away for example, and hits whoever is next: that does
			// not cost him his turn.
			_, err = s.pool.Exec(ctx, `
UPDATE build_gateway_demos SET claimed_until = now() + interval '10 seconds', refused_at = CASE WHEN $2 THEN now() ELSE refused_at END WHERE id = $1`,
				c.id, unpaid || errors.Is(err, builds.ErrTooManyBuilds))
		}
		if err != nil {
			s.log.Warn("demo not given back", slog.String("demo_id", c.id), slog.String("error", err.Error()))
		}
	}()
	return nil
}

// final reports whether the next try to send an order would end in the same way. The files of
// a maker without room stay for days, and an order without its source has the only place. So has
// a demo that keeps its turn: a build that is not there, in a database that was set back, is final.
func final(err error) bool {
	var no *Refusal
	var wrong *builds.ErrValidation
	return errors.As(err, &no) || errors.As(err, &wrong) || errors.Is(err, store.ErrNotFound) || errors.Is(err, builds.ErrNoObjectStore) || errors.Is(err, builds.ErrNoSecretsKey) || errors.Is(err, builds.ErrPlatformOff) ||
		errors.Is(err, builds.ErrTooLarge)
}

// tidy marks what ended before it had an order, and once an hour ends the links that are used up and deletes what is old.
func (s *Service) tidy(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `
UPDATE build_gateway_demos SET order_done = TRUE
 WHERE status = 'ended' AND NOT order_done AND order_id IS NULL AND claimed_until < now()`); err != nil {
		return err
	}
	now := time.Now().UnixNano()
	if last := s.tidied.Load(); last != 0 && now-last < int64(s.limits.tidyRest) {
		return nil
	}
	// A link that is used up waits a week for its maker, who can allow more, and then ends by itself. Without a last day it would
	// stand in his list for good, and its app would be kept as long.
	_, err := s.pool.Exec(ctx, `
UPDATE build_gateway_demo_links l SET ended_at = now(), ended_why = $1
 WHERE ended_at IS NULL AND NOT owned AND starts_left = 0 AND expires_at > now()
   AND NOT EXISTS (SELECT 1 FROM build_gateway_demos d WHERE d.link_id = l.id AND (d.status <> 'ended' OR d.ended_at > now() - $2::interval))`, ErrLinkUsedUp.Code, overFor)
	if err == nil {
		_, err = s.pool.Exec(ctx, `DELETE FROM build_gateway_demos d WHERE order_done AND (ended_at < now() - $1::interval OR status = 'ended' AND `+closed("d")+`)`, s.limits.KeepStatistics)
	}
	if err == nil {
		_, err = s.pool.Exec(ctx, `
DELETE FROM build_gateway_demo_links l WHERE (COALESCE(ended_at, expires_at) < now() - $1::interval OR ended_at IS NOT NULL AND `+closed("l")+`)
   AND NOT EXISTS (SELECT 1 FROM build_gateway_demos d WHERE d.link_id = l.id AND NOT d.order_done)`, s.limits.KeepStatistics)
	}
	if err == nil {
		err = s.letGo(ctx)
	}
	if err == nil {
		s.tidied.Store(now)
	}
	return err
}

// closed holds for the row of a workspace whose owner has deleted the account: nobody looks at how
// often it has shown an app.
func closed(row string) string {
	return `EXISTS (SELECT 1 FROM build_gateway_closed_workspaces c WHERE c.workspace_id = ` + row + `.workspace_id)`
}

// letGo gives the results of a build a last day when the last of its links has ended by itself.
// A link without a last day had them kept for good.
func (s *Service) letGo(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
SELECT DISTINCT build_id FROM build_gateway_demo_links WHERE ended_why <> '' AND ended_at > now() - interval '30 days'`)
	if err != nil {
		return err
	}
	ended, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ended {
		if err := s.keep(ctx, id); err != nil && !errors.Is(err, builds.ErrNoSuchFile) && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}
