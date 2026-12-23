package dispatcher

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// iOS builds wait in one queue, and the Macs fetch them (ADR 0003): with its poll
// a Mac gets the first build that it can run, see Poll. Sweep brings each build
// that is not finished to an end.
//
// Builds outlive the process that dispatched them (#843), so everything about
// them is decided from the store and never from memory. Every change locks the
// build against all other replicas.
//
// The rule that keeps a build from being paid twice: only one attempt counts at a
// time, and only the first final report on it. A build leaves its Mac for another
// one only through giveBack, and that once.
const (
	// SweepInterval is how often every replica runs Sweep.
	SweepInterval = 15 * time.Second
	// PlaceWithin is how long a build waits for a Mac; after that it is rejected.
	PlaceWithin = 24 * time.Hour
	// ProviderSilentLimit is how long a provider holding a build may go
	// without a poll or a report (it polls every 10s, also while building).
	ProviderSilentLimit = 15 * time.Minute
	// MaxBuildTime bounds a build a live provider never reports the end of. The
	// Mac itself limits every step: 3h to load an image, 1h for the source, 2h for
	// the command, 1h for the results. A program from before protocol 2 stops a
	// build after 60 minutes, and forgets it when it is restarted.
	MaxBuildTime    = 8 * time.Hour
	MaxOldBuildTime = 75 * time.Minute
	// RestartGrace is how long a replica must have been sweeping without an
	// error before it gives a build up. Daemons need that time to reconnect
	// and to deliver what they could not report while the service was away.
	RestartGrace = 5 * time.Minute
	// connectedFor is how long a Mac counts as connected after its last poll.
	connectedFor = time.Minute
	// otherMacFirst is how long a Mac that has just failed a build leaves it to
	// the other ones.
	otherMacFirst = time.Minute
)

// ErrNoJob is what D.Job returns for a build that the build-gateway has nothing
// about, or that has ended there it returns store.ErrInvalidState.
var ErrNoJob = errors.New("dispatcher: the build-gateway has no job for the build")

// errUnchanged aborts an UpdateAttempt that has nothing to do.
var errUnchanged = errors.New("dispatcher: nothing to change")

// Trust is what providers-svc knows about a provider.
type Trust struct {
	Trusted     bool   `json:"trusted"`
	OwnerUserID string `json:"owner_user_id"`
}

// Handover is an attempt in the answer to a poll.
type Handover struct {
	Attempt *store.Assignment
	Build   *store.Workload
	// Job has the fields that the build-gateway adds for protocol 2, secrets among
	// them. nil: the build has only the old ones.
	Job map[string]json.RawMessage
	// NativeAllowed: the build may run on this Mac without a VM.
	NativeAllowed bool
}

// waiting reports whether the build may be given to a provider. a is its newest
// attempt: nil, or one that was taken back. Every other attempt that has
// ended (even if the build has not, see endWithAttempt) may have run.
func waiting(w *store.Workload, a *store.Assignment) bool {
	return w.Status == store.StatusQueued &&
		(a == nil || a.LatestStatus == store.StatusRejected && a.DeliveredAt.IsZero())
}

// fit says how close a Mac comes to being able to run a build: the first thing
// that is in the way, in this order.
type fit int

const (
	noMac fit = iota
	oldMacOS
	notTrusted
	oldProgram
	noVM
	cannotBuild
	fits
)

// waitingFor is what the customer reads about a build that waits.
var waitingFor = map[fit]string{
	noMac:       "no Mac is connected",
	oldMacOS:    "the macOS of the connected Macs is too old for this Xcode version",
	notTrusted:  "no trusted Mac is connected; private code and secrets go to trusted Macs only",
	oldProgram:  "the program on the Macs is too old for this build; it waits for one that is updated",
	noVM:        "the connected Macs build without a virtual machine, which is only for builds of their owners",
	cannotBuild: "the Macs that could run it have a problem at the moment",
	fits:        "it waits for a free Mac",
}

// entrusted is the part of fits that is about what a Mac may see. It is checked
// again each time a build is handed over.
func entrusted(m store.Mac, w *store.Workload) fit {
	switch {
	case w.NeedsTrustedMac() && !m.Trusted:
		return notTrusted
	case w.MinProtocol() > m.Protocol:
		return oldProgram
	case m.Native && !nativeAllowed(m, w):
		return noVM
	}
	return fits
}

func nativeAllowed(m store.Mac, w *store.Workload) bool {
	return m.Trusted || m.OwnerUserID != "" && m.OwnerUserID == w.SubmittedByUserID
}

func (d *D) fits(m store.Mac, w *store.Workload) fit {
	if d.Scheduler.MatchCapability(scheduler.ProviderSnapshot{
		SupportedTypes: []string{store.TypeIOSBuild}, IOSBuildEnabled: true, Platform: "macos", HostMacosVersion: m.MacOS,
	}, workloadToRequest(w)) == 0 {
		return oldMacOS
	}
	if f := entrusted(m, w); f != fits {
		return f
	}
	if m.CannotBuild != "" {
		return cannotBuild
	}
	return fits
}

// Poll answers the poll of a Mac. active are all attempts it still has, handovers
// those it has not begun yet: the ones it was given before, and new ones from the
// queue as long as it has room.
func (d *D) Poll(ctx context.Context, m store.Mac) (active []string, handovers []Handover, err error) {
	live, err := d.Store.DeliverAssignments(ctx, m.ProviderID)
	if err != nil {
		return nil, nil, err
	}
	queue, err := d.queued(ctx)
	if err != nil {
		return nil, nil, err
	}
	var trustErr error
	if len(queue)+len(live) > 0 {
		var t Trust
		if t, trustErr = d.trust(ctx, m.ProviderID); trustErr != nil {
			d.Log.Warn("not known whether the Mac is trusted",
				slog.String("provider_id", m.ProviderID), slog.String("error", trustErr.Error()))
		}
		m.Trusted, m.OwnerUserID = t.Trusted, t.OwnerUserID
	}
	now := d.now()
	m.LastPollAt = now
	if err := d.Store.SaveMac(ctx, &m); err != nil {
		return nil, nil, err
	}

	for _, a := range live {
		if a.LatestStatus != store.StatusDispatched {
			active = append(active, a.ID)
			continue
		}
		w, err := d.Store.GetWorkload(ctx, a.WorkloadID)
		if err != nil {
			return nil, nil, err
		}
		if f := entrusted(m, w); f != fits && trustErr == nil {
			d.takeAway(ctx, a, waitingFor[f])
			continue
		} else if f == fits {
			job, err := d.job(ctx, m, w)
			if err == nil {
				handovers = append(handovers, Handover{Attempt: a, Build: w, Job: job, NativeAllowed: nativeAllowed(m, w)})
			} else {
				d.jobFailed(w, err)
			}
		}
		active = append(active, a.ID)
	}

	room := max(min(m.MaxBuilds, d.BuildsPerMac), 1)
	for _, w := range queue {
		if len(active) >= room {
			break
		}
		if d.fits(m, w) != fits {
			continue
		}
		if w.GivenBack > 0 {
			attempts, err := d.Store.AssignmentsForWorkload(ctx, w.ID)
			if err != nil {
				return nil, nil, err
			}
			if n := len(attempts); n > 0 && attempts[n-1].ProviderID == m.ProviderID && now.Sub(attempts[n-1].LastSeenAt) < otherMacFirst {
				continue
			}
		}
		// Before the build is taken from the queue: if this fails, it stays there.
		job, err := d.job(ctx, m, w)
		if errors.Is(err, ErrNoJob) || errors.Is(err, store.ErrInvalidState) {
			d.jobFailed(w, err)
			continue
		}
		if err != nil {
			d.jobFailed(w, err)
			break // the build-gateway is away
		}
		a := &store.Assignment{
			ID: uuid.NewString(), WorkloadID: w.ID, ProviderID: m.ProviderID, LatestStatus: store.StatusDispatched,
			CreatedAt: now, DeliveredAt: now, LastSeenAt: now, Deadline: now.Add(d.attemptTimeout),
		}
		if err := d.Store.ClaimBuild(ctx, a, room); errors.Is(err, store.ErrInvalidState) {
			continue // another Mac, or another poll of this one, was faster
		} else if err != nil {
			return nil, nil, err
		}
		_ = d.Store.AppendEvent(ctx, store.Event{
			WorkloadID: w.ID, NewStatus: string(store.StatusDispatched), Note: "dispatched to " + m.ProviderID,
		})
		active = append(active, a.ID)
		handovers = append(handovers, Handover{Attempt: a, Build: w, Job: job, NativeAllowed: nativeAllowed(m, w)})
	}
	return active, handovers, nil
}

// CheckTrust returns store.ErrInvalidState if the build is only for trusted Macs
// and the provider is none (any more), and another error if that is not known.
func (d *D) CheckTrust(ctx context.Context, w *store.Workload, providerID string) error {
	if !w.NeedsTrustedMac() {
		return nil
	}
	t, err := d.trust(ctx, providerID)
	if err == nil && !t.Trusted {
		err = store.ErrInvalidState
	}
	return err
}

func (d *D) trust(ctx context.Context, providerID string) (Trust, error) {
	if d.Trust == nil {
		return Trust{}, nil // then nobody is trusted
	}
	t, err := d.Trust(ctx, providerID)
	if err != nil {
		return Trust{}, err
	}
	return t, nil
}

// job asks the build-gateway for what a Mac with protocol 2 gets besides the old
// fields. It returns nil for a build that has only those.
func (d *D) job(ctx context.Context, m store.Mac, w *store.Workload) (map[string]json.RawMessage, error) {
	if id := w.Labels["build_id"]; m.Protocol >= 2 && id != "" && d.Job != nil {
		job, err := d.Job(ctx, id)
		if !errors.Is(err, ErrNoJob) {
			return job, err
		}
		// Also the answer of a build-gateway from before ADR 0003.
	}
	if w.MinProtocol() >= 2 {
		return nil, ErrNoJob
	}
	return nil, nil
}

func (d *D) jobFailed(w *store.Workload, err error) {
	d.Log.Warn("build not handed over", slog.String("workload_id", w.ID), slog.String("error", err.Error()))
}

// takeAway ends an attempt that the Mac has not begun and must not have any more.
func (d *D) takeAway(ctx context.Context, a *store.Assignment, why string) {
	back, err := d.GiveBack(ctx, a.WorkloadID, a.ID, why)
	if err == nil && !back {
		err = d.Report(ctx, a.WorkloadID, a.ID, store.StatusFailed, why, &store.Result{ExitCode: -1})
	}
	if err != nil {
		d.Log.Warn("attempt not taken away", slog.String("attempt_id", a.ID), slog.String("error", err.Error()))
	}
}

func (d *D) queued(ctx context.Context) ([]*store.Workload, error) {
	live, err := d.Store.ListLiveIOSBuilds(ctx)
	return slices.DeleteFunc(live, func(w *store.Workload) bool { return w.Status != store.StatusQueued }), err
}

// Waiting tells the place of a queued build, 1 for the next one, and what it
// waits for.
func (d *D) Waiting(ctx context.Context, w *store.Workload) (place int, reason string, err error) {
	queue, err := d.queued(ctx)
	if err != nil {
		return 0, "", err
	}
	macs, err := d.Store.Macs(ctx, d.now().Add(-connectedFor))
	if err != nil {
		return 0, "", err
	}
	// A build that has just left the queue is not in it: then it was the first.
	place = slices.IndexFunc(queue, func(q *store.Workload) bool { return q.ID == w.ID }) + 1
	best := noMac
	for _, m := range macs {
		best = max(best, d.fits(m, w))
	}
	return max(place, 1), waitingFor[best], nil
}

// giveBack puts a build that its Mac cannot finish back in its place in the
// queue. It returns false if that has happened before.
func giveBack(w *store.Workload, a *store.Assignment, why string) bool {
	if w.GivenBack > 0 {
		return false
	}
	w.GivenBack++
	requeue(w, a, why)
	return true
}

func requeue(w *store.Workload, a *store.Assignment, why string) {
	w.Status, w.StartedAt = store.StatusQueued, time.Time{}
	// Without DeliveredAt it counts as taken back, see waiting.
	a.LatestStatus, a.RejectionReason, a.DeliveredAt = store.StatusRejected, why, time.Time{}
}

// GiveBack is for a Mac that says that it did not do its part, and that another
// one can. It returns false if the build was given back before: then it has to
// end. Its errors are those of Report.
func (d *D) GiveBack(ctx context.Context, workloadID, attemptID, why string) (bool, error) {
	now, back := d.now(), false
	err := d.Store.UpdateAttempt(ctx, workloadID, attemptID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if w.Status.Terminal() || a.LatestStatus.Terminal() {
			return nil, store.ErrInvalidState
		}
		a.LastSeenAt = now
		if back = giveBack(w, a, why); !back {
			return nil, errUnchanged
		}
		return a, nil
	})
	if err != nil && !errors.Is(err, errUnchanged) {
		return false, err
	}
	if back {
		_ = d.Store.AppendEvent(ctx, store.Event{WorkloadID: workloadID, NewStatus: string(store.StatusQueued), Note: why})
	}
	return back, nil
}

// Report applies what a provider says about one of its attempts. A repeated
// final report is accepted without effect. A report that comes after the
// attempt ended differently (the build was cancelled), or without any report
// from the provider (Sweep gave the build up or to another Mac),
// returns store.ErrInvalidState: the outcome that was recorded first stands. So
// does declining a build that is already running.
func (d *D) Report(ctx context.Context, workloadID, attemptID string, st store.Status, note string, result *store.Result) error {
	now := d.now()
	err := d.Store.UpdateAttempt(ctx, workloadID, attemptID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if a == nil {
			return nil, store.ErrNotFound
		}
		if a.LatestStatus.Terminal() {
			// Sweep and giveBack may have written the very same status. Then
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
		if w.StartedAt.IsZero() {
			switch st {
			case store.StatusRunning:
				w.StartedAt = now
			case store.StatusRejected, store.StatusCancelled:
			default:
				// The "running" report was lost. The daemon started at the earliest
				// when it collected the attempt.
				w.StartedAt = a.DeliveredAt
			}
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

// Sweep looks at every iOS build that is not finished and gives it back or up when
// one of its limits has passed. Any number of replicas may run it at the same
// time.
func (d *D) Sweep(ctx context.Context) error {
	builds, err := d.Store.ListLiveIOSBuilds(ctx)
	var macs []store.Mac
	if err == nil {
		macs, err = d.Store.Macs(ctx, time.Time{})
	}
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
	protocol := map[string]int{}
	for _, m := range macs {
		protocol[m.ProviderID] = m.Protocol
	}
	for _, w := range builds {
		if err := d.sweepBuild(ctx, w.ID, protocol, now, sweeping); err != nil && !errors.Is(err, errUnchanged) {
			d.Log.Warn("sweep build failed",
				slog.String("workload_id", w.ID), slog.String("error", err.Error()))
		}
	}
	return nil
}

// sweepBuild is Sweep for one build. sweeping is how long this replica has been
// at it: for that long the daemons have been able to poll and report.
func (d *D) sweepBuild(ctx context.Context, workloadID string, protocol map[string]int, now time.Time, sweeping time.Duration) error {
	var event store.Event
	err := d.Store.UpdateAttempt(ctx, workloadID, "", func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if w.Status.Terminal() {
			return nil, errUnchanged
		}
		a, why := sweepAttempt(w, a, protocol, now, sweeping, d.attemptTimeout)
		if why == "" {
			return nil, errUnchanged
		}
		event = store.Event{WorkloadID: workloadID, NewStatus: string(w.Status), Note: why}
		return a, nil
	})
	if err != nil {
		return err
	}
	d.Log.Warn("build changed by the sweep",
		slog.String("workload_id", workloadID),
		slog.String("status", event.NewStatus),
		slog.String("reason", event.Note))
	return d.Store.AppendEvent(ctx, event)
}

// sweepAttempt changes w and its newest attempt a if a limit has passed. It returns
// the attempt if that has changed too, and the reason, "" if nothing has changed.
func sweepAttempt(w *store.Workload, a *store.Assignment, protocol map[string]int, now time.Time, sweeping, attemptTimeout time.Duration) (*store.Assignment, string) {
	if a != nil && a.LatestStatus.Terminal() && !waiting(w, a) {
		endWithAttempt(w, a, now)
		return nil, w.Result.Note
	}
	if a == nil || a.LatestStatus.Terminal() {
		// In the queue. (Or dispatched without an attempt, an ignored write error of
		// an old release: who has it is unknown, so nobody else gets it.)
		if sweeping < RestartGrace || now.Sub(w.SubmittedAt) < PlaceWithin {
			return nil, ""
		}
		return nil, giveUp(w, store.StatusRejected, now,
			fmt.Sprintf("no Mac picked the build up within %s; it never started, submit it again", PlaceWithin))
	}
	if a.LatestStatus == store.StatusDispatched && a.DeliveredAt.IsZero() {
		// A pod of the previous release has picked a Mac, and that does not come.
		if sweeping < attemptTimeout || !now.After(a.Deadline) {
			return nil, ""
		}
		requeue(w, a, "not collected by the provider in time")
		return a, a.RejectionReason
	}
	if sweeping < RestartGrace {
		return nil, ""
	}
	limit := MaxBuildTime
	if protocol[a.ProviderID] < 2 {
		limit = MaxOldBuildTime
	}
	started := cmp.Or(w.StartedAt, a.DeliveredAt)
	switch {
	case now.Sub(a.LastSeenAt) >= ProviderSilentLimit:
		if why := fmt.Sprintf("lost contact with the Mac (nothing heard for %s)", ProviderSilentLimit); giveBack(w, a, why) {
			return a, why
		}
		giveUp(w, store.StatusFailed, now, fmt.Sprintf(
			"lost contact with the provider running the build (nothing heard for %s), for the second time; submit it again", ProviderSilentLimit))
	case now.Sub(started) >= limit:
		giveUp(w, store.StatusTimedOut, now, fmt.Sprintf(
			"the provider did not report a result within %s of starting; submit it again", limit))
	default:
		return nil, ""
	}
	a.LatestStatus, a.RejectionReason = w.Status, w.Result.Note
	return a, w.Result.Note
}

// endWithAttempt ends a build whose attempt has ended while the build has not. A
// pod of a release before #843 left that behind: it wrote the two separately (what
// is older than that, migration 00002 has closed).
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

// giveUp ends w without a report of a Mac.
func giveUp(w *store.Workload, st store.Status, now time.Time, note string) string {
	w.Status, w.FinishedAt = st, now
	w.Result = &store.Result{TerminalStatus: string(st), ExitCode: -1, Note: note, Abandoned: true, CompletedAt: now}
	return note
}
