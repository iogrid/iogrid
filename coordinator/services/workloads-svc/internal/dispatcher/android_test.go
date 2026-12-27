package dispatcher

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

const androidImage = "iogrid-android:1"

// android queues an Android order; change may be nil.
func (e *buildEnv) android(d *D, mib uint32, change func(*store.AndroidBuildSpec)) *store.Workload {
	e.t.Helper()
	w := &store.Workload{
		ID: uuid.NewString(), Type: store.TypeAndroidBuild, SubmittedAt: d.now(), SubmittedByUserID: "customer",
		AndroidBuild: &store.AndroidBuildSpec{
			Upload: true, BuildCommand: "./gradlew assembleRelease", Image: androidImage, CPU: 4, MemoryMiB: mib, TimeoutSecs: 3600,
		},
	}
	w.Labels = map[string]string{"build_id": w.ID}
	if change != nil {
		change(w.AndroidBuild)
	}
	if err := e.st.CreateWorkload(bg, w); err != nil {
		e.t.Fatal(err)
	}
	return w
}

func demo(s *store.AndroidBuildSpec) { s.BuildCommand, s.Demo = "bash demo/run.sh", true }

// androidMac is a trusted Mac for both platforms with this much memory for machines.
func (e *buildEnv) androidMac(id string, builds, mib int) store.Mac {
	e.trusted[id] = Trust{Trusted: true}
	m := newMac(id)
	m.MaxBuilds, m.Platforms, m.Images = builds, []string{store.PlatformIOS, store.PlatformAndroid}, []string{androidImage}
	m.MemoryMiB, m.SaysMemory = mib, true
	return m
}

func ids(got []Handover) (out []string) {
	for _, h := range got {
		out = append(out, h.Build.ID)
	}
	return out
}

func (e *buildEnv) waits(d *D, w *store.Workload, place int, why string) {
	e.t.Helper()
	if got, reason, err := d.Waiting(bg, w); err != nil || got != place || reason != why {
		e.t.Errorf("place %d, %q (%v), want %d, %q", got, reason, err, place, why)
	}
}

// The machines of one answer must fit beside each other. One for the iPhone counts 8192.
func TestAndroid_MemoryOfOneAnswer(t *testing.T) {
	for _, c := range []struct {
		name  string
		mib   int
		order func(e *buildEnv, d *D) []*store.Workload
		gets  []int
	}{
		{"both fit", 12288 + 4096, func(e *buildEnv, d *D) []*store.Workload {
			return []*store.Workload{e.android(d, 12288, nil), e.android(d, 4096, demo)}
		}, []int{0, 1}},
		{"one MiB is missing", 12288 + 4095, func(e *buildEnv, d *D) []*store.Workload {
			return []*store.Workload{e.android(d, 12288, nil), e.android(d, 4096, nil)}
		}, []int{0}},
		{"a smaller one goes past one that does not fit", 4096, func(e *buildEnv, d *D) []*store.Workload {
			return []*store.Workload{e.android(d, 12288, nil), e.android(d, 4096, nil)}
		}, []int{1}},
		{"behind one for the iPhone", 8192 + 12288, func(e *buildEnv, d *D) []*store.Workload {
			return []*store.Workload{e.submit(d), e.android(d, 12288, nil)}
		}, []int{0, 1}},
		{"behind one for the iPhone, too little", 8192 + 12287, func(e *buildEnv, d *D) []*store.Workload {
			return []*store.Workload{e.submit(d), e.android(d, 12288, nil)}
		}, []int{0}},
		{"one for the iPhone", 8192, func(e *buildEnv, d *D) []*store.Workload {
			return []*store.Workload{e.submit(d)}
		}, []int{0}},
		{"one for the iPhone, too little", 8191, func(e *buildEnv, d *D) []*store.Workload {
			return []*store.Workload{e.submit(d), e.android(d, 4096, nil)}
		}, []int{1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			d.BuildsPerMac, d.DemosWait = 2, DemosWaitNever
			builds := c.order(e, d)
			var want []string
			for _, i := range c.gets {
				want = append(want, builds[i].ID)
			}
			got := e.poll(d, e.androidMac("mac-1", 2, c.mib))
			if !slices.Equal(ids(got), want) {
				t.Fatalf("got %v of %v, want %v", ids(got), builds, want)
			}
			// It has not begun them, and asks again with what is left: the same ones, and no other. Both
			// were given at one moment, so nothing says which comes first now.
			again := ids(e.poll(e.replica(), e.androidMac("mac-1", 2, 0)))
			slices.Sort(again)
			slices.Sort(want)
			if !slices.Equal(again, want) {
				t.Errorf("then %v, want %v", again, want)
			}
		})
	}
}

// max_builds is one number for both platforms.
func TestAndroid_RoomForBothTogether(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.BuildsPerMac = 2
	mac := e.androidMac("mac-1", 1, 64<<10)
	first, second := e.submit(d), e.android(d, 12288, nil)
	got := e.poll(d, mac)
	if len(got) != 1 || got[0].Build.ID != first.ID {
		t.Fatalf("got %v", ids(got))
	}
	e.report(d, got[0].Attempt, store.StatusRunning)
	if got := e.poll(d, mac); len(got) != 0 {
		t.Fatalf("a second one: %v", ids(got))
	}
	e.waits(d, second, 1, "it waits for a free machine")
	e.report(d, got[0].Attempt, store.StatusSucceeded)
	if got := e.poll(d, mac); len(got) != 1 || got[0].Build.ID != second.ID || got[0].NativeAllowed {
		t.Fatalf("then %+v", got)
	}
}

// What the customer reads while no machine takes his order.
func TestAndroid_WhatItWaitsFor(t *testing.T) {
	for _, c := range []struct {
		name string
		mac  func(e *buildEnv) store.Mac
		want fit
	}{
		{"a program of today", func(e *buildEnv) store.Mac { m := newMac("mac-1"); m.MaxBuilds = 1; return m }, notOffered},
		{"not trusted", func(e *buildEnv) store.Mac {
			m := e.androidMac("mac-1", 1, 12288)
			delete(e.trusted, "mac-1")
			return m
		}, notTrusted},
		{"an old program", func(e *buildEnv) store.Mac { m := e.androidMac("mac-1", 1, 12288); m.Protocol = 1; return m }, oldProgram},
		{"without machines of its own", func(e *buildEnv) store.Mac { m := e.androidMac("mac-1", 1, 12288); m.Native = true; return m }, noVM},
		{"the disk is full", func(e *buildEnv) store.Mac { m := e.androidMac("mac-1", 1, 12288); m.CannotBuild = "x"; return m }, cannotBuild},
		{"the image does not start", func(e *buildEnv) store.Mac {
			m := e.androidMac("mac-1", 1, 12288)
			m.CannotStart = []string{androidImage}
			return m
		}, cannotBuild},
		{"no image", func(e *buildEnv) store.Mac { m := e.androidMac("mac-1", 1, 12288); m.Images = nil; return m }, noRoom},
		{"too little memory", func(e *buildEnv) store.Mac { return e.androidMac("mac-1", 1, 8192) }, noMemory},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			w := e.android(d, 12288, nil)
			e.waits(d, w, 1, "no machine is connected")
			if got := e.poll(d, c.mac(e)); len(got) != 0 {
				t.Fatalf("it gets %v", ids(got))
			}
			e.waits(e.replica(), w, 1, waitingForAndroid[c.want])
		})
	}
	for f := noMac; f <= fits; f++ {
		ios, android := waitingForIOS[f], waitingForAndroid[f]
		if strings.Contains(android, "Mac") || android == "" && f != oldMacOS {
			t.Errorf("for Android %d says %q", f, android)
		}
		if ios == "" {
			t.Errorf("for the iPhone %d says nothing", f)
		}
	}
}

// An order goes only to a program that says in this very poll that it takes Android: one
// that was put back to an older version would take it for an order for the iPhone.
func TestAndroid_TakenFromAProgramThatDoesNotSayItAnyMore(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.android(d, 12288, nil)
	mac := e.androidMac("mac-1", 1, 12288)
	if got := e.poll(d, mac); len(got) != 1 {
		t.Fatalf("got %v", ids(got))
	}
	old := newMac("mac-1")
	active, got, err := d.Poll(bg, old)
	if err != nil || len(active)+len(got) != 0 {
		t.Fatalf("the old program has %v, %v, %v", active, ids(got), err)
	}
	if w := e.want(w, store.StatusQueued); w.NotBegun != 1 {
		t.Errorf("given back %d times", w.NotBegun)
	}
	if got := e.poll(d, e.androidMac("mac-2", 1, 12288)); len(got) != 1 {
		t.Errorf("another one gets %v", ids(got))
	}
}

// One that is only busy counts as one that can run the build, although it has no memory now;
// one that has too little of it for good does not.
func TestAndroid_ABusyOneCouldRunIt(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	big, other, small := e.androidMac("big", 1, 12288), e.androidMac("other", 1, 12288), e.androidMac("small", 1, 4096)
	first := e.android(d, 12288, nil)
	got := e.poll(d, big)
	if len(got) != 1 || got[0].Build.ID != first.ID {
		t.Fatalf("got %v", ids(got))
	}
	e.report(d, got[0].Attempt, store.StatusRunning)
	big.MemoryMiB = 0
	e.poll(d, big)
	e.poll(d, small)
	second := e.android(d, 12288, nil)
	e.waits(d, second, 1, "it waits for a free machine")

	// The second one comes back from other: big has not had it, so it waits for that.
	got = e.poll(d, other)
	if len(got) != 1 || got[0].Build.ID != second.ID {
		t.Fatalf("got %v", ids(got))
	}
	e.giveBack(d, got[0].Attempt, true)
	if got := e.poll(d, other); len(got) != 0 {
		t.Fatalf("other gets it again: %v", ids(got))
	}
	// Without big only small is left, which can never run it. So other gets it once more.
	e.elapsed += 2 * connectedFor
	e.poll(d, small)
	if got := e.poll(d, other); len(got) != 1 {
		t.Fatalf("other gets %v", ids(got))
	}
}

// The limits of an Android order are in its fields, and its texts say machine.
func TestAndroid_EndsByTheSweep(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	mac := e.androidMac("mac-1", 1, 12288)
	w := e.android(d, 12288, func(s *store.AndroidBuildSpec) { s.TimeoutSecs = 600 })
	got := e.poll(d, mac)
	e.report(d, got[0].Attempt, store.StatusRunning)
	e.sweep(d)
	for end := e.elapsed + 10*time.Minute + ReportWithin; e.elapsed < end; {
		e.elapsed += time.Minute
		e.seen(d, got[0].Attempt)
		e.sweep(d)
	}
	if w := e.want(w, store.StatusTimedOut); w.Result.ExitCode != 124 || strings.Contains(w.Result.Note, "Mac") {
		t.Errorf("result %+v", w.Result)
	}
	never := e.android(d, 12288, nil)
	e.elapsed += PlaceWithin + time.Hour
	e.sweep(d)
	if w := e.want(never, store.StatusRejected); !strings.HasPrefix(w.Result.Note, "no machine picked the build up") {
		t.Errorf("result %+v", w.Result)
	}
}

// While one Mac is all that there is for a platform, its demos wait behind the builds. For
// the other platform, with two Macs, they do not, once both could run one of these builds.
func TestAndroid_DemosOfEachPlatform(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	d.DemosWait = DemosWaitOneMac
	for _, id := range []string{"both", "iphone"} {
		m := e.androidMac(id, 1, 12288)
		m.CannotBuild = "not now"
		if id == "iphone" {
			m.Platforms = []string{store.PlatformIOS}
		}
		if _, _, err := d.Poll(bg, m); err != nil {
			t.Fatal(err)
		}
	}
	forAndroid := e.android(d, 4096, demo)
	forIPhone := e.submit(d, "demo=true")
	build := e.android(d, 12288, nil)
	order := func() (out []string) {
		queue, err := d.queued(bg)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range queue {
			out = append(out, w.ID)
		}
		return out
	}
	// Neither can run anything now, so both demos wait.
	if got := order(); !slices.Equal(got, []string{build.ID, forAndroid.ID, forIPhone.ID}) {
		t.Errorf("order %v", got)
	}
	both, iphone := e.androidMac("both", 1, 12288), newMac("iphone")
	for _, m := range []*store.Mac{&both, &iphone} {
		m.LastPollAt, m.Trusted = d.now(), true
		if err := e.st.SaveMac(bg, m); err != nil {
			t.Fatal(err)
		}
	}
	// The second Mac can run a demo for the iPhone, and not the build: that needs the first one.
	if got := order(); !slices.Equal(got, []string{build.ID, forAndroid.ID, forIPhone.ID}) {
		t.Errorf("order %v, want the build first", got)
	}
	e.elapsed += time.Second
	second := e.submit(d)
	if got := order(); !slices.Equal(got, []string{forIPhone.ID, build.ID, second.ID, forAndroid.ID}) {
		t.Errorf("order %v, want the iPhone, the builds, Android", got)
	}
	before, next, err := d.BuildsBefore(bg, forAndroid)
	if err != nil || before != 2 || next != 2 {
		t.Errorf("before the demo: %d, %d, %v", before, next, err)
	}
	d.DemosWait = DemosFirst
	if got := order(); !slices.Equal(got, []string{forAndroid.ID, forIPhone.ID, build.ID, second.ID}) {
		t.Errorf("order %v, want both demos before the build", got)
	}
}
