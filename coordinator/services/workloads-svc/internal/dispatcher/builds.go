package dispatcher

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// Builds for the iPhone and for Android wait in one queue, and the Macs fetch them (ADR 0003,
// docs/contracts/builds-v1): with its poll a Mac gets the first build that it can run, see
// Poll. Sweep brings each build that is not finished to an end.
//
// Builds outlive the process that dispatched them (#843), so everything about
// them is decided from the store and never from memory. Every change locks the
// build against all other replicas.
//
// The rule that keeps a build from being paid twice: only one attempt counts at a
// time, and only the first final report on it. A build leaves its Mac for another
// one only through giveBack, and once it has run, only one time.
//
// Customers' programs are in programs.go.
const (
	// SweepInterval is how often every replica runs Sweep.
	SweepInterval = 15 * time.Second
	// PlaceWithin is how long a build waits for a Mac; after that it is rejected. One
	// that a Mac gave back waits at least WaitAgain more.
	PlaceWithin = 24 * time.Hour
	WaitAgain   = 8 * time.Hour
	// ProviderSilentLimit is how long a provider holding a build may go
	// without a poll or a report (it polls every 10s, also while building).
	ProviderSilentLimit = 15 * time.Minute
	// AskAgainWithin is for the first question after a build was handed over. That it
	// comes says that the answer has arrived: a Mac may have gone without a word while
	// its question was on the way or waited (lid closed, network lost), and somebody who
	// opens a phone sits there. It is three questions, and the check before one of them.
	AskAgainWithin = 30 * time.Second
	// SilentBeforeBegin is ProviderSilentLimit for a build that has not begun: another Mac loses
	// nothing with it. A laptop that falls asleep asks once or twice more before it is gone. It is
	// nine questions, and also of a Mac that loads an image or starts a virtual machine they come.
	SilentBeforeBegin = 90 * time.Second
	// StaysFor is how long a Mac that was away has to be back before it gets a build. One that
	// sleeps wakes for some seconds now and then, and begins to ask as if it were awake.
	StaysFor = time.Minute
	// saysItAnew is how long after the end of a build a Mac may still say what was true while it ran. It looks
	// at its disk once the build is gone, and asks every ten seconds.
	saysItAnew = time.Minute
	// BeginWithin and ReportWithin bound a build that a live Mac forgot. Until it
	// begins it may load an image for three hours, and other builds may be before it.
	// Then it ends the build itself after Workload.Timeout; what it does after that,
	// such as deleting the VM, takes less than ReportWithin.
	BeginWithin  = 8 * time.Hour
	ReportWithin = 20 * time.Minute
	// RestartGrace is how long a replica must have been sweeping without an
	// error before it gives a build up. Daemons need that time to reconnect
	// and to deliver what they could not report while the service was away.
	RestartGrace = 5 * time.Minute
	// connectedFor is how long a Mac counts as connected after its last poll. After that it was away.
	connectedFor = time.Minute
	// maxNotBegun is how often a build may come back from Macs that did not even
	// begin it. That is no fault of the build, so it does not count as its one return.
	maxNotBegun = 5
	// minProtocol is ADR 0003. A program from before that reads neither the time limit
	// nor what is to be returned, and may begin without a word.
	minProtocol = 2
	// minGuard is what a computer needs for a customer's program: no way from an image into the home of its owner, no
	// words of the customer in its log, no swap and no crash dump (docs/adr/0022). Our own models are no such program.
	minGuard = 1
	// A Mac that did not begin the last restAfter builds with an image gets none with
	// that image for restFor. restLook attempts are looked at for that.
	restAfter = 3
	restFor   = 30 * time.Minute
	restLook  = 100
	// buildsFirstAfter: with DemosFirst a build that has waited this long goes before the demos.
	// It is as long as a visitor waits at most for his demo (WaitFor of the build-gateway).
	buildsFirstAfter = 30 * time.Minute
)

// DemosWait says when the machines of demos (ADR 0006) go behind the builds that wait, or in
// front of them: at a demo a person sits and looks at the screen, a build runs by itself.
type DemosWait string

const (
	// DemosWaitOneMac: while no more than one connected Mac can run the demo and a build that waits.
	DemosWaitOneMac DemosWait = "one-mac"
	DemosWaitAlways DemosWait = "always"
	DemosWaitNever  DemosWait = "never"
	// DemosFirst: a demo gets the next free Mac, until a build has waited for buildsFirstAfter.
	// Builds that run go on to their end.
	DemosFirst DemosWait = "first"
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
	Removed     bool   `json:"removed"` // by its owner
	// MustHave is a version of iogridd without which it gets nothing new, and Cut: it also loses
	// what it has (docs/adr/0012).
	MustHave string `json:"must_have"`
	Cut      bool   `json:"cut"`
	Paused   bool   `json:"paused"` // by its owner on the website
	Held     bool   `json:"held"`   // by an administrator
	// SetUpAt is when the machine was set up again, zero if it never was. The program that is there since then knows
	// nothing of what came before.
	SetUpAt time.Time `json:"set_up_at"`
	// Country is where the address of the machine is, two capital letters, "" if nobody knows.
	Country string `json:"country"`
	// Programs: its owner has said yes to the terms that name programs of others and AI. Until then only the owner's own go
	// there. nil: providers-svc is from before that question; then no new ones go there, and those that run go on.
	Programs *bool `json:"programs"`
}

// agreed: programs of others may go there.
func (t Trust) agreed() bool { return t.Programs != nil && *t.Programs }

// mustLeave says why this program must not go on there, or nothing. A machine that an administrator has stopped keeps
// what comes to an end by itself. A program that stays for as long as its customer wants would never leave, and
// customers would go on to be sent to it.
func (t Trust) mustLeave(w *store.Workload) string {
	switch {
	case w.Type != store.TypeProgram || t.ofItsOwner(w):
	case t.Programs != nil && !*t.Programs:
		return "its computer is not for programs any more"
	case t.Held && t.OwnerUserID != "" && w.Program.EndsAfterSecs == 0:
		return "ioGrid has stopped its computer"
	}
	return ""
}

func (t Trust) ofItsOwner(w *store.Workload) bool {
	return t.OwnerUserID != "" && w.SubmittedByUserID == t.OwnerUserID
}

// nothingNew says why a machine gets nothing new, or nothing. What runs there goes to its end.
func (t Trust) nothingNew() string {
	switch {
	case t.MustHave != "":
		return preparingWord + "it needs version " + t.MustHave + " of ioGrid's program first"
	case t.Held:
		return "ioGrid has stopped this machine; its page on the website says why"
	case t.Paused:
		return "you have paused this machine on the website"
	}
	return ""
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
	notOffered
	oldMacOS
	notTrusted
	oldProgram
	noVM
	cannotBuild
	noRoom
	noMemory
	phones // it could run the build if no demo ran there, see inTheWay
	preparing
	fits
)

// preparingWord begins the cannot_build of a Mac that is getting ready by itself, for
// example while it makes its image.
const preparingWord = "preparing: "

// fullWord begins the cannot_build of a Mac whose disk has too little space free (too_little_space in
// daemon/crates/workload-ios/src/mac.rs). Its program says the same when it is one of our builds that takes
// the space. fullOfBuilds stands in its place then, see connected.
const (
	fullWord     = "too little space: "
	fullOfBuilds = "a build that runs there takes the space"
)

// takenByPhones: a phone runs until the one who uses it ends it, so nobody knows when that is.
// It does not say whose phones they are.
const takenByPhones = "all places are taken by phones in use"

// waitingFor is what the customer reads about a build that waits.
func waitingFor(w *store.Workload, f fit) string {
	if f == notOffered && w.Demo() && w.Type == store.TypeIOSBuild {
		return "the connected Macs take no iPhones that somebody opens"
	}
	switch w.Type {
	case store.TypeAndroidBuild:
		return waitingForAndroid[f]
	case store.TypeProgram:
		return waitingForProgram[f]
	}
	return waitingForIOS[f]
}

var waitingForIOS = map[fit]string{
	noMac:       "no Mac is connected",
	notOffered:  "the connected Macs take no builds for the iPhone",
	oldMacOS:    "the macOS of the connected Macs is too old for this Xcode version",
	notTrusted:  "no trusted Mac is connected; private code and secrets go to trusted Macs only",
	oldProgram:  "the program on the connected Macs is too old; it waits for one that is updated",
	noVM:        "the connected Macs build without a virtual machine, which is only for builds of their owners without a signing certificate",
	cannotBuild: "the Macs that could run it have a problem at the moment",
	noRoom:      "the Macs that could run it cannot load the image of this Xcode version at the moment",
	noMemory:    "the Macs that could run it have no memory free for it at the moment",
	phones:      takenByPhones + "; it starts when one is ended",
	preparing:   "a Mac is being prepared for builds; it waits until that is done",
	fits:        "it waits for a free Mac",
}

var waitingForAndroid = map[fit]string{
	noMac:       "no machine is connected",
	notOffered:  "no machine for Android is connected",
	notTrusted:  "no trusted machine for Android is connected; private code and secrets go to trusted machines only",
	oldProgram:  "the program on the connected machines is too old; it waits for one that is updated",
	noVM:        "the connected machines have no virtual machine for each build",
	cannotBuild: "the machines that could run it have a problem at the moment",
	noRoom:      "the machines that could run it do not have the image for Android yet",
	noMemory:    "the connected machines have too little memory for it",
	phones:      takenByPhones + "; it starts when one is ended",
	preparing:   "a machine is being prepared for builds; it waits until that is done",
	fits:        "it waits for a free machine",
}

// entrusted is the part of fits that is about what a Mac may see and what it understands. It
// is checked again each time a build is handed over: a program that knows no platforms would
// take an Android build for one of its own.
func entrusted(m store.Mac, w *store.Workload) fit {
	switch {
	case !m.Takes(w.Platform()), m.NoPhones && w.Demo():
		return notOffered
	case w.NeedsTrustedMac() && !m.Trusted:
		return notTrusted
	case m.Protocol < minProtocol:
		return oldProgram
	// How a Mac makes its builds says nothing about the place that it has for programs.
	case w.Type != store.TypeProgram && m.Native && (w.NeedsVM() || !nativeAllowed(m, w)):
		return noVM
	}
	return fits
}

// nativeAllowed: without a VM a build could read everything on the Mac, also what the
// next build brings, so that is only for builds of the owner. That the Mac is trusted
// changes nothing: it speaks for the Mac, not for the strangers whose builds it runs.
func nativeAllowed(m store.Mac, w *store.Workload) bool {
	return w.Type == store.TypeIOSBuild && m.OwnerUserID != "" && m.OwnerUserID == w.SubmittedByUserID
}

func (d *D) fits(m store.Mac, w *store.Workload) fit {
	_, f := d.imageFor(m, w)
	return f
}

// imageFor returns the image with which m comes closest to running w, and how close that is.
// Of several that would do, one that it has goes before one that it would have to load first.
func (d *D) imageFor(m store.Mac, w *store.Workload) (store.AnyOf, fit) {
	var best store.AnyOf
	closest := noMac
	for _, one := range w.AnyOf() {
		f := d.fitsWith(m, w, one.Image)
		if f > closest || f == closest && slices.Contains(m.Images, one.Image) && !slices.Contains(m.Images, best.Image) {
			best, closest = one, f
		}
	}
	return best, closest
}

func (d *D) fitsWith(m store.Mac, w *store.Workload, image string) fit {
	needs := workloadToRequest(w)
	needs.RequiredMacosVersion = scheduler.RequiredMacosForTartImage(image)
	if m.Takes(w.Platform()) && w.Type == store.TypeIOSBuild && d.Scheduler.MatchCapability(scheduler.ProviderSnapshot{
		SupportedTypes: []string{store.TypeIOSBuild}, IOSBuildEnabled: true, Platform: "macos", HostMacosVersion: m.MacOS,
	}, needs) == 0 {
		return oldMacOS
	}
	if f := entrusted(m, w); f != fits {
		return f
	}
	// Before 0.1.7 the end of a long answer out of a machine with such an image could be lost, and nobody noticed. A program that
	// hears the switches is new enough.
	if v := needs.RequiredMacosVersion; w.Type == store.TypeIOSBuild && 0 < v && v < 26 && !m.Native && !m.Hears() {
		return oldProgram
	}
	if slices.Contains(m.CannotStart, image) {
		return cannotBuild
	}
	if strings.HasPrefix(m.CannotBuild, preparingWord) {
		return preparing
	}
	if m.CannotBuild != "" && m.CannotBuild != fullOfBuilds {
		return cannotBuild
	}
	// Only an image for the iPhone is loaded because of an order. That for Android is there or not. A Mac that cannot
	// build names no image. One that is full says that it takes Android only if it has that image.
	if (m.CannotFetch != "" || w.Type == store.TypeAndroidBuild) && !slices.Contains(m.Images, image) && m.CannotBuild == "" {
		return noRoom
	}
	if !hasMemory(m, w, 0) {
		return noMemory
	}
	return fits
}

// hasMemory reports whether a Mac has the memory for w beside machines that take taken MiB of it.
// A program that says nothing about memory runs builds for the iPhone alone, as many as it says.
func hasMemory(m store.Mac, w *store.Workload, taken int) bool {
	return w.BuildMemoryMiB() <= m.MemoryMiB-taken || w.Type == store.TypeIOSBuild && !m.SaysMemory
}

// load is what a Mac has at the moment.
type load struct {
	all, builds     int // builds are those that are no demo
	memory, ofDemos int // MiB of all, and of the demos among them
	programs        int // customers' programs and models of ours, which are in none of the others
}

// connected returns the Macs that have polled a moment ago, and what each of them has.
// MemoryMiB is here what a Mac can give once all of that has ended, and CannotBuild is fullOfBuilds if
// that is what fills its disk. So one that is only busy counts as one that can run a build. What a
// program takes is not in either: a program may stay for good.
func (d *D) connected(ctx context.Context) ([]store.Mac, map[string]load, error) {
	macs, err := d.Store.Macs(ctx, d.now().Add(-connectedFor))
	if err != nil {
		return nil, nil, err
	}
	live, err := d.Store.ListLiveBuilds(ctx)
	if err != nil {
		return nil, nil, err
	}
	loads := map[string]load{}
	for _, w := range live {
		if w.Status == store.StatusQueued {
			continue
		}
		attempts, err := d.Store.AssignmentsForWorkload(ctx, w.ID)
		if err != nil {
			return nil, nil, err
		}
		if len(attempts) == 0 {
			continue
		}
		mac := attempts[len(attempts)-1].ProviderID
		l := loads[mac]
		if w.Type == store.TypeProgram {
			l.programs++
			loads[mac] = l
			continue
		}
		l.all++
		l.memory += w.BuildMemoryMiB()
		if w.Demo() {
			l.ofDemos += w.BuildMemoryMiB()
		} else {
			l.builds++
		}
		loads[mac] = l
	}
	for i, m := range macs {
		l := loads[m.ProviderID]
		macs[i].NoPhones = d.noPhones(ctx, m.ProviderID)
		macs[i].MemoryMiB += l.memory
		if !strings.HasPrefix(m.CannotBuild, fullWord) {
			continue
		}
		busy := l.all > 0
		if !busy {
			if busy, err = d.hasJustEnded(ctx, m.ProviderID); err != nil {
				return nil, nil, err
			}
		}
		if busy { // and there is no place beside what it has
			macs[i].CannotBuild, macs[i].MaxBuilds = fullOfBuilds, min(m.MaxBuilds, l.all)
		}
	}
	return macs, loads, nil
}

// hasJustEnded reports whether a build has ended on a Mac so short a time ago that the last words of the Mac may be
// from before.
func (d *D) hasJustEnded(ctx context.Context, providerID string) (bool, error) {
	last, err := d.Store.LastBuildAttempts(ctx, providerID, restLook)
	return slices.ContainsFunc(last, func(a store.BuildAttempt) bool { return d.now().Sub(a.LastSeenAt) < saysItAnew }), err
}

// Poll answers the poll of a Mac. active are all attempts it still has, handovers
// those it has not begun yet: the ones it was given before, and new ones from the
// queue as long as it has room. Both are only about what the poll asks for (store.Part):
// a Mac gives back what it does not know, so it must not hear of what its other half has.
func (d *D) Poll(ctx context.Context, m store.Mac) (active []string, handovers []Handover, err error) {
	live, err := d.Store.DeliverAssignments(ctx, m.ProviderID, m.Part(), m.Runs)
	if err != nil {
		return nil, nil, err
	}
	var queue []*store.Workload
	if m.Part() != store.PartPrograms {
		if queue, err = d.queued(ctx); err != nil {
			return nil, nil, err
		}
	}
	// Also if there is nothing to do: othersFirst and Waiting ask what it could take.
	t, trustErr := d.trust(ctx, m.ProviderID)
	if trustErr != nil {
		d.Log.Warn("not known whether the Mac is trusted",
			slog.String("provider_id", m.ProviderID), slog.String("error", trustErr.Error()))
	}
	if t.Removed {
		return nil, nil, d.takenOut(ctx, m.ProviderID)
	}
	if t.Cut {
		return nil, nil, d.release(ctx, m.ProviderID, "the %s had to get an urgent new version of ioGrid's program")
	}
	if live, err = d.setUpAgain(ctx, m.ProviderID, t, live); err != nil {
		return nil, nil, err
	}
	limit, err := d.limit(ctx, m.ProviderID)
	if err != nil {
		return nil, nil, err // it could be one that may not have what it asks for
	}
	if !limit.Allows(providerauth.KindProgram) {
		if live, err = d.withoutPrograms(ctx, live); err != nil || m.Part() == store.PartPrograms {
			return nil, nil, err
		}
	}
	if limit != nil {
		if live, err = d.withoutPhones(ctx, live); err != nil {
			return nil, nil, err
		}
	}
	m = within(limit, m)
	if why := t.nothingNew(); why != "" {
		m.CannotBuild = why // whatever its program says of itself
		m.Program = store.Offer{}
	}
	// Without an answer nobody is trusted here, and the store keeps what was known: the copies of a program are kept
	// apart by it.
	m.Trusted, m.OwnerUserID, m.TrustUnknown, m.SetUpAt = t.Trusted, t.OwnerUserID, trustErr != nil, t.SetUpAt
	// Also of one that takes nothing new at the moment: its programs go on.
	if slices.Contains(m.Platforms, store.PlatformProgram) {
		m.Country = t.Country
	} else {
		m.Address = ""
	}
	now := d.now()
	resting, err := d.resting(ctx, m.ProviderID, now)
	if err != nil {
		return nil, nil, err
	}
	m.CannotStart = append(m.CannotStart, resting...)
	m.LastPollAt = now
	if m.BackAt, err = d.backAt(ctx, m.ProviderID, now); err != nil {
		return nil, nil, err
	}
	if m.CannotBuild == "" && now.Sub(m.BackAt) < StaysFor {
		m.CannotBuild = preparingWord + "it was away and is back since a moment; builds come after a minute"
	}
	offer := m.Program
	if trustErr == nil && !t.agreed() {
		m.Program = store.Offer{} // for everybody else it is no computer for programs
	}
	if err := d.Store.SaveMac(ctx, &m); err != nil {
		return nil, nil, err
	}

	// MiB of all builds that it has, of those that it has begun, and of the demos among them all. builds are
	// how many it has: a customer's program needs memory like them, and takes no place of theirs.
	needed, begun, ofDemos, builds := 0, 0, 0, 0
	has := func(w *store.Workload) {
		needed += w.BuildMemoryMiB()
		if w.Type != store.TypeProgram {
			builds++
		}
		if w.Demo() {
			ofDemos += w.BuildMemoryMiB()
		}
	}
	for _, a := range live {
		w, err := d.Store.GetWorkload(ctx, a.WorkloadID)
		if err != nil {
			return nil, nil, err
		}
		if why := t.mustLeave(w); why != "" {
			if err := d.takeProgram(ctx, a, why); err == nil {
				continue
			}
		}
		if a.LatestStatus != store.StatusDispatched {
			if w.Type == store.TypeProgram && trustErr == nil && w.NeedsTrustedMac() && !m.Trusted {
				// It may stay for months, so it does not go on where a computer has lost its mark.
				if err := d.takeProgram(ctx, a, "its computer is not a checked one any more"); err == nil {
					continue
				}
			}
			active = append(active, a.ID)
			has(w)
			begun += w.BuildMemoryMiB()
			continue
		}
		if t.nothingNew() != "" {
			d.takeAway(ctx, w, a, waitingFor(w, preparing))
			continue
		}
		if f := entrusted(m, w); f != fits && trustErr == nil {
			d.takeAway(ctx, w, a, waitingFor(w, f))
			continue
		} else if f == fits {
			job, err := d.job(ctx, w, cmp.Or(a.Image, w.BuildImage()))
			if err == nil {
				handovers = append(handovers, Handover{Attempt: a, Build: w, Job: job, NativeAllowed: nativeAllowed(m, w)})
			} else {
				d.jobFailed(w, err)
			}
		}
		active = append(active, a.ID)
		has(w)
	}

	// whole is the Mac when nothing runs there, and free what is left of it in this answer. The
	// Mac may still be busy with a build that is over here, or it may not have got the answer
	// with one that is on its way: the smaller number counts. A program that says only what is
	// free may have taken such a build off or not. Then the next one waits until it has begun.
	whole, free := m, m
	if whole.MemoryMiB = m.MachinesMiB; whole.MemoryMiB == 0 {
		whole.MemoryMiB = m.MemoryMiB + begun
	}
	free.MemoryMiB = min(m.MemoryMiB, whole.MemoryMiB-needed)

	room := d.room(m)
	var before []*store.Workload // those that wait until this Mac has memory for them
	var macs []store.Mac
	var loads map[string]load
	if len(queue) > 0 && builds < room {
		if macs, loads, err = d.connected(ctx); err != nil {
			return nil, nil, err
		}
	}
	for _, w := range queue {
		if builds >= room {
			break
		}
		if d.fits(whole, w) != fits {
			continue
		}
		if wait, err := d.othersFirst(ctx, m, w, macs, loads); err != nil {
			return nil, nil, err
		} else if wait {
			continue
		}
		// One goes past those only if it will also fit beside each of them. So nothing that
		// comes later takes the memory for which a build waits. But if that is with a demo, nobody
		// knows when it is free, and until then a build takes nothing from the one that waits.
		// Once the demo has ended, builds are in its way too: then none goes past any more.
		inTheWay := func(b *store.Workload) bool {
			return !hasMemory(whole, w, b.BuildMemoryMiB()) && (w.Demo() || hasMemory(whole, b, ofDemos))
		}
		if d.fits(free, w) != fits && hasMemory(whole, w, needed) {
			// It waits only until the Mac has deleted a machine whose order is over. That memory
			// is for it: in its next poll the Mac has it, so nothing from behind it goes now.
			break
		}
		if d.fits(free, w) != fits || slices.ContainsFunc(before, inTheWay) {
			before = append(before, w)
			continue
		}
		// Before the build is taken from the queue: if this fails, it stays there.
		image, _ := d.imageFor(free, w)
		job, err := d.job(ctx, w, image.Image)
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
			CreatedAt: now, DeliveredAt: now, LastSeenAt: now, Deadline: now.Add(d.attemptTimeout), Image: image.Image,
		}
		// Not room: another poll of this Mac may have given away the same memory meanwhile.
		if err := d.Store.ClaimBuild(ctx, a, builds+1); errors.Is(err, store.ErrInvalidState) {
			// Another Mac was faster, or another poll of this one: then what was read above, and
			// what waits there for memory, holds no more. The next poll sees it.
			break
		} else if err != nil {
			return nil, nil, err
		}
		_ = d.Store.AppendEvent(ctx, store.Event{
			WorkloadID: w.ID, NewStatus: string(store.StatusDispatched), Note: "dispatched to " + m.ProviderID,
		})
		active = append(active, a.ID)
		handovers = append(handovers, Handover{Attempt: a, Build: w, Job: job, NativeAllowed: nativeAllowed(m, w)})
		free.MemoryMiB -= w.BuildMemoryMiB()
		has(w)
	}
	// What it can give to a program it has said before it knew of these.
	if len(handovers) == 0 && trustErr == nil {
		m.Program = offer
		if h, err := d.programFor(ctx, m, t); err != nil {
			return nil, nil, err
		} else if h != nil {
			active, handovers = append(active, h.Attempt.ID), append(handovers, *h)
		}
	}
	return active, handovers, nil
}

// kindOf names the platforms as a limit does.
var kindOf = map[string]string{
	store.PlatformIOS: providerauth.KindIOSBuild, store.PlatformAndroid: providerauth.KindAndroidBuild, store.PlatformProgram: providerauth.KindProgram,
}

// within is a Mac that takes of what it says only what its limit allows. A limit names builds, and a phone that
// somebody opens is none: it runs a stranger's app until he ends it.
func within(limit providerauth.Limit, m store.Mac) store.Mac {
	if limit == nil {
		return m
	}
	m.NoPhones = true
	if m.Platforms == nil {
		m.Platforms = []string{store.PlatformIOS}
	}
	m.Platforms = slices.DeleteFunc(slices.Clone(m.Platforms), func(p string) bool { return !limit.Allows(kindOf[p]) })
	return m
}

// noPhones is what within says of a Mac that is not asking now. If nobody can say it, no phone waits for that Mac.
func (d *D) noPhones(ctx context.Context, providerID string) bool {
	limit, err := d.limit(ctx, providerID)
	return err != nil || limit != nil
}

// withoutPrograms takes all customers' programs from a machine that may have none, and returns the rest of what it has.
func (d *D) withoutPrograms(ctx context.Context, live []*store.Assignment) (rest []*store.Assignment, err error) {
	for _, a := range live {
		w, err := d.Store.GetWorkload(ctx, a.WorkloadID)
		if err != nil {
			return nil, err
		}
		if w.Type != store.TypeProgram {
			rest = append(rest, a)
		} else if err := d.takeProgram(ctx, a, "its computer is not for programs any more"); err != nil {
			return nil, err
		}
	}
	return rest, nil
}

// withoutPhones is withoutPrograms for the phones that people have opened. A build goes to its end, and a phone has none
// of its own.
func (d *D) withoutPhones(ctx context.Context, live []*store.Assignment) (rest []*store.Assignment, err error) {
	var phones []*store.Assignment
	for _, a := range live {
		w, err := d.Store.GetWorkload(ctx, a.WorkloadID)
		if err != nil {
			return nil, err
		}
		if w.Demo() {
			phones = append(phones, a)
		} else {
			rest = append(rest, a)
		}
	}
	return rest, d.takeAll(ctx, phones, "the %s is not for phones any more")
}

// backAt tells since when a Mac that asks now is back, zero if it never was away. One that nobody knows yet
// was not away.
func (d *D) backAt(ctx context.Context, providerID string, now time.Time) (time.Time, error) {
	last, err := d.Store.Mac(ctx, providerID)
	if errors.Is(err, store.ErrNotFound) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if now.Sub(later(last.LastPollAt, last.ProgramPollAt)) >= connectedFor {
		return now, nil
	}
	return last.BackAt, nil
}

// room is how many builds a Mac gets at a time.
func (d *D) room(m store.Mac) int { return max(min(m.MaxBuilds, d.BuildsPerMac), 1) }

// resting returns the images with which a Mac gets no build for a while. Its own
// program says itself when no VM starts; this is for a Mac that goes on asking.
//
// Two things keep a customer from stopping a Mac for all others. Only different builds
// count: one that can begin nowhere comes to the same Mac again and again. And each
// image counts by itself: that one of them does not start says nothing about the others.
func (d *D) resting(ctx context.Context, providerID string, now time.Time) ([]string, error) {
	last, err := d.Store.LastBuildAttempts(ctx, providerID, restLook)
	if err != nil {
		return nil, err
	}
	var out []string
	known := map[string]bool{}               // images about which nothing older matters
	notBegun := map[string]map[string]bool{} // builds by image
	for _, a := range last {
		if a.LastSeenAt.IsZero() {
			continue // the Mac was away and never had it, which says nothing about the image
		}
		if known[a.Image] || !a.Began() && (a.LatestStatus == store.StatusDispatched || a.LatestStatus == store.StatusCancelled) {
			continue // or it says nothing
		}
		builds := notBegun[a.Image]
		if a.Began() || builds == nil && now.Sub(a.LastSeenAt) >= restFor {
			known[a.Image] = true
			continue
		}
		if builds == nil {
			builds = map[string]bool{}
			notBegun[a.Image] = builds
		}
		builds[a.WorkloadID] = true
		if len(builds) == restAfter {
			known[a.Image] = true
			out = append(out, a.Image)
		}
	}
	return out, nil
}

// othersFirst reports whether a build waits for another Mac than m, of the connected ones: as long as
// one could run it and has not had it, also if that one is busy with builds. A build that came back waits
// so for one that is new to it. And on a Mac that serves a program, such as a voice that people talk to, a
// build may push that out: so it waits for one that serves none, and m takes it only when there is none.
// Nobody knows when a demo ends, so a Mac on which only demos are in the way is none, and a demo
// waits only for a Mac that has room for it now.
func (d *D) othersFirst(ctx context.Context, m store.Mac, w *store.Workload, macs []store.Mac, loads map[string]load) (bool, error) {
	serves := loads[m.ProviderID].programs > 0
	if w.GivenBackAt.IsZero() && !serves {
		return false, nil
	}
	attempts, err := d.Store.AssignmentsForWorkload(ctx, w.ID)
	if err != nil {
		return false, err
	}
	had := map[string]bool{}
	for _, a := range attempts {
		had[a.ProviderID] = true
	}
	if !had[m.ProviderID] && !serves {
		return false, nil
	}
	return slices.ContainsFunc(macs, func(o store.Mac) bool {
		l := loads[o.ProviderID]
		if had[o.ProviderID] || !had[m.ProviderID] && l.programs > 0 {
			return false
		}
		// Builds may go before a demo there, one after the other, while m is free.
		if w.Demo() && d.roomFor(o, l, w) == 0 {
			return false
		}
		return d.fitsAfterBuilds(o, l, w) == fits
	}), nil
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

// trust asks providers-svc about a machine. If that does not answer, there is an error, and with it
// what held the machine back in the last answer (MustHave, Paused, Held), and nothing else of it. That counts
// until the next answer, however long it takes; a service that has just started has had no answer yet
// and holds nothing back, so then only the pause that the program itself knows of counts.
func (d *D) trust(ctx context.Context, providerID string) (Trust, error) {
	if d.Trust == nil {
		return Trust{}, nil // then nobody is trusted
	}
	t, err := d.Trust(ctx, providerID)
	if err != nil {
		if last, ok := d.heldBack.Load(providerID); ok {
			return last.(Trust), err
		}
		return Trust{}, err
	}
	if t.nothingNew() != "" {
		d.heldBack.Store(providerID, Trust{MustHave: t.MustHave, Paused: t.Paused, Held: t.Held})
	} else {
		d.heldBack.Delete(providerID)
	}
	return t, nil
}

// job asks the build-gateway for what a Mac gets besides the old fields. It returns nil
// for a build that did not come from there. The version in it is that of the image which the
// Mac gets: it ends a build whose two do not go together.
func (d *D) job(ctx context.Context, w *store.Workload, image string) (map[string]json.RawMessage, error) {
	id := w.Labels["build_id"]
	if w.Type == store.TypeProgram {
		if d.ProgramJob == nil {
			return nil, ErrNoJob
		}
		return d.ProgramJob(ctx, id)
	}
	if id == "" || d.Job == nil {
		return nil, nil
	}
	job, err := d.Job(ctx, id)
	if version := w.VersionOf(image); err == nil && job != nil && version != "" {
		job["xcode_version"], err = json.Marshal(version)
	}
	return job, err
}

func (d *D) jobFailed(w *store.Workload, err error) {
	d.Log.Warn("build not handed over", slog.String("workload_id", w.ID), slog.String("error", err.Error()))
}

// takeAway ends an attempt that the Mac has not begun and must not have any more.
func (d *D) takeAway(ctx context.Context, w *store.Workload, a *store.Assignment, why string) {
	var back bool
	var err error
	if w.Type == store.TypeProgram {
		err = d.takeProgram(ctx, a, why)
	} else if back, err = d.GiveBack(ctx, a.WorkloadID, a.ID, why); err == nil && !back {
		err = d.Report(ctx, a.WorkloadID, a.ID, store.StatusFailed, why, &store.Result{ExitCode: -1, Abandoned: true})
	}
	if err != nil {
		d.Log.Warn("attempt not taken away", slog.String("attempt_id", a.ID), slog.String("error", err.Error()))
	}
}

// queued returns the queue of the builds and phones, the next one first.
func (d *D) queued(ctx context.Context) ([]*store.Workload, error) {
	live, err := d.Store.ListLiveBuilds(ctx)
	if err != nil {
		return nil, err
	}
	queue := slices.DeleteFunc(live, func(w *store.Workload) bool {
		return w.Status != store.StatusQueued || w.Type == store.TypeProgram
	})
	if d.DemosWait == DemosWaitNever || !slices.ContainsFunc(queue, (*store.Workload).Demo) {
		return queue, nil
	}
	var macs []store.Mac
	if d.DemosWait == DemosWaitOneMac {
		if macs, _, err = d.connected(ctx); err != nil {
			return nil, err
		}
		// One that can run none of the builds that wait, like a Mac with 8 GB, is no second one for them. Where no
		// Mac can, they stay in front: that keeps nobody from a demo, and a Mac that comes back begins with them.
		macs = slices.DeleteFunc(macs, func(m store.Mac) bool {
			return !slices.ContainsFunc(queue, func(w *store.Workload) bool { return !w.Demo() && d.fits(m, w) == fits })
		})
	}
	// One Mac may be all that there is for one platform, and there are more for the other.
	var byArrival, demos []*store.Workload
	for _, w := range queue {
		able := 0
		if w.Demo() {
			for _, m := range macs {
				if d.fits(m, w) == fits {
					able++
				}
			}
		}
		if w.Demo() && able <= 1 {
			demos = append(demos, w)
		} else {
			byArrival = append(byArrival, w)
		}
	}
	n := len(byArrival)
	if d.DemosWait == DemosFirst { // before the builds that have not waited long enough yet
		for n > 0 && d.now().Sub(byArrival[n-1].SubmittedAt) <= buildsFirstAfter {
			n--
		}
	}
	return slices.Insert(byArrival, n, demos...), nil
}

// Waiting tells the place of a queued build, 1 for the next one, and what it
// waits for. One before it that none of the Macs for it can run takes none of them, so it does not count.
func (d *D) Waiting(ctx context.Context, w *store.Workload) (place int, reason string, err error) {
	if w.Type == store.TypeProgram {
		return d.waitingProgram(ctx, w)
	}
	queue, err := d.queued(ctx)
	if err != nil {
		return 0, "", err
	}
	macs, loads, err := d.connected(ctx)
	if err != nil {
		return 0, "", err
	}
	reason, place = waitingFor(w, d.closest(macs, loads, w)), 1
	forIt := slices.DeleteFunc(macs, func(m store.Mac) bool { return d.fits(m, w) != fits })
	// A build that has just left the queue is not in it: then it was the first.
	for _, q := range queue[:max(slices.IndexFunc(queue, func(q *store.Workload) bool { return q.ID == w.ID }), 0)] {
		if d.runs(forIt, q) {
			place++
		}
	}
	return place, reason, nil
}

// runs says whether one of these Macs can run w. While there is none, nobody knows what the next one can.
func (d *D) runs(macs []store.Mac, w *store.Workload) bool {
	return len(macs) == 0 || slices.ContainsFunc(macs, func(m store.Mac) bool { return d.fits(m, w) == fits })
}

// fitsAfterBuilds is what fits says about one of the connected Macs, or phones if that one could
// run w but has no place for it before a demo ends, whatever builds end there.
func (d *D) fitsAfterBuilds(m store.Mac, l load, w *store.Workload) fit {
	f := d.fits(m, w)
	if f == fits && (l.all-l.builds >= d.room(m) || !hasMemory(m, w, l.ofDemos)) {
		return phones
	}
	return f
}

// inTheWay is what fitsAfterBuilds says about the Mac that comes closest to running w.
func (d *D) inTheWay(ctx context.Context, w *store.Workload) (fit, error) {
	macs, loads, err := d.connected(ctx)
	if err != nil {
		return noMac, err
	}
	return d.closest(macs, loads, w), nil
}

func (d *D) closest(macs []store.Mac, loads map[string]load, w *store.Workload) fit {
	best := noMac
	for _, m := range macs {
		best = max(best, d.fitsAfterBuilds(m, loads[m.ProviderID], w))
	}
	return best
}

// NoneCan says that none of the connected Macs can run w, whatever ends on them: whoever waits for it is not in a line.
func (d *D) NoneCan(ctx context.Context, w *store.Workload) (bool, error) {
	f, err := d.inTheWay(ctx, w)
	return err == nil && f < noMemory, err
}

// BuildsBefore tells how many builds go before w, the machine of a demo: the ones that the
// Macs for it have, unless one of these has room, and the ones that wait and that such a Mac
// gets first. Of several Macs the first one that ends its build takes the next in the line, so
// what they have counts as one, and each more that has room takes one of those that wait. next is
// the same number for a demo that has no machine ordered yet. A build that none of these Macs can
// run takes nothing from a demo, so it does not count.
func (d *D) BuildsBefore(ctx context.Context, w *store.Workload) (before, next int, err error) {
	queue, err := d.queued(ctx)
	if err != nil {
		return 0, 0, err
	}
	macs, loads, err := d.connected(ctx)
	if err != nil {
		return 0, 0, err
	}
	macs = slices.DeleteFunc(macs, func(m store.Mac) bool { return d.fits(m, w) != fits })
	before = d.buildsInTheWay(macs, loads, w)
	next = before
	place := slices.IndexFunc(queue, func(q *store.Workload) bool { return q.ID == w.ID })
	// One that has room takes the demo now, whatever builds wait that only the others can run.
	forIt, forNext, room := macs, macs, 0
	for _, m := range macs {
		room += d.roomFor(m, loads[m.ProviderID], w)
	}
	free := slices.DeleteFunc(slices.Clone(macs), func(m store.Mac) bool { return d.roomFor(m, loads[m.ProviderID], w) == 0 })
	if room > 0 {
		forIt = free
	}
	if place >= 0 {
		room-- // w takes it, if it has no Mac yet, and the next one finds what is left
	}
	if room > 0 {
		forNext = free
	}
	for i, q := range queue {
		if q.Demo() {
			continue
		}
		if d.runs(forNext, q) {
			next++
		}
		if i < place && d.runs(forIt, q) {
			before++
		}
	}
	return max(before, 0), max(next, 0), nil
}

// buildsInTheWay is 1 when a build has to end before one of these Macs has room for w, 0 when there is
// room for one more, and one less for each further one.
func (d *D) buildsInTheWay(macs []store.Mac, loads map[string]load, w *store.Workload) int {
	room, n := 0, 0
	for _, m := range macs {
		l := loads[m.ProviderID]
		n += l.builds
		room += d.roomFor(m, l, w)
	}
	if room > 0 {
		return 1 - room
	}
	return min(n, 1)
}

// roomFor is how many more a Mac gets beside what it has, if w is the next one.
func (d *D) roomFor(m store.Mac, l load, w *store.Workload) int {
	if !hasMemory(m, w, l.memory) {
		return 0
	}
	return max(d.room(m)-l.all, 0)
}

// giveBack puts a build that its Mac cannot finish back in its place in the
// queue. begun: it may have run there. It returns false if that has happened too often.
func giveBack(w *store.Workload, a *store.Assignment, begun bool, why string, now time.Time) bool {
	count, most := &w.NotBegun, maxNotBegun
	if begun {
		count, most = &w.GivenBack, 1
	}
	if *count >= most {
		return false
	}
	*count++
	w.GivenBackAt = now
	requeue(w, a, why)
	return true
}

func requeue(w *store.Workload, a *store.Assignment, why string) {
	w.Status, w.StartedAt = store.StatusQueued, time.Time{}
	// Without DeliveredAt it counts as taken back, see waiting.
	a.LatestStatus, a.RejectionReason, a.DeliveredAt = store.StatusRejected, why, time.Time{}
}

// GiveBack is for a Mac that says that it did not do its part, and that another
// one can. It returns false if the build came back too often: then it has to
// end. Its errors are those of Report.
func (d *D) GiveBack(ctx context.Context, workloadID, attemptID, why string) (bool, error) {
	now, back := d.now(), false
	err := d.Store.UpdateAttempt(ctx, workloadID, attemptID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if w.Status.Terminal() || a.LatestStatus.Terminal() {
			return nil, store.ErrInvalidState
		}
		a.LastSeenAt = now
		if back = giveBack(w, a, a.LatestStatus == store.StatusRunning, why, now); !back {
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
		// The customer pays from StartedAt on. A Mac begins only after this report has
		// arrived, so without it nothing ran.
		if st == store.StatusRunning && w.StartedAt.IsZero() {
			w.StartedAt = now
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

// Sweep looks at every build that is not finished and gives it back or up when
// one of its limits has passed. Any number of replicas may run it at the same
// time.
func (d *D) Sweep(ctx context.Context) error {
	builds, err := d.Store.ListLiveBuilds(ctx)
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
	reachable := sweeping
	if slices.ContainsFunc(builds, func(w *store.Workload) bool { return w.Type == store.TypeProgram }) {
		if reachable, err = d.reachable(ctx, now, sweeping); err != nil {
			return err
		}
	}
	for _, w := range builds {
		able := sweeping
		if w.Type == store.TypeProgram {
			able = reachable
		}
		if err := d.sweepBuild(ctx, w, now, able); err != nil && !errors.Is(err, errUnchanged) {
			d.Log.Warn("sweep build failed",
				slog.String("workload_id", w.ID), slog.String("error", err.Error()))
		}
	}
	return d.SayIdle(ctx)
}

// sweepBuild is Sweep for one build. sweeping is how long this replica has been
// at it: for that long the daemons have been able to poll and report.
func (d *D) sweepBuild(ctx context.Context, listed *store.Workload, now time.Time, sweeping time.Duration) error {
	workloadID, onlyPhones := listed.ID, false
	program := listed.Type == store.TypeProgram
	if !program && listed.Status == store.StatusQueued && !now.Before(listed.SubmittedAt.Add(PlaceWithin)) {
		f, err := d.inTheWay(ctx, listed)
		if err != nil {
			return err
		}
		onlyPhones = f == phones
	}
	var event store.Event
	err := d.Store.UpdateAttempt(ctx, workloadID, "", func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		if w.Status.Terminal() {
			return nil, errUnchanged
		}
		var why string
		if program {
			a, why = sweepProgram(w, a, now, sweeping)
		} else {
			a, why = sweepAttempt(w, a, now, sweeping, d.attemptTimeout, onlyPhones)
		}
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
	if program {
		d.tellProgram(ctx, workloadID)
	}
	return d.Store.AppendEvent(ctx, event)
}

// sweepAttempt changes w and its newest attempt a if a limit has passed. It returns
// the attempt if that has changed too, and the reason, "" if nothing has changed. onlyPhones: w
// waits, and nothing but phones in use is in its way.
func sweepAttempt(w *store.Workload, a *store.Assignment, now time.Time, sweeping, attemptTimeout time.Duration, onlyPhones bool) (*store.Assignment, string) {
	if a != nil && a.LatestStatus.Terminal() && !waiting(w, a) {
		endWithAttempt(w, a, now)
		return nil, w.Result.Note
	}
	if a == nil || a.LatestStatus.Terminal() {
		// In the queue. (Or dispatched without an attempt, an ignored write error of
		// an old release: who has it is unknown, so nobody else gets it.)
		until := w.SubmittedAt.Add(PlaceWithin)
		why := fmt.Sprintf("no %s picked the build up within %s; it never started, submit it again", w.Host(), PlaceWithin)
		if again := w.GivenBackAt.Add(WaitAgain); !w.GivenBackAt.IsZero() {
			did := "finish"
			if w.GivenBack == 0 {
				did = "begin"
			}
			why = "a " + w.Host() + " had the build and could not " + did + " it, and since then no other one has picked it up; submit it again"
			if again.After(until) {
				until = again
			}
		}
		if sweeping < RestartGrace || now.Before(until) {
			return nil, ""
		}
		if onlyPhones {
			why = fmt.Sprintf("%d hours after it was submitted %s. That is no fault of the build: submit it again",
				int(now.Sub(w.SubmittedAt).Hours()), takenByPhones)
		}
		return nil, giveUp(w, store.StatusRejected, now, why)
	}
	if a.LatestStatus == store.StatusDispatched && a.DeliveredAt.IsZero() {
		// A pod of the previous release has picked a Mac, and that does not come.
		if sweeping < attemptTimeout || !now.After(a.Deadline) {
			return nil, ""
		}
		requeue(w, a, "not collected by the provider in time")
		return a, a.RejectionReason
	}
	begun := a.LatestStatus == store.StatusRunning
	// When it comes back all the same it hears that the build is not its own any more, and stops.
	if silent := min(sweeping, now.Sub(a.LastSeenAt)); !begun {
		// Both times are written together, so equal means that nothing was heard since.
		never := a.LastSeenAt.Equal(a.DeliveredAt) && silent >= AskAgainWithin
		why := fmt.Sprintf("the %s has not been heard of since it was given the build", w.Host())
		if !never {
			why = fmt.Sprintf("the %s has gone before it began the build", w.Host())
		}
		if (never || silent >= SilentBeforeBegin) && giveBack(w, a, begun, why, now) {
			if never {
				a.LastSeenAt = time.Time{}
			}
			return a, why
		}
	}
	if sweeping < RestartGrace {
		return nil, ""
	}
	switch {
	case now.Sub(a.LastSeenAt) >= ProviderSilentLimit:
		why := fmt.Sprintf("lost contact with the %s (nothing heard for %s)", w.Host(), ProviderSilentLimit)
		if giveBack(w, a, begun, why, now) {
			return a, why
		}
		if begun {
			why += ", for the second time"
		} else {
			why += ", and no other one could begin the build"
		}
		giveUp(w, store.StatusFailed, now, why+"; submit it again")
	case !begun && now.Sub(a.DeliveredAt) >= BeginWithin:
		giveUp(w, store.StatusTimedOut, now, fmt.Sprintf(
			"the %s did not begin the build within %s; submit it again", w.Host(), BeginWithin))
	case begun && now.Sub(cmp.Or(w.StartedAt, a.DeliveredAt)) >= w.Timeout()+ReportWithin:
		giveUp(w, store.StatusTimedOut, now, fmt.Sprintf(
			"the build ran out of time (%s), and its %s did not report the end", w.Timeout(), w.Host()))
		// It had all its time, so it is charged like one that the Mac ended.
		w.Result.ExitCode, w.Result.Abandoned, w.Result.Failure = 124, false, "time_limit"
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
