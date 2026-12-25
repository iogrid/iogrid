package dispatcher

import (
	"context"
	"slices"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// mac16 is a Mac with 16 GB whose owner wants two machines: 12288 MiB for both together, and
// free of it at the moment.
func (e *buildEnv) mac16(id string, free int) store.Mac {
	m := e.androidMac(id, 2, free)
	m.MachinesMiB = 12288
	return m
}

func (e *buildEnv) twoPlaces(demosWait DemosWait) *D {
	d := e.replica()
	d.BuildsPerMac, d.DemosWait = 2, demosWait
	return d
}

// gets polls and expects these new orders, in this order. What the Mac has not begun yet is in
// the answer again, and that is left out here.
func (e *buildEnv) gets(d *D, m store.Mac, want ...*store.Workload) []*store.Assignment {
	e.t.Helper()
	before, err := e.st.DeliverAssignments(bg, m.ProviderID)
	if err != nil {
		e.t.Fatal(err)
	}
	var got []*store.Assignment
	var builds, wanted []string
	for _, h := range e.poll(d, m) {
		if !slices.ContainsFunc(before, func(a *store.Assignment) bool { return a.ID == h.Attempt.ID }) {
			got, builds = append(got, h.Attempt), append(builds, h.Build.ID)
		}
	}
	for _, w := range want {
		wanted = append(wanted, w.ID)
	}
	if !slices.Equal(builds, wanted) {
		e.t.Fatalf("%s gets %v, want %v", m.ProviderID, builds, wanted)
	}
	return got
}

// A machine for the iPhone and one for an Android demo at the same time, never two for the iPhone.
func TestMemory_OneOfEachOn16GB(t *testing.T) {
	e := newBuildEnv(t)
	d := e.twoPlaces(DemosWaitNever)
	first, second, try := e.submit(d), e.submit(d), e.android(d, 4096, demo)
	got := e.gets(d, e.mac16("mac-1", 12288), first, try)
	e.report(d, got[0], store.StatusRunning)
	e.report(d, got[1], store.StatusRunning)

	// The second one stays in the line, and it does not say that no Mac could run it.
	e.gets(d, e.mac16("mac-1", 0))
	e.waits(d, second, 1, "it waits for a free Mac")
	e.report(d, got[1], store.StatusSucceeded)
	e.gets(d, e.mac16("mac-1", 4096))
	e.waits(d, second, 1, "it waits for a free Mac")

	// Another Mac takes it, also one that says nothing about memory.
	e.gets(d, newMac("mac-2"), second)

	// Or the same one, as soon as the first is over. A demo that runs is not in its way.
	third, again := e.submit(d), e.android(d, 4096, demo)
	next := e.gets(d, e.mac16("mac-1", 4096), again)
	e.report(d, next[0], store.StatusRunning)
	e.report(d, got[0], store.StatusSucceeded)
	e.gets(d, e.mac16("mac-1", 8192), third)
}

// An order is taken off once: by the Mac that has it, or here if that did not get the answer.
func TestMemory_AnOrderThatHasNotBegun(t *testing.T) {
	for _, c := range []struct {
		name     string
		machines int
		free     int // what the Mac says in its next poll
		demo     bool
	}{
		// While it loads the image, which can take most of an hour.
		{"the Mac has it", 12288, 4096, true},
		{"the answer was lost", 12288, 12288, true},
		{"a machine is still busy with one that is over here", 12288, 0, false},
		// Either of them: nothing says which.
		{"a program that says only what is free, and has it", 0, 4096, false},
		{"a program that says only what is free, and has it not", 0, 12288, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(DemosWaitNever)
			mac := e.mac16("mac-1", 12288)
			mac.MachinesMiB = c.machines
			got := e.gets(d, mac, e.submit(d))
			e.submit(d) // never on this Mac as long as the first one is there
			try := e.android(d, 4096, demo)
			mac.MemoryMiB = c.free
			if c.demo {
				e.gets(d, mac, try)
				return
			}
			e.gets(d, mac)
			mac.MemoryMiB = 4096
			e.report(d, got[0], store.StatusRunning)
			e.gets(d, mac, try)
		})
	}
}

// A build that waits for memory gets it when what runs now is over, and what stands before it
// in the line: as on a Mac with one place. Smaller orders behind it do not take it away.
func TestMemory_NothingBehindItTakesIt(t *testing.T) {
	e := newBuildEnv(t)
	d := e.twoPlaces(DemosWaitNever)
	running := e.gets(d, e.mac16("mac-1", 12288), e.submit(d))[0]
	e.report(d, running, store.StatusRunning)

	iphone, big := e.submit(d), e.android(d, 12288, nil)
	small, try := e.android(d, 4096, nil), e.android(d, 4096, demo)
	e.gets(d, e.mac16("mac-1", 4096))
	e.waits(d, big, 2, "it waits for a free machine")

	// Another Mac has the memory for the small ones: there nothing waits for it.
	other := e.androidMac("mac-2", 2, 8192)
	other.Platforms, other.MachinesMiB = []string{store.PlatformAndroid}, 8192
	for _, a := range e.gets(d, other, small, try) {
		e.report(d, a, store.StatusSucceeded)
	}

	last := e.android(d, 4096, nil)
	e.report(d, running, store.StatusSucceeded)
	running = e.gets(d, e.mac16("mac-1", 12288), iphone)[0]
	e.report(d, running, store.StatusRunning)
	e.gets(d, e.mac16("mac-1", 4096))
	e.report(d, running, store.StatusSucceeded)
	running = e.gets(d, e.mac16("mac-1", 12288), big)[0]
	e.report(d, running, store.StatusRunning)
	e.gets(d, e.mac16("mac-1", 0))
	e.report(d, running, store.StatusSucceeded)
	e.gets(d, e.mac16("mac-1", 12288), last)
}

// With DemosFirst a demo stands before every build in the line, so also before one that waits
// for memory. One for the iPhone starts beside it.
func TestMemory_DemosFirst(t *testing.T) {
	e := newBuildEnv(t)
	d := e.twoPlaces(DemosFirst)
	running := e.gets(d, e.mac16("mac-1", 12288), e.submit(d))[0]
	e.report(d, running, store.StatusRunning)
	big, small, try := e.android(d, 12288, nil), e.android(d, 4096, nil), e.android(d, 4096, demo)
	shown := e.gets(d, e.mac16("mac-1", 4096), try)[0]
	e.report(d, shown, store.StatusRunning)
	e.report(d, running, store.StatusSucceeded)
	// The small one could run beside the demo, but not beside the big one, which was here first.
	e.gets(d, e.mac16("mac-1", 8192))
	iphone := e.submit(d)
	e.gets(d, e.mac16("mac-1", 8192))
	e.report(d, shown, store.StatusSucceeded)
	running = e.gets(d, e.mac16("mac-1", 12288), big)[0]
	e.report(d, running, store.StatusSucceeded)
	e.gets(d, e.mac16("mac-1", 12288), small, iphone)
}

// A build that comes back waits for another Mac. Until then it is in nobody's way.
func TestMemory_OneThatWaitsForAnotherMac(t *testing.T) {
	e := newBuildEnv(t)
	d := e.twoPlaces(DemosWaitNever)
	busy := e.androidMac("mac-2", 1, 12288)
	e.report(d, e.gets(d, busy, e.submit(d))[0], store.StatusRunning)
	busy.MemoryMiB = 4096
	big := e.android(d, 12288, nil)
	e.giveBack(d, e.gets(d, e.mac16("mac-1", 12288), big)[0], true)
	e.poll(d, busy)
	small := e.android(d, 4096, nil)
	e.gets(d, e.mac16("mac-1", 12288), small)
}

// The visitor of a demo waits for a build only if there is no memory for him beside it.
func TestMemory_BuildsBeforeADemo(t *testing.T) {
	for _, c := range []struct {
		name        string
		build       func(e *buildEnv, d *D) *store.Workload
		free, wants int
	}{
		{"beside one for the iPhone", func(e *buildEnv, d *D) *store.Workload { return e.submit(d) }, 4096, 0},
		{"beside a big one for Android", func(e *buildEnv, d *D) *store.Workload { return e.android(d, 12288, nil) }, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(DemosFirst)
			e.report(d, e.gets(d, e.mac16("mac-1", 12288), c.build(e, d))[0], store.StatusRunning)
			e.gets(d, e.mac16("mac-1", c.free))
			before, next, err := d.BuildsBefore(bg, e.android(d, 4096, demo))
			if err != nil || before != c.wants || next != c.wants {
				t.Errorf("before the demo %d and before the next one %d, want %d (%v)", before, next, c.wants, err)
			}
		})
	}
}

// claimLate lets something happen between what a poll has read and its first claim.
type claimLate struct {
	store.Store
	meanwhile func()
}

func (s *claimLate) ClaimBuild(ctx context.Context, a *store.Assignment, most int) error {
	if f := s.meanwhile; f != nil {
		s.meanwhile = nil
		f()
	}
	return s.Store.ClaimBuild(ctx, a, most)
}

// The same Mac asks twice at a time, at two replicas: its memory is given away once.
func TestMemory_TwoPollsAtATime(t *testing.T) {
	e := newBuildEnv(t)
	d, other := e.twoPlaces(DemosWaitNever), e.twoPlaces(DemosWaitNever)
	first, second := e.submit(d), e.submit(d)
	d.Store = &claimLate{Store: d.Store, meanwhile: func() { e.gets(other, e.mac16("mac-1", 12288), first) }}
	e.gets(d, e.mac16("mac-1", 12288))
	e.want(second, store.StatusQueued)
}
