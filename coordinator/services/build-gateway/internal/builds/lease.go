package builds

import (
	"context"
	"errors"
	"log/slog"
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
	// signWait is how long a sign may take to be read and written: less than the minute
	// after which the tool gives up its request.
	signWait = 30 * time.Second
	// longestPause is more than two rounds of ReapStale are apart. After a longer one this
	// process stood still, or the clock has jumped.
	longestPause = 3 * time.Minute
)

// ErrNotFound is what a Store says about a build that is not there, or not this customer's.
var ErrNotFound = errors.New("build not found")

// leases is what this process knows about all leases. All are in Unix nanoseconds, so
// that a jump of the clock shows.
type leases struct {
	// since is from when on customers could reach us, as far as we know. If heard is set,
	// one of them did so then, and since does not help who had left before. looked is when
	// this process last looked at a lease.
	since, heard, looked atomic.Int64
}

func (l *leases) restart(now time.Time) {
	l.heard.Store(0)
	l.since.Store(now.UnixNano())
}

// look begins all leases anew if this process was not there for a while.
func (l *leases) look(now time.Time) {
	if now.UnixNano()-l.looked.Swap(now.UnixNano()) > int64(longestPause) {
		l.restart(now)
	}
}

// silence begins all leases anew if the signs of several customers have stopped at about
// the same time and each of them is late. Then our edge or our network is away and not
// they. How late is a matter of what they promised: who has an hour and says nothing for
// ten minutes tells us nothing. With one customer nobody can tell.
func (l *leases) silence(open []*Build, now time.Time) {
	var newest time.Time
	for _, b := range open {
		if b.leased() && b.lastSign().After(newest) {
			newest = b.lastSign()
		}
	}
	late := map[string]bool{}
	for _, b := range open {
		// The last signs of customers who are all there lie at most 4/10 of a lease apart.
		// So when the first of the leases ends (after 15/10, see leaseEnd), the others are
		// late as well (11/10), and we notice before it is ended.
		if b.leased() && newest.Sub(b.lastSign()) <= b.lease()*4/10 && now.Sub(b.lastSign()) > b.lease()*11/10 {
			late[b.WorkspaceID] = true
		}
	}
	if len(late) > 1 {
		l.restart(now)
		l.heard.Store(newest.UnixNano())
	}
}

// Ask is Get for a request of the customer. It renews the lease.
func (s *Service) Ask(ctx context.Context, workspaceID, id string) (*Build, error) {
	// It is a sign also when its sender does not wait for the answer. And an error is then
	// one of the database, never theirs.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signWait)
	defer cancel()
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

// leased reports whether the customer has to ask for the build now.
func (b *Build) leased() bool { return b.LeaseSecs != 0 && b.QueuedAt != nil && !b.Status.Terminal() }

// leaseEnd is when a lease ends that was last renewed at sign. A tenth of it is what Ask
// leaves out. The rest is for a customer who was away for no longer than their lease: with
// the tool, the sign before that may be a minute older, and the next try half a minute later.
func (b *Build) leaseEnd(sign time.Time) time.Time { return sign.Add(b.lease() * 15 / 10) }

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
	if !b.leased() {
		return false
	}
	now := s.now()
	s.leases.look(now)
	last := b.lastSign()
	since, heard := time.Unix(0, s.leases.since.Load()), time.Unix(0, s.leases.heard.Load())
	if since.After(last) && !heard.After(b.leaseEnd(last)) {
		last = since
	}
	return now.After(b.leaseEnd(last))
}

// endLeft cancels a build that its customer has left. It costs what a build costs that
// they cancel themselves. If it does not work now, the next round does it.
func (s *Service) endLeft(ctx context.Context, b *Build) {
	// b was read at the start of the round; the customer may have asked since.
	b, err := s.store.GetByIDInternal(ctx, b.ID)
	if err == nil && s.leaseOver(b) {
		_, err = s.Cancel(ctx, b.WorkspaceID, b.ID, "no sign of its customer for "+b.lease().String())
	}
	if err != nil && !errors.Is(err, workloadclient.ErrAlreadyTerminal) {
		s.logger.Warn("reconcile: build without its customer not cancelled", slog.String("error", err.Error()))
	}
}
