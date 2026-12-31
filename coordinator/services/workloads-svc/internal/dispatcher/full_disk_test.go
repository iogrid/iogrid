package dispatcher

import (
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// fullMac is a Mac with too little space free, as the programs up to 0.1.18 say it: they name no image then.
func fullMac(m store.Mac) store.Mac {
	m.CannotBuild, m.CannotFetch, m.Images = "too little space: 37 GB free, 40 GB needed", "", nil
	return m
}

// A build that runs takes space, and its Mac says that the disk is too full. That is no problem of the Mac, and it
// passes with the end of the build.
func TestWaiting_ForAMacThatIsFullOfABuild(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	a := e.take(d, "mac", e.submit(d))
	second := e.submit(d)
	asks := func(m store.Mac, gets int) {
		t.Helper()
		if got := e.poll(d, m); len(got) != gets {
			t.Fatalf("it gets %+v, want %d", got, gets)
		}
	}
	e.waits(d, second, 1, "it waits for a free Mac")
	asks(fullMac(newMac("mac")), 1) // the first one again: it has not begun
	e.waits(d, second, 1, "it waits for a free Mac")
	e.report(d, a, store.StatusRunning)
	asks(fullMac(newMac("mac")), 0)
	e.waits(d, second, 1, "it waits for a free Mac")

	// What it said while the build ran holds no more, and it gets the next one when it says so.
	e.elapsed += time.Hour
	asks(fullMac(newMac("mac")), 0)
	e.report(d, a, store.StatusSucceeded)
	asks(fullMac(newMac("mac")), 0)
	e.waits(d, second, 1, "it waits for a free Mac")

	// With nothing running it is the disk.
	e.elapsed += saysItAnew
	asks(fullMac(newMac("mac")), 0)
	e.waits(d, second, 1, "the Macs that could run it have a problem at the moment")
	asks(newMac("mac"), 1)
}

// What else a Mac says is a problem, also while a build runs there. So is a full disk where only a program runs,
// which may stay for good.
func TestWaiting_ForAMacWithAProblem(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	e.report(d, e.take(d, "mac", e.submit(d)), store.StatusRunning)
	second := e.submit(d)
	for _, why := range []string{"a virtual machine did not start", "this Mac has no image yet: too little space: 37 GB free, 90 GB needed"} {
		m := newMac("mac")
		m.CannotBuild = why
		e.poll(d, m)
		e.waits(d, second, 1, "the Macs that could run it have a problem at the moment")
	}

	e = newBuildEnv(t)
	d = e.programs()
	m := e.androidMac("mac", 1, 32<<10)
	e.trusted["mac"] = Trust{Trusted: true, OwnerUserID: "owner a"}
	m.Platforms = append(m.Platforms, store.PlatformProgram)
	m.Address, m.Program = "home", store.Offer{Processor: "arm64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}
	program := e.run(d, "p", 1, 1, func(w *store.Workload) { w.Program.Processor = "arm64" })
	e.stage(d, e.hands(d, m, program), store.StageReady)
	e.poll(d, fullMac(m))
	e.says(d, e.submit(d), "the Macs that could run it have a problem at the moment")
}

// The same Mac with Android, and with a phone in use.
func TestWaiting_ForAFullMacWithAndroid(t *testing.T) {
	for _, c := range []struct {
		name            string
		runs            func(*store.AndroidBuildSpec)
		iphone, android string
		before          int
	}{
		{"a build", nil, "it waits for a free Mac", "it waits for a free machine", 1},
		{"a phone", demo, waitingForIOS[phones], waitingForAndroid[phones], 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.twoPlaces(DemosFirst)
			m := e.mac16("mac", 12288)
			e.report(d, e.gets(d, m, e.android(d, 4096, c.runs))[0], store.StatusRunning)
			m.MemoryMiB = 8192
			e.gets(d, fullMac(m))
			e.says(d, e.submit(d), c.iphone)
			e.says(d, e.android(d, 4096, nil), c.android)
			// It has two places, and none beside what fills its disk.
			if before, _, err := d.BuildsBefore(bg, e.android(d, 4096, demo)); err != nil || before != c.before {
				t.Errorf("%d builds before the next phone (%v), want %d", before, err, c.before)
			}
			e.says(d, e.android(d, 16384, nil), waitingForAndroid[noMemory])
		})
	}
}
