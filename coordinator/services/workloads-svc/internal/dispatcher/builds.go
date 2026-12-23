package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// iOS builds outlive the process that dispatched them (#843), so everything
// about them is decided from the store and never from memory: every change goes
// through Store.UpdateAttempt, which locks the build against all other
// replicas, and Sweep brings each build that is not finished to an end.
//
// The one rule that keeps a build from running (and being paid) twice: once a
// daemon's poll has received an attempt, or the attempt has ended in any way,
// the build is never given to a provider again. Only a build that has no attempt,
// or whose attempt was taken back before anybody collected it, is: see waiting.
const (
	// SweepInterval is how often every replica runs Sweep.
	SweepInterval = 15 * time.Second
	// PlaceWithin bounds the time from submission until a provider has
	// collected the build; after that it is rejected.
	PlaceWithin = 30 * time.Minute
	// ProviderSilentLimit is how long a provider holding a build may go
	// without a poll or a report (it polls every 10s, also while building).
	ProviderSilentLimit = 15 * time.Minute
	// MaxBuildTime bounds a build a live provider never reports the end of.
	// The daemon stops a build itself after 60 minutes.
	MaxBuildTime = 75 * time.Minute
	// RestartGrace is how long a replica must have been sweeping without an
	// error before it gives a build up. Daemons need that time to reconnect
	// and to deliver what they could not report while the service was away.
	RestartGrace = 5 * time.Minute
)

// ErrNotPlacedYet is returned by TryAssign for an iOS build that stays queued
// because no provider connected to this replica can take it. Sweep retries it.
var ErrNotPlacedYet = errors.New("dispatcher: no eligible provider yet, build stays queued")

// errUnchanged aborts an UpdateAttempt that has nothing to do.
var errUnchanged = errors.New("dispatcher: nothing to change")

// waiting reports whether the build may be given to a provider. a is its newest
// attempt: nil, or one releaseBuild took back. Every other attempt that has
// ended (even if the build has not, see endWithAttempt) may have run.
func waiting(w *store.Workload, a *store.Assignment) bool {
	return w.Status == store.StatusQueued &&
		(a == nil || a.LatestStatus == store.StatusRejected && a.DeliveredAt.IsZero())
}

// placeBuild gives a waiting iOS build to a provider connected to this replica.
// It may be called for the same build any number of times and from any replica:
// a build that already has a live attempt keeps it. The provider avoid ("" for
// none) is passed over.
func (d *D) placeBuild(ctx context.Context, w *store.Workload, avoid string) (*Assignment, error) {
	for _, cand := range d.Scheduler.PickCandidates(d.SnapshotAll(), workloadToRequest(w), 5) {
		conn := d.ConnectionByProviderID(cand.ProviderID)
		if conn == nil || cand.ProviderID == avoid {
			continue
		}
		now := d.now()
		var live *store.Assignment
		placed := false
		err := d.Store.UpdateAttempt(ctx, w.ID, "", func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
			if w.Status.Terminal() {
				return nil, store.ErrInvalidState
			}
			if a != nil && !a.LatestStatus.Terminal() {
				live = a
				return nil, errUnchanged
			}
			if !waiting(w, a) {
				return nil, store.ErrInvalidState
			}
			if a != nil && !now.After(a.CreatedAt) {
				// Made by a replica whose clock is ahead. The new attempt has to
				// be the newest one, or the build would be judged by the old one.
				now = a.CreatedAt.Add(time.Millisecond)
			}
			w.Status = store.StatusDispatched
			placed = true
			live = &store.Assignment{
				ID: uuid.NewString(), WorkloadID: w.ID, ProviderID: conn.ProviderID,
				CreatedAt: now, Deadline: now.Add(d.attemptTimeout), LatestStatus: store.StatusDispatched,
			}
			return live, nil
		})
		if err != nil && !errors.Is(err, errUnchanged) {
			return nil, err
		}
		attempt := &Assignment{ID: live.ID, WorkloadID: w.ID, ProviderID: live.ProviderID, Deadline: live.Deadline}
		if !placed {
			return attempt, nil
		}
		attempt.Endpoint, attempt.SessionToken = conn.EndpointHint, conn.SessionTokenSeed
		_ = d.Store.AppendEvent(ctx, store.Event{
			WorkloadID: w.ID, NewStatus: string(store.StatusDispatched), Note: "dispatched to " + conn.ProviderID,
		})
		if err := conn.Send(attempt); err != nil {
			d.Log.Warn("dispatch send failed",
				slog.String("provider_id", conn.ProviderID),
				slog.String("workload_id", w.ID),
				slog.String("error", err.Error()))
			if rerr := d.releaseBuild(ctx, w.ID, attempt.ID, "send failed: "+err.Error()); rerr == nil {
				continue
			}
		}
		return attempt, nil
	}
	return nil, ErrNotPlacedYet
}

// releaseBuild puts a build back in the queue, unless a daemon has already
// received the attempt (then it may be running there and has to stay).
func (d *D) releaseBuild(ctx context.Context, workloadID, attemptID, reason string) error {
	return d.Store.UpdateAttempt(ctx, workloadID, attemptID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if a.LatestStatus != store.StatusDispatched || !a.DeliveredAt.IsZero() {
			return nil, errUnchanged
		}
		w.Status = store.StatusQueued
		a.LatestStatus = store.StatusRejected
		a.RejectionReason = reason
		return a, nil
	})
}

// Report applies what a provider says about one of its attempts. A repeated
// final report is accepted without effect. A report that comes after the
// attempt ended differently (the build was cancelled), or without any report
// from the provider (Sweep gave the build up, releaseBuild took it back),
// returns store.ErrInvalidState: the outcome that was recorded first stands. So
// does declining a build that is already running.
func (d *D) Report(ctx context.Context, workloadID, attemptID string, st store.Status, note string, result *store.Result) error {
	now := d.now()
	err := d.Store.UpdateAttempt(ctx, workloadID, attemptID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if a == nil {
			return nil, store.ErrNotFound
		}
		if a.LatestStatus.Terminal() {
			// Sweep and releaseBuild may have written the very same status. Then
			// this is no repetition, and it must not reach the build-gateway: that
			// would pay for a build that was given up, or end one that another
			// provider has by now.
			givenUp := w.Result != nil && w.Result.Abandoned
			released := a.LatestStatus == store.StatusRejected && a.DeliveredAt.IsZero()
			if a.LatestStatus == st && !givenUp && !released {
				return nil, errUnchanged
			}
			return nil, store.ErrInvalidState
		}
		if w.Status.Terminal() {
			return nil, store.ErrInvalidState
		}
		if st == store.StatusRejected {
			// "Rejected" means that it never started, so it cannot end a build
			// that is running.
			if a.LatestStatus == store.StatusRunning {
				return nil, store.ErrInvalidState
			}
			a.RejectionReason = note
		}
		if a.DeliveredAt.IsZero() {
			a.DeliveredAt = now // it reports on it, so it has it
		}
		if w.StartedAt.IsZero() && st != store.StatusRejected && st != store.StatusCancelled {
			// Normally that is the "running" report itself. If it was lost, the
			// daemon started when it collected the attempt.
			w.StartedAt = a.DeliveredAt
		}
		a.LastSeenAt = now
		a.LatestStatus = st
		a.Accepted = st != store.StatusRejected
		w.Status = st
		if st.Terminal() {
			w.FinishedAt = now
			if result == nil {
				result = &store.Result{}
			}
			result.TerminalStatus, result.Note, result.CompletedAt = string(st), note, now
			w.Result = result
		}
		return a, nil
	})
	if errors.Is(err, errUnchanged) {
		return nil
	}
	if err != nil {
		return err
	}
	return d.Store.AppendEvent(ctx, store.Event{WorkloadID: workloadID, NewStatus: string(st), Note: note})
}

// RunSweeper calls Sweep on a ticker until ctx ends.
func (d *D) RunSweeper(ctx context.Context) {
	t := time.NewTicker(SweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := d.Sweep(ctx); err != nil {
				d.Log.Warn("build sweep failed", slog.String("error", err.Error()))
			}
		}
	}
}

// Sweep looks at every iOS build that is not finished and places it, moves it
// to another provider, or gives it up. Any number of replicas may run it at the
// same time.
func (d *D) Sweep(ctx context.Context) error {
	builds, err := d.Store.ListLiveIOSBuilds(ctx)
	if err != nil {
		// Nobody could poll or report meanwhile either: start the grace anew.
		d.sweepingSince = time.Time{}
		return err
	}
	now := d.now()
	if d.sweepingSince.IsZero() {
		d.sweepingSince = now
	}
	sweeping := now.Sub(d.sweepingSince)
	for _, w := range builds {
		if now.Sub(w.SubmittedAt) < SweepInterval {
			continue // its own SubmitWorkload call is still placing it
		}
		if err := d.sweepBuild(ctx, w.ID, now, sweeping); err != nil && !errors.Is(err, errUnchanged) &&
			!errors.Is(err, store.ErrInvalidState) && !errors.Is(err, ErrNotPlacedYet) {
			d.Log.Warn("sweep build failed",
				slog.String("workload_id", w.ID), slog.String("error", err.Error()))
		}
	}
	return nil
}

// sweepBuild is Sweep for one build. sweeping is how long this replica has been
// at it: for that long the daemons have been able to poll and report.
func (d *D) sweepBuild(ctx context.Context, workloadID string, now time.Time, sweeping time.Duration) error {
	var queued *store.Workload // set when the build waits for a provider
	var stale *store.Assignment
	var ended *store.Result
	err := d.Store.UpdateAttempt(ctx, workloadID, "", func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if w.Status.Terminal() {
			return nil, errUnchanged
		}
		if a != nil && a.LatestStatus.Terminal() && !waiting(w, a) {
			endWithAttempt(w, a, now)
			ended = w.Result
			return nil, nil
		}
		// A pod of the previous release does not stamp DeliveredAt, but its
		// daemon's "running" says the same.
		collected := a != nil && !a.LatestStatus.Terminal() &&
			(!a.DeliveredAt.IsZero() || a.LatestStatus == store.StatusRunning)
		if sweeping < RestartGrace || !giveUp(w, a, collected, now) {
			switch {
			case collected:
			case waiting(w, a):
				queued = w
			case a == nil:
				// Dispatched without an attempt: an ignored write error of the
				// previous release. Who has it is unknown; it ends after PlaceWithin.
			case now.After(a.Deadline) && sweeping >= d.attemptTimeout:
				queued, stale = w, a
			}
			return nil, errUnchanged
		}
		ended = w.Result
		if a == nil || a.LatestStatus.Terminal() {
			return nil, nil
		}
		a.LatestStatus = w.Status
		a.RejectionReason = w.Result.Note
		return a, nil
	})
	if ended != nil && err == nil {
		d.Log.Warn("build ended by the sweep",
			slog.String("workload_id", workloadID),
			slog.String("status", ended.TerminalStatus),
			slog.String("reason", ended.Note))
		return d.Store.AppendEvent(ctx, store.Event{
			WorkloadID: workloadID, NewStatus: ended.TerminalStatus, Note: ended.Note,
		})
	}
	if queued == nil {
		return err
	}
	avoid := ""
	if stale != nil {
		avoid = stale.ProviderID
		// Take it away only if there is another provider to give it to.
		others := false
		for _, c := range d.Scheduler.PickCandidates(d.SnapshotAll(), workloadToRequest(queued), 5) {
			others = others || c.ProviderID != avoid
		}
		if !others {
			return nil
		}
		if err := d.releaseBuild(ctx, workloadID, stale.ID, "not collected by the provider in time"); err != nil {
			return err
		}
	}
	_, err = d.placeBuild(ctx, queued, avoid)
	return err
}

// endWithAttempt ends a build whose attempt has ended while the build has not. A
// pod of the previous release leaves that behind during the rollout: it writes
// the two separately (what is older than that, migration 00002 has closed).
func endWithAttempt(w *store.Workload, a *store.Assignment, now time.Time) {
	res := store.Result{ExitCode: -1}
	if a.LatestStatus == store.StatusSucceeded {
		res.ExitCode = 0
	}
	if w.Result != nil {
		res = *w.Result
	}
	res.TerminalStatus, res.CompletedAt = string(a.LatestStatus), now
	res.Note = "the provider's report was recorded only in part"
	w.Status, w.Result = a.LatestStatus, &res
	if w.FinishedAt = a.LastSeenAt; w.FinishedAt.IsZero() {
		// Nobody knows how long it ran, so it must not be settled.
		w.FinishedAt, res.Abandoned = now, true
	}
}

// giveUp ends w when one of its limits has passed, and says so.
func giveUp(w *store.Workload, a *store.Assignment, collected bool, now time.Time) bool {
	st, note := store.StatusFailed, ""
	switch {
	case !collected:
		if now.Sub(w.SubmittedAt) < PlaceWithin {
			return false
		}
		st = store.StatusRejected
		note = fmt.Sprintf("no Mac provider picked the build up within %s; it never started, submit it again", PlaceWithin)
	case now.Sub(a.LastSeenAt) >= ProviderSilentLimit:
		note = fmt.Sprintf("lost contact with the provider running the build (nothing heard for %s); submit it again", ProviderSilentLimit)
	default:
		started := w.StartedAt
		if started.IsZero() {
			started = a.DeliveredAt
		}
		if now.Sub(started) < MaxBuildTime {
			return false
		}
		st = store.StatusTimedOut
		note = fmt.Sprintf("the provider did not report a result within %s of starting; submit it again", MaxBuildTime)
	}
	w.Status = st
	w.FinishedAt = now
	w.Result = &store.Result{TerminalStatus: string(st), ExitCode: -1, Note: note, Abandoned: true, CompletedAt: now}
	return true
}
