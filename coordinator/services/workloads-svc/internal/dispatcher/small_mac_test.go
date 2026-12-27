package dispatcher

import (
	"testing"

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
			for _, w := range []*store.Workload{iphone, onIPhone} {
				e.says(d, w, waitingForIOS[notOffered])
			}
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

func TestMemory_NoIPhoneOn15GB(t *testing.T) {
	e := newBuildEnv(t)
	d := e.twoPlaces(DemosWaitNever)
	iphone := e.submit(d)
	mac := e.androidMac("mac-1", 1, 15*1024-4096)
	mac.Platforms, mac.MachinesMiB = []string{store.PlatformAndroid}, 15*1024-4096
	e.gets(d, mac)
	e.says(d, iphone, waitingForIOS[notOffered])
}
