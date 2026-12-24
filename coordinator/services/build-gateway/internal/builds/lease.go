package builds

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync/atomic"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// A customer who follows a build may disappear without a word: the machine of their
// tool is switched off, or a CI service kills it. A build that is ordered with a lease
// (Job.LeaseSecs) then does not hold a Mac until its time limit.

const (
	minLeaseSecs = 10
	maxLeaseSecs = 3600
	// signsWithin is how far apart the last signs of customers are who are all there: the
	// tool gives one every minute, and not each of them is stored.
	signsWithin = 2 * time.Minute
	// longestPause is more than two rounds of ReapStale are apart. After a longer one this
	// process stood still, or the clock has jumped.
	longestPause = 3 * time.Minute
)

// ErrNotFound is what a Store says about a build that is not there, or not this customer's.
var ErrNotFound = errors.New("build not found")

// leases is what this process knows about all leases. Both are in Unix nanoseconds, so
// that a jump of the clock shows.
type leases struct {
	// since is from when on customers could reach us, as far as we know. looked is when
	// this process last looked at a lease.
	since, looked atomic.Int64
}

func (l *leases) restart(now time.Time) { l.since.Store(now.UnixNano()) }

// look begins all leases anew if this process was not there for a while.
func (l *leases) look(now time.Time) {
	if now.UnixNano()-l.looked.Swap(now.UnixNano()) > int64(longestPause) {
		l.restart(now)
	}
}

// silence reports whether the signs of several customers have stopped at the same time.
// Then our edge or our network is away and not they. With one customer nobody can tell.
func silence(open []*Build, now time.Time) bool {
	last := map[string]time.Time{}
	var newest time.Time
	for _, b := range open {
		if b.LeaseSecs == 0 || b.QueuedAt == nil || b.Status.Terminal() {
			continue
		}
		sign := b.lastSign()
		if sign.After(last[b.WorkspaceID]) {
			last[b.WorkspaceID] = sign
		}
		if sign.After(newest) {
			newest = sign
		}
	}
	maps.DeleteFunc(last, func(_ string, sign time.Time) bool { return newest.Sub(sign) > signsWithin })
	return len(last) > 1 && now.Sub(newest) > signsWithin
}

// Ask is Get for a request of the customer. It renews the lease.
func (s *Service) Ask(ctx context.Context, workspaceID, id string) (*Build, error) {
	b, err := s.store.Get(ctx, workspaceID, id)
	now := s.now()
	if err != nil && !errors.Is(err, ErrNotFound) {
		s.leases.restart(now) // it may have been a sign
	}
	if err != nil || b.LeaseSecs == 0 || b.Status.Terminal() {
		return b, err
	}
	if b.SeenAt != nil && now.Sub(*b.SeenAt) < b.lease()/10 {
		return b, nil
	}
	if _, err := s.store.Update(ctx, id, func(curr *Build) error {
		curr.SeenAt = &now
		return nil
	}); err != nil {
		s.leases.restart(now)
		s.logger.Warn("lease not renewed", slog.String("build_id", id), slog.String("error", err.Error()))
	}
	return b, nil
}

// EndLease lets the build go on without its customer. That does nothing if it has no
// lease or has ended.
func (s *Service) EndLease(ctx context.Context, workspaceID, id string) (*Build, error) {
	b, err := s.store.Get(ctx, workspaceID, id)
	if err != nil || b.LeaseSecs == 0 || b.Status.Terminal() {
		return b, err
	}
	return s.store.Update(ctx, id, func(curr *Build) error {
		curr.LeaseSecs, curr.SeenAt = 0, nil
		return nil
	})
}

func (b *Build) lease() time.Duration { return time.Duration(b.LeaseSecs) * time.Second }

// lastSign is when the customer of a queued build last asked for it, or it was queued.
func (b *Build) lastSign() time.Time {
	if b.SeenAt != nil && b.SeenAt.After(*b.QueuedAt) {
		return *b.SeenAt
	}
	return *b.QueuedAt
}

// leaseOver reports whether the customer has not asked for a build for too long. The
// time before it had its source and the time in which we were away do not count.
func (s *Service) leaseOver(b *Build) bool {
	if b.LeaseSecs == 0 || b.QueuedAt == nil {
		return false
	}
	now := s.now()
	s.leases.look(now)
	last := b.lastSign()
	if since := time.Unix(0, s.leases.since.Load()); since.After(last) {
		last = since
	}
	// Ask leaves out what comes within a tenth.
	return now.Sub(last) > b.lease()*11/10
}

// endLeft cancels a build that its customer has left. It costs what a build costs that
// they cancel themselves. If it does not work now, the next round does it.
func (s *Service) endLeft(ctx context.Context, b *Build) {
	// b was read at the start of the round; the customer may have asked since.
	b, err := s.store.GetByIDInternal(ctx, b.ID)
	if err == nil && s.leaseOver(b) && !b.Status.Terminal() {
		_, err = s.Cancel(ctx, b.WorkspaceID, b.ID, "no sign of its customer for "+b.lease().String())
	}
	if err != nil && !errors.Is(err, workloadclient.ErrAlreadyTerminal) {
		s.logger.Warn("reconcile: build without its customer not cancelled", slog.String("error", err.Error()))
	}
}
