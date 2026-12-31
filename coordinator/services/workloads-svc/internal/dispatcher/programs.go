package dispatcher

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// Customers' programs (docs/adr/0014, docs/contracts/programs-v1.md) wait in the queue of the builds, but
// nothing of what decides about builds and phones decides about them, and the other way round. A run is one
// copy of a program on one computer. It never goes back into the queue once a computer had it: it ends,
// and build-gateway orders another one for the copy.
const (
	// ProgramSilentLimit is how long nothing may be heard of a computer before its programs go elsewhere. Its
	// program polls all the time, so that is more than ten questions.
	ProgramSilentLimit = 2 * time.Minute
	// programReadyWithin bounds a run whose computer lives and never gets it ready. The computer itself gives
	// up after 10 minutes of starting; the rest is for a large image on a slow line.
	programReadyWithin = 3 * time.Hour
	// programEndsWithin is what a computer has to report the end after the time of a program was up.
	programEndsWithin = 5 * time.Minute
	// A program that stays goes to a computer that was there in at least steadyHours of the last 14 days. For
	// betterFirst it waits for one that was there longer than the one that asks; then it takes what there is.
	steadyHours = int(store.SteadyFor/time.Hour) / 2
	betterFirst = time.Minute
	// A computer that could not run the programs of programRests customers within programRest, which others could,
	// gets for so long only what no other computer has taken for betterFirst: three accounts of one person are three
	// customers too, so their word takes no computer away from everybody. It also does not get a program again within
	// that time that it has handed back.
	programRests = 3
	programRest  = 30 * time.Minute
	// modelRest is the same for a model of ours on a Mac. It gives way to each build and phone, says itself in
	// every poll which model it could begin with, and is perhaps the only one that has it.
	modelRest = time.Minute
	// programWorked is how long a program has to run until its end says nothing any more against its computer.
	// build-gateway counts by the same time.
	programWorked = 10 * time.Minute
	// programDiskMiB is what a program needs on the disk beside three times its image.
	programDiskMiB = 2048
	// failureGone: its computer went away, or the owner has taken it out. The other failures are the
	// computer's own words (docs/contracts/programs-v1.md, section 4).
	failureGone = "gone"
	// failureOwner: its owner has taken the computer back, or it has a fault of its own.
	failureOwner = "owner"
	// failureProgram: it ended by itself, with an exit code.
	failureProgram = "program"
)

// LabelIncome is what the owner gets for a minute of the program, in nanoGRID. build-gateway knows it.
const LabelIncome = "income_per_minute"

// What else can be in the way of a program, beside the things that are also in the way of a build.
const (
	wrongProcessor fit = iota + 100
	wrongCountry
	noInternet
	noCard
	sameHome
	noModel
	handedBack
	onlyEnds
)

// programFits are the answers of programFit, the one that is farthest from yes first.
var programFits = []fit{noMac, notOffered, oldProgram, wrongProcessor, wrongCountry, notTrusted, noModel, noInternet, noCard, noMemory, noRoom, onlyEnds, sameHome, handedBack, fits}

var waitingForProgram = map[fit]string{
	noMac:          "no computer is connected",
	notOffered:     "no computer for programs is connected",
	oldProgram:     "the ioGrid program on the connected computers is too old; it waits for one that is updated",
	wrongProcessor: "no computer with this processor is connected",
	wrongCountry:   "no computer in this country is connected",
	notTrusted:     "no checked computer for programs is connected",
	noModel:        "no connected computer has this model ready and has memory for it",
	noInternet:     "no connected computer lets programs use its internet line",
	noCard:         "no connected computer has a graphics card with so much memory free",
	noMemory:       "no connected computer has so many processors and so much memory free",
	noRoom:         "the computers that could run it have no space for its image",
	onlyEnds:       "the computers that could run it also do builds and phones, and take only programs that end within an hour; it waits for one that takes others too",
	sameHome:       "it waits for a computer of another owner in another home than its other copies",
	handedBack:     "the computers that could run it have handed it back a moment ago; it waits for another one",
	fits:           "it waits for a free computer",
	preparing:      "its computer takes nothing new at the moment",
}

// endsSoon is the longest program for a computer where something else of its owner waits for the end of all programs
// (docs/contracts/programs-v1.md, 4). The computer keeps to the same.
const endsSoon = time.Hour

// programFit is what fits is for a build. It says nothing about the other copies.
func programFit(m store.Mac, w *store.Workload) fit {
	p, has := w.Program, m.Program
	if f := entrusted(m, w); f != fits && f != notTrusted {
		return f
	}
	switch {
	case has.Processor == "" || m.OwnerUserID == "":
		return notOffered
	case p.Processor != "" && p.Processor != has.Processor:
		return wrongProcessor
	case p.Country != "" && p.Country != m.Country:
		return wrongCountry
	case w.NeedsTrustedMac() && !m.Trusted:
		return notTrusted
	}
	// One of our own models: the computer has its files, and has said itself that it could begin with it.
	if model, ours := strings.CutPrefix(p.Image, store.OwnAI); ours {
		if slices.Contains(has.AI, model) {
			return fits
		}
		return noModel
	}
	switch {
	case has.Guard < minGuard:
		return oldProgram
	case p.Internet && !has.Internet:
		return noInternet
	case int(p.CardMemoryMiB) > has.CardMemoryMiB:
		return noCard
	case int(p.CPUs) > has.CPUs || int(p.MemoryMiB) > has.MemoryMiB:
		return noMemory
	case 3*int(p.ImageMiB)+programDiskMiB > has.DiskMiB:
		return noRoom
	case has.OnlyEnds && (p.EndsAfterSecs == 0 || p.Ends() > endsSoon):
		return onlyEnds
	}
	return fits
}

// apart reports whether m may have w beside the other copies of the program: never at the same owner,
// and never in the same home. What is not known counts as the same.
func apart(m store.Mac, w *store.Workload, runs []store.ProgramRun) bool {
	if w.Program.Copies > 1 && (m.Address == "" || m.OwnerUserID == "") {
		return false
	}
	return !slices.ContainsFunc(runs, func(r store.ProgramRun) bool {
		return r.Live && r.WorkloadID != w.ID &&
			(r.ProviderID == m.ProviderID || store.MaybeSame(r.OwnerUserID, m.OwnerUserID) || store.MaybeOneHome(r.Address, m.Address))
	})
}

// restOf is how long a computer does not get w again that it has handed back.
func restOf(w *store.Workload) time.Duration {
	if strings.HasPrefix(w.Program.Image, store.OwnAI) {
		return modelRest
	}
	return programRest
}

// hadIt: the computer has handed back this program a moment ago.
func hadIt(m store.Mac, runs []store.ProgramRun) bool {
	return slices.ContainsFunc(runs, func(r store.ProgramRun) bool { return r.HandedBack && r.ProviderID == m.ProviderID })
}

// lostIt: the program has ended on this computer a moment ago, for whatever reason.
func lostIt(m store.Mac, runs []store.ProgramRun) bool {
	return slices.ContainsFunc(runs, func(r store.ProgramRun) bool { return !r.Live && r.ProviderID == m.ProviderID })
}

// queuedPrograms returns the programs that wait for a computer, the oldest first.
func (d *D) queuedPrograms(ctx context.Context) ([]*store.Workload, error) {
	live, err := d.Store.ListLiveBuilds(ctx)
	return slices.DeleteFunc(live, func(w *store.Workload) bool {
		return w.Type != store.TypeProgram || w.Status != store.StatusQueued
	}), err
}

func income(w *store.Workload) int64 {
	n, _ := strconv.ParseInt(w.Labels[LabelIncome], 10, 64)
	return n
}

// programFor gives m the program that is best for its owner, or nil. Our own programs (priority high) and
// those of the owner himself come first, then the one that brings him the most in a minute; of equal ones
// the one that waits the longest. He has one switch and chooses nothing.
func (d *D) programFor(ctx context.Context, m store.Mac, t Trust) (*Handover, error) {
	if !m.Takes(store.PlatformProgram) || m.Protocol < minProtocol {
		return nil, nil
	}
	queue, err := d.queuedPrograms(ctx)
	if err != nil {
		return nil, err
	}
	queue = slices.DeleteFunc(queue, func(w *store.Workload) bool {
		return programFit(m, w) != fits || !t.agreed() && !t.ofItsOwner(w)
	})
	if len(queue) == 0 {
		return nil, nil
	}
	now := d.now()
	back, err := d.Store.HandedBack(ctx, m.ProviderID, now.Add(-programRest))
	if err != nil {
		return nil, err
	}
	if back >= programRests {
		queue = slices.DeleteFunc(queue, func(w *store.Workload) bool { return now.Sub(w.SubmittedAt) < betterFirst })
	}
	rank := func(w *store.Workload) int {
		switch {
		case w.Priority == "high":
			return 0
		case w.SubmittedByUserID == m.OwnerUserID:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(queue, func(a, b *store.Workload) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(income(b), income(a)))
	})
	for _, w := range queue {
		runs, err := d.Store.ProgramRuns(ctx, w.Program.ProgramID, now.Add(-restOf(w)))
		if err != nil {
			return nil, err
		}
		if !apart(m, w, runs) || hadIt(m, runs) {
			continue
		}
		if better, err := d.betterFor(ctx, m, w, runs, now); err != nil {
			return nil, err
		} else if better {
			continue
		}
		// Before the run is taken from the queue: if this fails, it stays there.
		job, err := d.job(ctx, w, "")
		if errors.Is(err, ErrNoJob) || errors.Is(err, store.ErrInvalidState) {
			d.jobFailed(w, err)
			continue
		}
		if err != nil {
			d.jobFailed(w, err)
			return nil, nil // the build-gateway is away
		}
		a := &store.Assignment{
			ID: uuid.NewString(), WorkloadID: w.ID, ProviderID: m.ProviderID, LatestStatus: store.StatusDispatched,
			CreatedAt: now, DeliveredAt: now, LastSeenAt: now, Deadline: now.Add(d.attemptTimeout), Image: w.Program.Image,
		}
		if err := d.Store.ClaimProgram(ctx, a); errors.Is(err, store.ErrInvalidState) {
			continue // somebody was faster, here or with another copy
		} else if err != nil {
			return nil, err
		}
		_ = d.Store.AppendEvent(ctx, store.Event{
			WorkloadID: w.ID, NewStatus: string(store.StatusDispatched), Note: "dispatched to " + m.ProviderID,
		})
		return &Handover{Attempt: a, Build: w, Job: job}, nil
	}
	return nil, nil
}

// betterFor reports whether w, a program that stays, waits for another computer than m: one that could
// take it now, if it has just ended on m, or if that one has been there for more hours.
func (d *D) betterFor(ctx context.Context, m store.Mac, w *store.Workload, runs []store.ProgramRun, now time.Time) (bool, error) {
	if w.Program.EndsAfterSecs > 0 || w.SubmittedByUserID == m.OwnerUserID || now.Sub(w.SubmittedAt) >= betterFirst {
		return false, nil
	}
	macs, err := d.Store.Macs(ctx, now.Add(-connectedFor))
	if err != nil {
		return false, err
	}
	ids := []string{m.ProviderID}
	for _, o := range macs {
		if o.ProviderID != m.ProviderID && programFit(o, w) == fits && apart(o, w, runs) && !hadIt(o, runs) {
			ids = append(ids, o.ProviderID)
		}
	}
	if len(ids) > 1 && lostIt(m, runs) {
		return true, nil
	}
	hours, err := d.Store.HoursThere(ctx, ids, now.Add(-store.SteadyFor))
	if err != nil {
		return false, err
	}
	its := hours[m.ProviderID]
	return its < steadyHours && slices.ContainsFunc(ids, func(id string) bool { return hours[id] > its }), nil
}

// waitingProgram is Waiting for a program: its place among the programs, and what the computer that comes
// closest to taking it lacks.
func (d *D) waitingProgram(ctx context.Context, w *store.Workload) (place int, reason string, err error) {
	queue, err := d.queuedPrograms(ctx)
	if err != nil {
		return 0, "", err
	}
	macs, err := d.Store.Macs(ctx, d.now().Add(-connectedFor))
	if err != nil {
		return 0, "", err
	}
	runs, err := d.Store.ProgramRuns(ctx, w.Program.ProgramID, d.now().Add(-restOf(w)))
	if err != nil {
		return 0, "", err
	}
	best := 0
	for _, m := range macs {
		f := programFit(m, w)
		switch {
		case f == fits && !apart(m, w, runs):
			f = sameHome
		case f == fits && hadIt(m, runs):
			f = handedBack
		}
		best = max(best, slices.Index(programFits, f))
	}
	place = slices.IndexFunc(queue, func(q *store.Workload) bool { return q.ID == w.ID }) + 1
	return max(place, 1), waitingForProgram[programFits[best]], nil
}

// ProgramReport is what a computer says about a run.
type ProgramReport struct {
	Status store.Status
	// Stage comes with StatusRunning.
	Stage    string
	ExitCode int32
	Failure  string
	Note     string
	// Retry: the fault is at the computer, another one may do it.
	Retry bool
	// Ago is how long before this report the run has ended there. The computer could not say it earlier.
	Ago time.Duration
}

var stages = []string{"", store.StageFetching, store.StageStarting, store.StageReady}

// KnownStage reports whether a computer may say this about a run.
func KnownStage(s string) bool { return s != "" && slices.Contains(stages, s) }

// ReportProgram applies what a computer says about a run of a program. The customer pays from the first
// "ready" on (StartedAt) until the end (FinishedAt). A repeated final report is accepted without effect; one
// about a run that ended differently, or was given up, returns store.ErrInvalidState. What it says of an earlier
// end can only make the time shorter that the customer pays and its owner is paid for, so that is believed.
func (d *D) ReportProgram(ctx context.Context, workloadID, attemptID string, r ProgramReport) error {
	now := d.now()
	if r.Failure == failureGone {
		r.Failure = failureOwner // only this service says that nothing is heard of a computer
	}
	err := d.Store.UpdateAttempt(ctx, workloadID, attemptID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if a == nil {
			return nil, store.ErrNotFound
		}
		if a.LatestStatus.Terminal() || w.Status.Terminal() {
			if a.LatestStatus == r.Status && w.Result != nil && !w.Result.Abandoned {
				return nil, errUnchanged
			}
			return nil, store.ErrInvalidState
		}
		if a.DeliveredAt.IsZero() {
			a.DeliveredAt = now
		}
		heard := a.LastSeenAt
		a.LastSeenAt, a.Accepted = now, true
		if r.Status == store.StatusRunning {
			a.LatestStatus, w.Status = store.StatusRunning, store.StatusRunning
			// A report that was held up on the way does not turn it back.
			if slices.Index(stages, r.Stage) > slices.Index(stages, a.Stage) {
				a.Stage = r.Stage
			}
			if a.Stage == store.StageReady && w.StartedAt.IsZero() {
				w.StartedAt = now
			}
			return a, nil
		}
		// A computer that says after "ready" that another one should do it means the same as one whose
		// owner takes it back: the copy goes on elsewhere either way.
		wasReady, at := !w.StartedAt.IsZero(), now.Add(-max(r.Ago, 0))
		if r.Failure == failureOwner && !heard.IsZero() && heard.Before(at) {
			at = heard // also said when its ioGrid was killed and begins anew: then nobody knows how long it ran after this
		}
		retry := r.Retry && r.Status == store.StatusFailed && !wasReady
		// Whatever it says, it does not get again at once what it has not kept for long. But one whose owner has taken
		// it back for a moment, or whose ioGrid has begun anew, may go on with a program that was ready there. And a
		// program that ends has ended.
		back := !wasReady || r.Failure != failureOwner && at.Sub(w.StartedAt) < programWorked
		if byItself := r.Status == store.StatusSucceeded || r.Failure == failureProgram; byItself && w.Program.EndsAfterSecs > 0 {
			back = false
		}
		endProgram(w, a, r.Status, at, now, store.Result{ExitCode: r.ExitCode, Failure: r.Failure, Note: r.Note, Retry: retry, HandedBack: back})
		return a, nil
	})
	if errors.Is(err, errUnchanged) {
		return nil
	}
	if err != nil {
		return err
	}
	d.tellProgram(ctx, workloadID)
	return d.Store.AppendEvent(ctx, store.Event{WorkloadID: workloadID, NewStatus: string(r.Status), Note: r.Note})
}

// endProgram ends a run with its attempt. at is when it ended, which is what its customer pays for.
func endProgram(w *store.Workload, a *store.Assignment, st store.Status, at, now time.Time, res store.Result) {
	if at.Before(w.StartedAt) {
		at = w.StartedAt
	}
	res.TerminalStatus, res.CompletedAt = string(st), now
	w.Status, w.FinishedAt, w.Result = st, at, &res
	a.LatestStatus, a.RejectionReason = st, res.Note
}

// loseProgram ends a run whose computer is not to have it any more. It ends at the last sign of life.
func loseProgram(w *store.Workload, a *store.Assignment, why string, now time.Time) {
	endProgram(w, a, store.StatusFailed, cmp.Or(a.LastSeenAt, now), now, store.Result{ExitCode: -1, Failure: failureGone, Abandoned: true, Note: why})
}

// takeProgram is takeAway for a program.
func (d *D) takeProgram(ctx context.Context, a *store.Assignment, why string) error {
	err := d.Store.UpdateAttempt(ctx, a.WorkloadID, a.ID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if a == nil || w.Status.Terminal() || a.LatestStatus.Terminal() {
			return nil, errUnchanged
		}
		loseProgram(w, a, why, d.now())
		return a, nil
	})
	if errors.Is(err, errUnchanged) {
		return nil
	}
	if err == nil {
		d.tellProgram(ctx, a.WorkloadID)
	}
	return err
}

const (
	// togetherWithin: computers that were heard for the last time within so much of each other fell silent together.
	// Each asks every ten seconds, and a question waits as long for its answer.
	togetherWithin = 30 * time.Second
	// cutOffFor is how long the programs of computers that fell silent together stay where they are although others
	// are heard, which could take them.
	cutOffFor = 10 * time.Minute
)

// reachable says for how long the computers have been able to reach us: sweeping, or less if most of them were cut
// off meanwhile. The silence of a computer counts from then on, so their programs stay where they run.
func (d *D) reachable(ctx context.Context, now time.Time, sweeping time.Duration) (time.Duration, error) {
	macs, err := d.Store.Macs(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return 0, err
	}
	if cutOff(macs, now) {
		if now.Sub(d.cutOffUntil) > 2*SweepInterval {
			d.Log.Error("most computers fell silent at the same moment: their programs stay where they are, for the fault is likely ours")
		}
		d.cutOffUntil = now
	}
	return min(sweeping, now.Sub(d.cutOffUntil)), nil
}

// cutOff reports whether the computers cannot reach us, by those that were there in the last day: the computers of
// several owners fell silent within the same seconds, and more of them than are heard now. One owner may have one line,
// but several homes do not fail in the same moment. When nobody at all is heard, no other computer could take a program
// either, so that lasts until somebody is there again, and two computers are enough, whoever they belong to.
func cutOff(macs []store.Mac, now time.Time) bool {
	anybody := slices.ContainsFunc(macs, func(m store.Mac) bool { return now.Sub(later(m.LastPollAt, m.ProgramPollAt)) < connectedFor })
	last := map[string]time.Time{}
	for _, m := range macs {
		who := m.OwnerUserID
		if !anybody {
			who = m.ProviderID
		}
		if at := later(m.LastPollAt, m.ProgramPollAt); who != "" && at.After(last[who]) {
			last[who] = at
		}
	}
	heard := 0
	var silent []time.Time
	for _, at := range last {
		if now.Sub(at) < connectedFor {
			heard++
		} else {
			silent = append(silent, at)
		}
	}
	slices.SortFunc(silent, time.Time.Compare)
	for i, from := range silent {
		n := 0
		for _, at := range silent[i:] {
			if at.Sub(from) <= togetherWithin {
				n++
			}
		}
		newest := silent[i+n-1]
		if n >= 2 && n > heard && (heard == 0 || now.Sub(newest) < cutOffFor) {
			return true
		}
	}
	return false
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// sweepProgram is sweepAttempt for a run. sweeping is how long the computers have been able to reach us.
func sweepProgram(w *store.Workload, a *store.Assignment, now time.Time, sweeping time.Duration) (*store.Assignment, string) {
	if a == nil || a.LatestStatus.Terminal() {
		// In the queue. One that stays waits until a computer comes or its customer stops it.
		if w.Program.EndsAfterSecs == 0 || sweeping < RestartGrace || now.Before(w.SubmittedAt.Add(PlaceWithin)) {
			return nil, ""
		}
		return nil, giveUp(w, store.StatusRejected, now, fmt.Sprintf("no computer could take the program within %d hours; start it again", int(PlaceWithin.Hours())))
	}
	begun := a.LatestStatus == store.StatusRunning
	silent := min(sweeping, now.Sub(a.LastSeenAt))
	switch ran := now.Sub(w.StartedAt); {
	case !begun && a.LastSeenAt.Equal(a.DeliveredAt) && silent >= AskAgainWithin:
		loseProgram(w, a, "the computer has not been heard of since it was given the program", now)
	case silent >= ProgramSilentLimit:
		loseProgram(w, a, "its computer went away", now)
	case sweeping < programEndsWithin:
		// It may just be telling what it could not tell before.
		return nil, ""
	case w.StartedAt.IsZero() && now.Sub(a.DeliveredAt) >= programReadyWithin:
		endProgram(w, a, store.StatusFailed, now, now, store.Result{ExitCode: -1, Failure: "ready", Abandoned: true, Retry: true, HandedBack: true,
			Note: "the program was not ready on its computer within 3 hours"})
	case !w.StartedAt.IsZero() && w.Program.EndsAfterSecs > 0 && ran >= w.Program.Ends()+programEndsWithin:
		endProgram(w, a, store.StatusTimedOut, w.StartedAt.Add(w.Program.Ends()), now, store.Result{ExitCode: -1, Failure: "time", Abandoned: true,
			Note: "its time was up"})
	default:
		return nil, ""
	}
	return a, w.Result.Note
}

// tellProgram tells build-gateway that something has changed about a run. It then asks what. Nothing is
// lost if it does not hear this: it asks by itself from time to time.
func (d *D) tellProgram(ctx context.Context, workloadID string) {
	if d.TellProgram == nil {
		return
	}
	w, err := d.Store.GetWorkload(ctx, workloadID)
	if err == nil {
		err = d.TellProgram(ctx, w.Labels["build_id"])
	}
	if err != nil {
		d.Log.Warn("news of a program not passed on", slog.String("workload_id", workloadID), slog.String("error", err.Error()))
	}
}
