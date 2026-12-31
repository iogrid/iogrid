package dispatcher

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// smallMac is a Mac with 8 GB. Beside its owner there is room for one Android phone, and that is
// what its program says in a poll (Settings::plan in daemon/crates/workload-ios/src/lib.rs).
func (e *buildEnv) smallMac(free int) store.Mac {
	m := e.androidMac("small", 1, free)
	m.Platforms, m.MachinesMiB = []string{store.PlatformAndroid}, 4096
	return m
}

func (e *buildEnv) says(d *D, w *store.Workload, want string) {
	e.t.Helper()
	if _, reason, err := d.Waiting(bg, w); err != nil || reason != want {
		e.t.Errorf("%q (%v), want %q", reason, err, want)
	}
}

// It gets phones and nothing else, one at a time, also when it is the only one that is free and
// builds stand before them in the line.
func TestMemory_OnlyPhonesOn8GB(t *testing.T) {
	for _, demosWait := range []DemosWait{DemosWaitNever, DemosWaitOneMac, DemosWaitAlways, DemosFirst} {
		t.Run(string(demosWait), func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(demosWait)
			iphone, build, onIPhone := e.submit(d), e.android(d, 12288, nil), e.submit(d, "demo=true")
			first, second := e.android(d, 4096, demo), e.android(d, 4096, demo)

			phone := e.gets(d, e.smallMac(4096), first)[0]
			e.report(d, phone, store.StatusRunning)
			e.gets(d, e.smallMac(0))
			e.says(d, iphone, waitingForIOS[notOffered])
			e.says(d, onIPhone, "the connected Macs take no iPhones that somebody opens")
			e.says(d, build, waitingForAndroid[noMemory])
			e.says(d, second, waitingForAndroid[phones])

			e.report(d, phone, store.StatusSucceeded)
			phone = e.gets(d, e.smallMac(4096), second)[0]
			e.report(d, phone, store.StatusRunning)

			// Whatever it could not take goes to a Mac that can.
			if got := e.poll(d, e.mac16("mac-1", 12288)); len(got) == 0 {
				t.Error("a Mac with 16 GB gets nothing of it")
			}
		})
	}
}

// What keeps builds away from a Mac below 16 GB. One for Android takes 12 GB, and at most 11 are left
// beside the owner. An iPhone takes 8: with 8 GB of memory there is no room for it, but from 12 on there
// is, and then it is only what the program says that it takes.
func TestMemory_BuildsBelow16GB(t *testing.T) {
	e := newBuildEnv(t)
	d := e.twoPlaces(DemosWaitNever)
	build, phone := e.android(d, 12288, nil), e.android(d, 4096, demo)
	mac := e.androidMac("mac-1", 1, 15*1024-4096)
	mac.Platforms, mac.MachinesMiB = []string{store.PlatformAndroid}, 15*1024-4096
	e.report(d, e.gets(d, mac, phone)[0], store.StatusRunning)
	mac.MemoryMiB -= 4096 // its next poll says what is left beside the phone
	e.gets(d, mac)
	e.says(d, build, waitingForAndroid[noMemory])

	iphone := e.submit(d)
	small := e.androidMac("mac-2", 1, 4096)
	small.MachinesMiB = 4096
	e.gets(d, small)
	e.says(d, iphone, waitingForIOS[noMemory])
}

// It is no second Mac for the builds: with DemosWaitOneMac the only one that can run them still takes
// them before a phone that was ordered earlier. Small ones that are free take that phone, and also
// while the large one has not been seen for a while, or could take nothing, nothing goes before the builds.
func TestQueue_SmallMacsAreNoSecondOneForBuilds(t *testing.T) {
	const problem, paused = "not now", "the owner has paused it"
	for _, c := range []struct {
		name  string
		large string   // cannot_build of the large Mac until it asks for the build, or "new": it was never here
		small []string // cannot_build of each small one, or "gone"
	}{
		{"one", "", []string{""}},
		{"two", "", []string{"", ""}},
		{"one that is paused", "", []string{paused}},
		{"two, and one is paused", "", []string{paused, ""}},
		{"one that is gone", "", []string{"gone"}},
		{"two, and one is gone", "", []string{"gone", ""}},
		{"one, and the large one comes back", problem, []string{""}},
		{"two, and the large one comes back", problem, []string{"", ""}},
		{"two, and the large one is new", "new", []string{"", ""}},
	} {
		for platform, order := range map[string]func(e *buildEnv, d *D) *store.Workload{
			"iPhone":  func(e *buildEnv, d *D) *store.Workload { return e.submit(d) },
			"Android": func(e *buildEnv, d *D) *store.Workload { return e.android(d, 12288, nil) },
		} {
			t.Run(c.name+", a build for "+platform, func(t *testing.T) {
				e := newBuildEnv(t)
				d := e.replica()
				d.DemosWait = DemosWaitOneMac
				large := e.androidMac("large", 1, 12288)
				large.MachinesMiB = 12288
				var small []store.Mac
				for i, is := range c.small {
					m := e.smallMac(4096)
					m.ProviderID = fmt.Sprint("small-", i)
					e.trusted[m.ProviderID] = Trust{Trusted: true}
					if is == "gone" {
						e.gets(d, m)
						continue
					}
					m.CannotBuild = is
					small = append(small, m)
				}
				if slices.Contains(c.small, "gone") {
					e.elapsed += 2 * connectedFor
				}
				for _, m := range small {
					e.gets(d, m)
				}
				if c.large != "new" {
					m := large
					m.CannotBuild = c.large
					e.gets(d, m)
				}
				phone := e.android(d, 4096, demo)
				e.elapsed += time.Second
				build := order(e, d)

				e.gets(d, large, build)
				for _, m := range small {
					if m.CannotBuild == "" {
						e.gets(d, m, phone)
						return
					}
					e.gets(d, m)
				}
				e.want(phone, store.StatusQueued)
			})
		}
	}
}

// Two that can run the builds, as ever: each order in its turn.
func TestQueue_TwoLargeMacsBesideASmallOne(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.DemosWait = DemosWaitOneMac
	large := func(id string) store.Mac {
		m := e.androidMac(id, 1, 12288)
		m.MachinesMiB = 12288
		return m
	}
	for _, m := range []store.Mac{large("a"), large("b"), e.smallMac(4096)} {
		e.gets(d, m)
	}
	phone := e.android(d, 4096, demo)
	e.elapsed += time.Second
	build := e.submit(d)
	e.gets(d, large("a"), phone)
	e.gets(d, e.smallMac(4096))
	e.gets(d, large("b"), build)
}

// A small Mac gives a phone back when macOS is short of memory at that moment. Later it takes it again, and
// does not leave it to the large one, where builds go first, one after the other.
func TestQueue_ASmallMacTakesAgainWhatItGaveBack(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.DemosWait = DemosWaitOneMac
	large := e.androidMac("large", 1, 12288)
	large.MachinesMiB = 12288
	e.report(d, e.gets(d, large, e.submit(d))[0], store.StatusRunning)
	large.MemoryMiB -= 8192
	phone := e.android(d, 4096, demo)
	e.giveBack(d, e.gets(d, e.smallMac(4096), phone)[0], true)
	e.submit(d)
	e.gets(d, large)
	e.gets(d, e.smallMac(4096), phone)
}

// What the visitor of a phone reads: a small Mac that is free takes the phone at once, whatever builds
// wait. One that has a phone already is no help, and then the builds of the large one count.
func TestBuildsBefore_WithASmallMac(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.DemosWait = DemosWaitOneMac
	large := e.androidMac("large", 1, 12288)
	large.MachinesMiB = 12288
	first := e.submit(d)
	e.report(d, e.gets(d, large, first)[0], store.StatusRunning)
	large.MemoryMiB -= 8192
	e.gets(d, large)
	e.gets(d, e.smallMac(4096))
	e.submit(d)
	phone := e.android(d, 4096, demo)
	before := func(w *store.Workload, want, wantNext int) {
		t.Helper()
		got, next, err := d.BuildsBefore(bg, w)
		if err != nil || got != want || next != wantNext {
			t.Errorf("before it %d and before the next one %d, want %d and %d (%v)", got, next, want, wantNext, err)
		}
	}
	before(phone, 0, 1) // the next one finds the small Mac taken, and waits for the large one
	e.report(d, e.gets(d, e.smallMac(4096), phone)[0], store.StatusRunning)
	e.gets(d, e.smallMac(0))
	// The phone has its place, so another small Mac that is free is there for the next visitor.
	other := e.smallMac(4096)
	other.ProviderID = "small-2"
	e.trusted[other.ProviderID] = Trust{Trusted: true}
	e.gets(d, other)
	before(e.want(phone, store.StatusRunning), 0, 0)
	other.MemoryMiB = 0
	e.gets(d, other)
	before(e.android(d, 4096, demo), 2, 2)
}

func TestMemory_NoIPhoneOn15GB(t *testing.T) {
	e := newBuildEnv(t)
	d := e.twoPlaces(DemosWaitNever)
	iphone := e.submit(d)
	mac := e.androidMac("mac-1", 1, 15*1024-4096)
	mac.Platforms, mac.MachinesMiB = []string{store.PlatformAndroid}, 15*1024-4096
	e.gets(d, mac)
	e.says(d, iphone, waitingForIOS[notOffered])
}
