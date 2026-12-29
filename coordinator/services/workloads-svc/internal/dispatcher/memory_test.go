package dispatcher

import (
	"context"
	"slices"
	"testing"
	"time"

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
	before, err := e.st.DeliverAssignments(bg, m.ProviderID, store.PartAll, nil)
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
	// The small one runs beside the demo. The big one, which was here first, could not begin anyway.
	running = e.gets(d, e.mac16("mac-1", 8192), small)[0]
	e.report(d, running, store.StatusRunning)
	iphone, last := e.submit(d), e.android(d, 4096, nil)
	e.gets(d, e.mac16("mac-1", 4096))
	// Now it waits for the small one alone, and nothing more goes past it.
	e.report(d, shown, store.StatusSucceeded)
	e.gets(d, e.mac16("mac-1", 8192))
	e.report(d, running, store.StatusSucceeded)
	running = e.gets(d, e.mac16("mac-1", 12288), big)[0]
	e.report(d, running, store.StatusSucceeded)
	e.gets(d, e.mac16("mac-1", 12288), iphone, last)
}

// Nobody knows when a phone in use ends. A big build that waits for its memory lets other builds
// go past, but no further phone. Once the phone has ended nothing goes past it any more.
func TestMemory_PastWhatWaitsForAPhone(t *testing.T) {
	for _, c := range []struct {
		wait   DemosWait
		waited time.Duration // from then on no demo stands before the big one
	}{
		{DemosWaitNever, 0},
		{DemosFirst, buildsFirstAfter + time.Minute},
	} {
		t.Run(string(c.wait), func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(c.wait)
			phone := e.android(d, 4096, demo)
			e.report(d, e.gets(d, e.mac16("mac-1", 12288), phone)[0], store.StatusRunning)
			big := e.android(d, 12288, nil)
			e.elapsed += c.waited
			another, iphone := e.android(d, 4096, demo), e.submit(d)
			running := e.gets(d, e.mac16("mac-1", 8192), iphone)[0]
			e.report(d, running, store.StatusRunning)
			small := e.android(d, 4096, nil)

			e.over(phone)
			e.gets(d, e.mac16("mac-1", 0))
			e.gets(d, e.mac16("mac-1", 4096))
			e.report(d, running, store.StatusSucceeded)
			running = e.gets(d, e.mac16("mac-1", 12288), big)[0]
			e.report(d, running, store.StatusSucceeded)
			e.gets(d, e.mac16("mac-1", 12288), another, small)
		})
	}
}

// A phone counts from the answer on in which its Mac gets it.
func TestMemory_PastWhatWaitsForAPhoneThatHasNotBegun(t *testing.T) {
	for _, sameAnswer := range []bool{true, false} {
		e := newBuildEnv(t)
		d := e.twoPlaces(DemosFirst)
		e.android(d, 12288, nil)
		phone := e.android(d, 4096, demo)
		if sameAnswer {
			e.gets(d, e.mac16("mac-1", 12288), phone, e.submit(d))
			continue
		}
		e.gets(d, e.mac16("mac-1", 12288), phone)
		e.gets(d, e.mac16("mac-1", 12288), e.submit(d))
	}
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

// It goes back to the Mac that had it when on the other one only phones are in the way.
func TestMemory_OneThatWaitsForAnotherMacWithPhones(t *testing.T) {
	onIPhone := func(e *buildEnv, d *D) *store.Workload { return e.submit(d, "demo=true") }
	onAndroid := func(e *buildEnv, d *D) *store.Workload { return e.android(d, 4096, demo) }
	build := func(e *buildEnv, d *D) *store.Workload { return e.submit(d) }
	for _, c := range []struct {
		name string
		run  []func(e *buildEnv, d *D) *store.Workload // on the other Mac
		back bool
	}{
		{"its memory is with a phone", []func(e *buildEnv, d *D) *store.Workload{onIPhone}, true},
		{"its places are with phones", []func(e *buildEnv, d *D) *store.Workload{onAndroid, onAndroid}, true},
		{"it has room beside the phone", []func(e *buildEnv, d *D) *store.Workload{onAndroid}, false},
		{"a build ends there by itself", []func(e *buildEnv, d *D) *store.Workload{build, onAndroid}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(DemosWaitNever)
			other := e.mac16("mac-2", 12288)
			var orders []*store.Workload
			for _, one := range c.run {
				orders = append(orders, one(e, d))
			}
			for i, a := range e.gets(d, other, orders...) {
				e.report(d, a, store.StatusRunning)
				other.MemoryMiB -= orders[i].BuildMemoryMiB()
			}
			e.gets(d, other)
			w := e.submit(d)
			e.giveBack(d, e.gets(d, e.mac16("mac-1", 12288), w)[0], true)
			if c.back {
				e.gets(d, other)
				e.gets(d, e.mac16("mac-1", 12288), w)
				return
			}
			e.gets(d, e.mac16("mac-1", 12288))
			e.want(w, store.StatusQueued)
		})
	}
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

	// Also when the other one gives away something that this one has not read.
	e = newBuildEnv(t)
	d, other = e.twoPlaces(DemosFirst), e.twoPlaces(DemosFirst)
	build := e.submit(d)
	d.Store = &claimLate{Store: d.Store, meanwhile: func() {
		e.gets(other, e.mac16("mac-1", 12288), e.submit(other, "demo=true"))
	}}
	e.gets(d, e.mac16("mac-1", 12288))
	e.want(build, store.StatusQueued)
}

// The same, and in between what ran there is over: what this poll has read of the line holds no
// more, so it gives nothing to what stands behind the one that it did not get.
func TestMemory_TwoPollsAndAnEnd(t *testing.T) {
	e := newBuildEnv(t)
	d, other := e.twoPlaces(DemosWaitNever), e.twoPlaces(DemosWaitNever)
	try := e.android(d, 4096, demo)
	e.report(d, e.gets(d, e.mac16("mac-1", 12288), try)[0], store.StatusRunning)
	first, second := e.submit(d), e.submit(d)
	d.Store = &claimLate{Store: d.Store, meanwhile: func() {
		e.over(try)
		e.gets(other, e.mac16("mac-1", 12288), first)
	}}
	e.gets(d, e.mac16("mac-1", 8192))
	e.want(second, store.StatusQueued)
}

// over ends an order from outside, as the page of a demo does: its Mac reads that in the answer
// to its next poll, and in that poll the machine still has its memory.
func (e *buildEnv) over(w *store.Workload) {
	e.t.Helper()
	if err := e.st.CancelWorkload(bg, w.ID, "it is over"); err != nil {
		e.t.Fatal(err)
	}
}

// What waits for the memory of a machine that is being deleted gets it in the next poll. Nothing
// that came later takes it, wherever the demos stand in the line.
func TestMemory_AMachineThatIsBeingDeleted(t *testing.T) {
	for _, wait := range []DemosWait{DemosWaitNever, DemosWaitOneMac, DemosWaitAlways} {
		t.Run(string(wait), func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(wait)
			one, two := e.android(d, 4096, demo), e.android(d, 4096, demo)
			for _, a := range e.gets(d, e.mac16("mac-1", 12288), one, two) {
				e.report(d, a, store.StatusRunning)
			}
			iphone, later := e.submit(d), e.android(d, 4096, demo)
			e.over(one)
			e.gets(d, e.mac16("mac-1", 4096))
			e.report(d, e.gets(d, e.mac16("mac-1", 8192), iphone)[0], store.StatusRunning)
			e.over(two)
			e.gets(d, e.mac16("mac-1", 0))
			e.gets(d, e.mac16("mac-1", 4096), later)
		})
	}
}

// The same on a Mac with one place, where a demo is short enough to go past again and again.
func TestMemory_OnePlaceAndAMachineThatIsBeingDeleted(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.BuildsPerMac, d.DemosWait = 1, DemosWaitOneMac
	mac := e.androidMac("mac-1", 1, 12288)
	mac.MachinesMiB = 12288
	first := e.submit(d)
	e.report(d, e.gets(d, mac, first)[0], store.StatusRunning)
	second := e.submit(d)
	e.android(d, 4096, demo)
	e.over(first)
	mac.MemoryMiB = 4096
	e.gets(d, mac)
	mac.MemoryMiB = 12288
	e.gets(d, mac, second)
}

// With DemosFirst demos go before a build, and new ones come all the time. The build begins all
// the same: when it has waited for buildsFirstAfter and what runs then is over.
func TestMemory_DemosFirstNotForEver(t *testing.T) {
	type order func(e *buildEnv, d *D) *store.Workload
	iphone := func(e *buildEnv, d *D) *store.Workload { return e.submit(d) }
	onIPhone := func(e *buildEnv, d *D) *store.Workload { return e.submit(d, "demo=true") }
	onAndroid := func(e *buildEnv, d *D) *store.Workload { return e.android(d, 4096, demo) }
	big := func(e *buildEnv, d *D) *store.Workload { return e.android(d, 12288, nil) }
	for _, c := range []struct {
		name                    string
		places, machines, demos int
		build, demo             order
	}{
		{"an iPhone build, two demos for Android at a time", 2, 12288, 2, iphone, onAndroid},
		{"an iPhone build, demos for the iPhone", 2, 12288, 1, iphone, onIPhone},
		{"a big one for Android, two demos at a time", 2, 12288, 2, big, onAndroid},
		{"one place, and a program that says only what is free", 1, 0, 1, iphone, onIPhone},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			d.BuildsPerMac, d.DemosWait = c.places, DemosFirst
			mac := e.androidMac("mac-1", c.places, 12288)
			mac.MachinesMiB = c.machines
			var running []*store.Workload
			// begins polls while the Mac still deletes a machine of this size, and says whether
			// the build is in the answer.
			begins := func(deleted int) bool {
				mac.MemoryMiB = 12288 - deleted
				for _, w := range running {
					mac.MemoryMiB -= w.BuildMemoryMiB()
				}
				build := false
				for _, h := range e.poll(d, mac) {
					e.report(d, h.Attempt, store.StatusRunning)
					running = append(running, h.Build)
					build = build || !h.Build.Demo()
				}
				return build
			}
			for range c.demos {
				c.demo(e, d)
			}
			begins(0)
			c.build(e, d)
			for range 12 {
				e.elapsed += 5 * time.Minute
				over := running[0]
				running = running[1:]
				e.over(over)
				c.demo(e, d)
				if begins(over.BuildMemoryMiB()) || begins(0) {
					if e.elapsed < buildsFirstAfter || e.elapsed > buildsFirstAfter+10*time.Minute {
						t.Errorf("the build begins after %v", e.elapsed)
					}
					return
				}
			}
			t.Error("for an hour demos that came later went before the build")
		})
	}
}

const phonesHaveThem = "all places are taken by phones in use; it starts when one is ended"

// A phone runs until the one who uses it ends it. A build that waits only for that says so. What
// waits for a build, or for a Mac that has room, says what it said before.
func TestMemory_OnlyPhonesInTheWay(t *testing.T) {
	iphone := func(e *buildEnv, d *D) *store.Workload { return e.submit(d) }
	onIPhone := func(e *buildEnv, d *D) *store.Workload { return e.submit(d, "demo=true") }
	onAndroid := func(e *buildEnv, d *D) *store.Workload { return e.android(d, 4096, demo) }
	big := func(e *buildEnv, d *D) *store.Workload { return e.android(d, 12288, nil) }
	type order = func(e *buildEnv, d *D) *store.Workload
	const macFree, machineFree = "it waits for a free Mac", "it waits for a free machine"
	for _, c := range []struct {
		name   string
		places int
		run    []order
		waits  order
		why    string
	}{
		{"one place, a phone", 1, []order{onIPhone}, iphone, phonesHaveThem},
		{"one place, a build", 1, []order{iphone}, iphone, macFree},
		{"two phones on two places", 2, []order{onAndroid, onAndroid}, iphone, phonesHaveThem},
		{"a place free, its memory with a phone", 2, []order{onIPhone}, iphone, phonesHaveThem},
		{"the big one beside the smallest phone", 2, []order{onAndroid}, big, phonesHaveThem},
		{"a phone and a build: the build ends by itself", 2, []order{iphone, onAndroid}, iphone, macFree},
		{"a phone and a build, and the phone alone is too much", 2, []order{iphone, onAndroid}, big, phonesHaveThem},
		{"two builds", 2, []order{iphone, func(e *buildEnv, d *D) *store.Workload { return e.android(d, 4096, nil) }}, big, machineFree},
		{"one phone that waits for another", 2, []order{onIPhone}, onIPhone, phonesHaveThem},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			d.BuildsPerMac, d.DemosWait = c.places, DemosWaitNever
			e.trusted["mac-1"], e.trusted["mac-2"] = Trust{Trusted: true}, Trust{Trusted: true}
			mac := e.androidMac("mac-1", c.places, 12288)
			mac.MachinesMiB = 12288
			var orders []*store.Workload
			for _, one := range c.run {
				orders = append(orders, one(e, d))
			}
			for _, a := range e.gets(d, mac, orders...) {
				e.report(d, a, store.StatusRunning)
			}
			for _, w := range orders {
				mac.MemoryMiB -= w.BuildMemoryMiB()
			}
			w := c.waits(e, d)
			e.gets(d, mac)
			e.waits(d, w, 1, c.why)

			// A second Mac without a phone: it is that one that the build waits for.
			other := e.androidMac("mac-2", c.places, 12288)
			other.MachinesMiB = 12288
			e.gets(d, other, w)
		})
	}
}

// After 24 hours the line lets it go, as every order. The reason says what was in the way. The
// phone runs on: nothing here ends it.
func TestMemory_ADayBehindAPhone(t *testing.T) {
	const ofPhones = " hours after it was submitted all places are taken by phones in use. " +
		"That is no fault of the build: submit it again"
	iphone := func(e *buildEnv, d *D) *store.Workload { return e.submit(d) }
	for _, c := range []struct {
		name   string
		inUse  string // the label of what runs on the Mac
		order  func(e *buildEnv, d *D) *store.Workload
		gaveUp time.Duration // when another Mac gives it back, 0 if none does
		wants  string
	}{
		{"a phone", "demo=true", iphone, 0, "24" + ofPhones},
		{"a phone, an order for Android", "demo=true", func(e *buildEnv, d *D) *store.Workload { return e.android(d, 12288, nil) }, 0, "24" + ofPhones},
		{"a phone, and another Mac gave it back", "demo=true", iphone, 20 * time.Hour, "28" + ofPhones},
		{"a build", "demo=false", iphone, 0, "no Mac picked the build up within 24h0m0s; it never started, submit it again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(DemosWaitNever)
			// Two years, in seconds: what never ends by itself.
			first := e.submit(d, c.inUse, "timeout_secs=63072000")
			inUse := e.gets(d, e.mac16("mac-1", 12288), first)[0]
			e.report(d, inUse, store.StatusRunning)
			w := c.order(e, d)
			e.sweep(d)

			left := PlaceWithin
			if c.gaveUp > 0 {
				e.elapsed, left = c.gaveUp, WaitAgain
				e.giveBack(d, e.gets(d, e.mac16("mac-2", 12288), w)[0], true)
			}
			for _, wait := range []time.Duration{left - time.Minute, 2 * time.Minute} {
				e.want(w, store.StatusQueued)
				e.elapsed += wait
				e.gets(d, e.mac16("mac-1", 4096))
				e.seen(d, inUse)
				e.sweep(d)
			}
			if got := e.want(w, store.StatusRejected); got.Result.Note != c.wants || !got.Result.Abandoned {
				t.Errorf("result %+v, want %q", got.Result, c.wants)
			}
			e.want(first, store.StatusRunning)
		})
	}
}
