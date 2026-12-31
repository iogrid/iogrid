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
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// freshStore returns an empty store and a function that opens it once more, as
// another replica does. With the integration tag it is Postgres, so that every
// test in this file also runs on that (builds_pg_integration_test.go).
var freshStore = func(*testing.T) (store.Store, func() store.Store) {
	st := store.NewInMemory()
	return st, func() store.Store { return st }
}

var bg = context.Background()

// buildEnv is one store shared by any number of workloads-svc replicas, all on
// the same clock. A restart is simply a new replica.
type buildEnv struct {
	t       *testing.T
	st      store.Store
	open    func() store.Store
	elapsed time.Duration

	mu       sync.Mutex
	trusted  map[string]Trust // what providers-svc says
	trustErr error
	oldTrust bool             // it is from before it knew the terms for owners
	jobErr   map[string]error // by build id
	sleeps   bool             // the Macs do not ask while the clock goes on
}

func newBuildEnv(t *testing.T) *buildEnv {
	st, open := freshStore(t)
	return &buildEnv{t: t, st: st, open: open, trusted: map[string]Trust{}, jobErr: map[string]error{}}
}

func (e *buildEnv) replica() *D {
	d := New(e.open(), nil)
	d.now = func() time.Time { return time.Now().UTC().Add(e.elapsed) }
	d.Trust = func(_ context.Context, id string) (Trust, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		t := e.trusted[id]
		if t.Programs == nil && !e.oldTrust {
			t.Programs = new(true)
		}
		if e.trustErr != nil {
			return Trust{}, e.trustErr
		}
		return t, nil
	}
	d.Job = func(_ context.Context, id string) (map[string]json.RawMessage, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if err := e.jobErr[id]; err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"job": json.RawMessage(`"` + id + `"`)}, nil
	}
	return d
}

// submit queues a build with these labels ("name=value").
func (e *buildEnv) submit(d *D, labels ...string) *store.Workload {
	e.t.Helper()
	return e.submitWith(d, "ghcr.io/cirruslabs/macos-sequoia-xcode:16.4", labels...)
}

func (e *buildEnv) submitWith(d *D, image string, labels ...string) *store.Workload {
	e.t.Helper()
	w := &store.Workload{
		ID: uuid.NewString(), Type: store.TypeIOSBuild, SubmittedAt: d.now(), SubmittedByUserID: "customer",
		Labels: map[string]string{},
		IOSBuild: &store.IOSBuildSpec{
			RepoURL: "https://example.com/app.git", BuildCommand: "make",
			TartImage: image,
		},
	}
	w.Labels["build_id"] = w.ID
	for _, l := range labels {
		k, v, _ := strings.Cut(l, "=")
		w.Labels[k] = v
	}
	if err := e.st.CreateWorkload(bg, w); err != nil {
		e.t.Fatal(err)
	}
	return w
}

func (e *buildEnv) sweep(d *D) {
	e.t.Helper()
	if err := d.Sweep(bg); err != nil {
		e.t.Fatal(err)
	}
}

func newMac(id string) store.Mac { return store.Mac{ProviderID: id, Protocol: 2, MaxBuilds: 1} }

func nativeMac(id string) store.Mac {
	return store.Mac{ProviderID: id, Protocol: 2, MaxBuilds: 1, Native: true}
}

// poll returns the builds that the Mac is to begin.
func (e *buildEnv) poll(d *D, m store.Mac) []Handover {
	e.t.Helper()
	if last, err := e.st.Mac(bg, m.ProviderID); err == nil && !e.sleeps {
		// It has asked every ten seconds since the last time.
		last.LastPollAt, last.Platforms = d.now(), m.Platforms
		if err := e.st.SaveMac(bg, &last); err != nil {
			e.t.Fatal(err)
		}
	}
	_, got, err := d.Poll(bg, m)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

// take polls and expects exactly this build.
func (e *buildEnv) take(d *D, mac string, w *store.Workload) *store.Assignment {
	e.t.Helper()
	got := e.poll(d, newMac(mac))
	if len(got) != 1 || got[0].Build.ID != w.ID || got[0].Attempt.ProviderID != mac {
		e.t.Fatalf("%s gets %+v, want build %s", mac, got, w.ID)
	}
	return got[0].Attempt
}

func (e *buildEnv) nothing(d *D, mac string) {
	e.t.Helper()
	if got := e.poll(d, newMac(mac)); len(got) != 0 {
		e.t.Fatalf("%s gets %+v, want nothing", mac, got)
	}
}

// giveBack is what a Mac says that did not do its part.
func (e *buildEnv) giveBack(d *D, a *store.Assignment, want bool) {
	e.t.Helper()
	if back, err := d.GiveBack(bg, a.WorkloadID, a.ID, "the VM did not start"); err != nil || back != want {
		e.t.Fatalf("given back: %v, %v; want %v", back, err, want)
	}
}

func (e *buildEnv) report(d *D, a *store.Assignment, st store.Status) {
	e.t.Helper()
	if err := d.Report(bg, a.WorkloadID, a.ID, st, "", nil); err != nil {
		e.t.Fatal(err)
	}
}

func (e *buildEnv) want(w *store.Workload, status store.Status) *store.Workload {
	e.t.Helper()
	got, err := e.st.GetWorkload(bg, w.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if got.Status != status {
		e.t.Fatalf("build is %q, want %q (result %+v)", got.Status, status, got.Result)
	}
	return got
}

func (e *buildEnv) attempts(w *store.Workload) []*store.Assignment {
	e.t.Helper()
	all, err := e.st.AssignmentsForWorkload(bg, w.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return all
}

// seen says that the provider has just been heard of.
func (e *buildEnv) seen(d *D, a *store.Assignment) {
	e.t.Helper()
	if err := e.st.UpdateAttempt(bg, a.WorkloadID, a.ID, func(_ *store.Workload, a *store.Assignment) (*store.Assignment, error) {
		a.LastSeenAt = d.now()
		return a, nil
	}); err != nil {
		e.t.Fatal(err)
	}
}

// The provider keeps building while workloads-svc is replaced, then reports.
func TestBuild_ContinuesAcrossRestart(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	a := e.take(d, "mac-1", w)
	e.report(d, a, store.StatusRunning)

	d2 := e.replica()
	e.elapsed = 10 * time.Minute
	e.sweep(d2)
	e.nothing(d2, "mac-2")
	active, got, err := d2.Poll(bg, newMac("mac-1"))
	if err != nil || len(got) != 0 || !slices.Equal(active, []string{a.ID}) {
		t.Fatalf("active %v, to begin %+v, %v", active, got, err)
	}
	if err := d2.Report(bg, w.ID, a.ID, store.StatusSucceeded, "", &store.Result{}); err != nil {
		t.Fatal(err)
	}
	if got := e.want(w, store.StatusSucceeded); got.Result.Abandoned || got.StartedAt.IsZero() {
		t.Fatalf("result %+v, started %v", got.Result, got.StartedAt)
	}
	if active, _, _ := d2.Poll(bg, newMac("mac-1")); len(active) != 0 {
		t.Fatalf("still active: %v", active)
	}
}

// Submitted while no Mac is connected: the build waits, and is refused with a
// reason if none ever comes.
func TestBuild_WaitsForProvider(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	e.sweep(d)
	e.elapsed = PlaceWithin - time.Minute
	e.sweep(d)
	a := e.take(d, "mac-1", w)
	e.want(w, store.StatusDispatched)
	e.report(d, a, store.StatusSucceeded)

	never := e.submit(d)
	e.elapsed += PlaceWithin - time.Second
	e.sweep(d)
	e.want(never, store.StatusQueued)
	e.elapsed += 2 * time.Second
	e.sweep(d)
	got := e.want(never, store.StatusRejected)
	if !got.Result.Abandoned || !strings.Contains(got.Result.Note, "no Mac") || !got.StartedAt.IsZero() {
		t.Fatalf("result %+v", got.Result)
	}
	e.nothing(d, "mac-1")
}

// One build at a time per Mac, in the order of arrival.
func TestQueue_OrderAndLimit(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	var builds []*store.Workload
	for i := range 5 {
		e.elapsed = time.Duration(i) * time.Second
		builds = append(builds, e.submit(d))
	}
	place := func(i, want int) {
		t.Helper()
		if got, why, err := d.Waiting(bg, builds[i]); err != nil || got != want || why != waitingForIOS[fits] {
			t.Fatalf("build %d has place %d, want %d (%q, %v)", i, got, want, why, err)
		}
	}
	a := e.take(d, "mac-1", builds[0])
	if again := e.take(e.replica(), "mac-1", builds[0]); again.ID != a.ID { // the answer got lost
		t.Fatal("a second attempt")
	}
	e.report(d, a, store.StatusRunning)
	e.nothing(d, "mac-1")
	place(1, 1)
	place(4, 4)
	b := e.take(d, "mac-2", builds[1])
	place(2, 1)
	e.report(d, a, store.StatusFailed)
	e.take(d, "mac-1", builds[2])
	e.report(d, b, store.StatusSucceeded)

	// Two at a time: only if the setting and the Mac both allow it.
	two := newMac("mac-1")
	two.MaxBuilds = 2
	if got := e.poll(d, two); len(got) != 1 {
		t.Fatalf("more than the setting: %+v", got)
	}
	d.BuildsPerMac = 2
	if got := e.poll(d, newMac("mac-1")); len(got) != 1 {
		t.Fatalf("more than the Mac takes: %+v", got)
	}
	if got := e.poll(d, two); len(got) != 2 || got[1].Build.ID != builds[3].ID {
		t.Fatalf("two at a time: %+v", got)
	}
	e.want(builds[4], store.StatusQueued)
}

// Who may run it, and what the customer reads while nobody can.
func TestQueue_OnlyMacsThatCan(t *testing.T) {
	trusted := []string{"needs_trusted_mac=true"}
	for _, c := range []struct {
		name   string
		labels []string
		macs   func(e *buildEnv) []store.Mac
		want   fit
	}{
		{"nobody", nil, func(*buildEnv) []store.Mac { return nil }, noMac},
		{"old program", nil, func(*buildEnv) []store.Mac { return []store.Mac{{ProviderID: "a", Protocol: 1}} }, oldProgram},
		{"old program, its owner is the customer", nil, func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "customer"}
			return []store.Mac{{ProviderID: "a"}}
		}, oldProgram},
		{"macOS too old", nil, func(e *buildEnv) []store.Mac { _ = e.st.SetMacOS(bg, "a", 14); return []store.Mac{newMac("a")} }, oldMacOS},
		{"macOS new enough", nil, func(e *buildEnv) []store.Mac { _ = e.st.SetMacOS(bg, "a", 26); return []store.Mac{newMac("a")} }, fits},
		{"not trusted", trusted, func(*buildEnv) []store.Mac { return []store.Mac{newMac("a")} }, notTrusted},
		{"its owner is the customer, not trusted", trusted, func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{OwnerUserID: "customer"}
			return []store.Mac{newMac("a")}
		}, notTrusted},
		{"nobody knows who is trusted", trusted, func(e *buildEnv) []store.Mac {
			e.trusted["a"], e.trustErr = Trust{Trusted: true}, errors.New("away")
			return []store.Mac{newMac("a")}
		}, notTrusted},
		{"trusted", trusted, func(e *buildEnv) []store.Mac { e.trusted["a"] = Trust{Trusted: true}; return []store.Mac{newMac("a")} }, fits},
		{"trusted, with a problem", trusted, func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{Trusted: true}
			m := newMac("a")
			m.CannotBuild = "the disk is full"
			return []store.Mac{newMac("b"), m, newMac("c")}
		}, cannotBuild},
		{"it makes its image, and another one has a problem", nil, func(*buildEnv) []store.Mac {
			a, b := newMac("a"), newMac("b")
			a.CannotBuild, b.CannotBuild = "preparing: the image: copying Xcode", "the disk is full"
			return []store.Mac{a, b}
		}, preparing},
		{"no room for this image", nil, func(*buildEnv) []store.Mac {
			m := newMac("a")
			m.CannotFetch, m.Images = "the disk is full", []string{"ghcr.io/cirruslabs/macos-tahoe-xcode:26.0"}
			return []store.Mac{m}
		}, noRoom},
		{"no room, but it has this image", nil, func(*buildEnv) []store.Mac {
			m := newMac("a")
			m.CannotFetch, m.Images = "the disk is full", []string{"other", "ghcr.io/cirruslabs/macos-sequoia-xcode:16.4"}
			return []store.Mac{m}
		}, fits},
		{"this image does not start", nil, func(*buildEnv) []store.Mac {
			m := newMac("a")
			m.CannotStart = []string{"other", "ghcr.io/cirruslabs/macos-sequoia-xcode:16.4"}
			return []store.Mac{m}
		}, cannotBuild},
		{"another image does not start", nil, func(*buildEnv) []store.Mac {
			m := newMac("a")
			m.CannotStart = []string{"other"}
			return []store.Mac{m}
		}, fits},
		{"no VM", nil, func(*buildEnv) []store.Mac { return []store.Mac{nativeMac("a")} }, noVM},
		{"no VM, its owner is the customer", nil, func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{OwnerUserID: "customer"}
			return []store.Mac{nativeMac("a")}
		}, fits},
		{"no VM, trusted, plain build of a stranger", nil, func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "somebody"}
			return []store.Mac{nativeMac("a")}
		}, noVM},
		{"no VM, trusted, private build of a stranger", trusted, func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "somebody"}
			return []store.Mac{nativeMac("a")}
		}, noVM},
		{"no VM, trusted, private build of its owner", trusted, func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "customer"}
			return []store.Mac{nativeMac("a")}
		}, fits},
		{"no VM, trusted, its owner signs", append([]string{"needs_vm=true"}, trusted...), func(e *buildEnv) []store.Mac {
			e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "customer"}
			return []store.Mac{nativeMac("a")}
		}, noVM},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			w, got, macs := e.submit(d, c.labels...), 0, c.macs(e)
			for _, m := range macs {
				h := e.poll(d, m)
				got += len(h)
				if len(h) == 1 && h[0].NativeAllowed != (e.trusted[m.ProviderID].OwnerUserID == "customer") {
					t.Errorf("native allowed: %v", h[0].NativeAllowed)
				}
			}
			if want := map[bool]int{true: 1}[c.want == fits]; got != want {
				t.Fatalf("handed over %d times, want %d", got, want)
			}
			if c.want != fits {
				if _, why, err := e.replica().Waiting(bg, w); err != nil || why != waitingForIOS[c.want] {
					t.Fatalf("waits for %q (%v), want %q", why, err, waitingForIOS[c.want])
				}
				// It does not hold up the ones behind it.
				if c.want == notTrusted {
					e.elapsed = time.Second
					next := e.submit(d)
					if h := e.poll(d, macs[0]); len(h) != 1 || h[0].Build.ID != next.ID {
						t.Errorf("the next build is not handed over: %+v", h)
					}
				}
			}
			e.elapsed += 2 * connectedFor
			if _, why, _ := d.Waiting(bg, w); why != waitingForIOS[noMac] {
				t.Errorf("after the last poll it waits for %q", why)
			}
		})
	}
}

const (
	tahoe   = "ghcr.io/cirruslabs/macos-tahoe-xcode@sha256:5"
	sequoia = "ghcr.io/cirruslabs/macos-sequoia-xcode@sha256:6"
	anyOf   = store.LabelAnyOf + `=[{"version":"26.5","image":"` + tahoe + `"},{"version":"26.6","image":"` + sequoia + `"}]`
)

// macWith is a Mac that has these images. It can load no other one, unless it says so.
func macWith(images ...string) store.Mac {
	m := newMac("a")
	m.Images, m.CannotFetch = images, "no space"
	return m
}

// A build whose customer names no version runs on every Mac that has one of the images for it, and the Mac is told of that image and of its
// version, for it ends a build whose two do not go together. A build that names its version waits for just that one.
func TestAnyOf_EachMacGetsAnImageThatItHas(t *testing.T) {
	loads := func(m store.Mac) store.Mac { m.CannotFetch = ""; return m }
	cannotStart := func(m store.Mac, images ...string) store.Mac { m.CannotStart = images; return m }
	for _, c := range []struct {
		name           string
		macOS          uint32
		mac            store.Mac
		image, version string // with which a build runs that names none
		waits          fit    // the same if it runs nowhere
		named          fit    // what a build with 26.5 waits for
	}{
		{"an older macOS", 15, macWith(sequoia), sequoia, "26.6", 0, oldMacOS},
		{"the newest one", 26, macWith(tahoe), tahoe, "26.5", 0, fits},
		{"both", 26, macWith(sequoia, tahoe), tahoe, "26.5", 0, fits},
		{"only the other one", 26, macWith(sequoia), sequoia, "26.6", 0, noRoom},
		{"it has one and could load the other", 26, loads(macWith(sequoia)), sequoia, "26.6", 0, fits},
		{"it could load either", 26, loads(macWith()), tahoe, "26.5", 0, fits},
		{"an older macOS that could load it", 15, loads(macWith()), sequoia, "26.6", 0, oldMacOS},
		{"one does not start", 26, cannotStart(macWith(sequoia, tahoe), tahoe), sequoia, "26.6", 0, cannotBuild},
		{"the macOS is not known", 0, macWith(sequoia), sequoia, "26.6", 0, noRoom},
		{"none starts", 26, cannotStart(macWith(sequoia, tahoe), tahoe, sequoia), "", "", cannotBuild, cannotBuild},
		{"none of them", 15, macWith("another"), "", "", noRoom, oldMacOS},
		{"an image that is too new for it", 15, macWith(tahoe), "", "", noRoom, oldMacOS},
		{"a macOS too old for all", 14, macWith(sequoia, tahoe), "", "", oldMacOS, oldMacOS},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			if err := e.st.SetMacOS(bg, "a", c.macOS); err != nil {
				t.Fatal(err)
			}
			named := e.submitWith(d, tahoe)
			e.poll(d, cannotStart(macWith(), tahoe, sequoia)) // it is there, and takes nothing yet
			if got := e.poll(d, c.mac); (len(got) == 1) != (c.named == fits) {
				t.Fatalf("a build that names 26.5: %+v", got)
			} else if len(got) == 1 {
				if got[0].Attempt.Image != tahoe || got[0].Job["xcode_version"] != nil {
					t.Errorf("a build that names 26.5 gets %q, %s", got[0].Attempt.Image, got[0].Job)
				}
				e.report(d, got[0].Attempt, store.StatusRunning)
				e.report(d, got[0].Attempt, store.StatusSucceeded)
			} else if _, why, _ := d.Waiting(bg, named); why != waitingForIOS[c.named] {
				t.Errorf("a build that names 26.5 waits: %q, want %q", why, waitingForIOS[c.named])
			}
			w := e.submitWith(d, tahoe, anyOf)
			for again := range 2 { // the answer may have been lost: then it is the same one
				got := e.poll(d, c.mac)
				if c.image == "" {
					if _, why, _ := d.Waiting(bg, w); len(got) != 0 || why != waitingForIOS[c.waits] {
						t.Errorf("%d handed over, waits: %q, want %q", len(got), why, waitingForIOS[c.waits])
					}
					return
				}
				if len(got) != 1 || got[0].Build.ID != w.ID || got[0].Attempt.Image != c.image || string(got[0].Job["xcode_version"]) != `"`+c.version+`"` {
					t.Fatalf("answer %d: %+v, want %s with %s", again, got, c.image, c.version)
				}
				c.mac = macWith(sequoia, tahoe) // meanwhile it has more
			}
		})
	}
}

// Given back by one Mac, the build runs with the image of the next one. And only the image with which a Mac could not begin has to rest there.
func TestAnyOf_AnotherMacAnotherImage(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	mac := func(id string, images ...string) store.Mac {
		m := macWith(images...)
		m.ProviderID = id
		return m
	}
	one := func(m store.Mac, image string) *store.Assignment {
		t.Helper()
		got := e.poll(d, m)
		if len(got) != 1 || got[0].Attempt.Image != image {
			t.Fatalf("%s gets %+v, want %s", m.ProviderID, got, image)
		}
		return got[0].Attempt
	}
	for range restAfter {
		e.submitWith(d, tahoe, anyOf)
		e.elapsed += time.Second
		e.giveBack(d, one(mac("both", tahoe, sequoia), tahoe), true)
		e.elapsed += time.Second
		a := one(mac("older", sequoia), sequoia)
		e.report(d, a, store.StatusRunning)
		e.report(d, a, store.StatusSucceeded)
		e.elapsed += time.Second
	}
	e.submitWith(d, tahoe, anyOf)
	a := one(mac("both", tahoe, sequoia), sequoia)
	e.report(d, a, store.StatusRunning)
	e.report(d, a, store.StatusSucceeded)
	e.submitWith(d, tahoe)
	if got := e.poll(d, mac("both", tahoe, sequoia)); len(got) != 0 {
		t.Errorf("the image that does not start there is given again: %+v", got)
	}
}

func before017(m store.Mac) store.Mac { m.OffDone = -1; return m }

// Out of a machine with an image of macOS 15 a program from before 0.1.7 could lose the end of a long answer. It gets no such order until
// its owner has updated it, and any other as before.
func TestAnyOf_NotForAProgramFromBefore017(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	for id, macOS := range map[string]uint32{"a": 15, "b": 26} {
		if err := e.st.SetMacOS(bg, id, macOS); err != nil {
			t.Fatal(err)
		}
	}
	w := e.submitWith(d, tahoe, anyOf)
	if got := e.poll(d, before017(macWith(sequoia))); len(got) != 0 {
		t.Fatalf("the old program got an order: %+v", got)
	}
	both := before017(macWith(sequoia, tahoe))
	both.ProviderID = "b"
	if got := e.poll(d, both); len(got) != 1 || got[0].Attempt.Image != tahoe {
		t.Fatalf("on macOS 26 it takes the other image: %+v", got)
	}
	if err := e.st.CancelWorkload(bg, w.ID, "customer"); err != nil {
		t.Fatal(err)
	}
	e.submitWith(d, tahoe, anyOf)
	if got := e.poll(d, macWith(sequoia)); len(got) != 1 || got[0].Attempt.Image != sequoia {
		t.Fatalf("after the update: %+v", got)
	}
}

// A Mac that says it is ready and for which nothing can come: its owner reads why, and we do, once a day.
func TestNoOrderFor(t *testing.T) {
	cannotStart := func(m store.Mac, images ...string) store.Mac { m.CannotStart = images; return m }
	for _, c := range []struct {
		name    string
		macOS   uint32
		mac     store.Mac
		orders  []string // their labels, one each
		because fit      // noMac: an order can come
	}{
		{"what it has is asked for", 15, macWith(sequoia), []string{anyOf}, noMac},
		{"everybody names the other version", 15, macWith(sequoia), []string{""}, oldMacOS},
		{"one of two kinds is for it", 15, macWith(sequoia), []string{"", anyOf}, noMac},
		{"nobody asks for what it has", 26, macWith("another"), []string{"", anyOf}, noRoom},
		{"it can load another one", 26, func() store.Mac { m := macWith("another"); m.CannotFetch = ""; return m }(), []string{""}, noMac},
		{"its only image does not start", 15, cannotStart(macWith(sequoia), sequoia), []string{anyOf}, cannotBuild},
		{"one of two does not start", 26, cannotStart(macWith(sequoia, tahoe), sequoia), []string{anyOf}, noMac},
		{"one does not start and the other is not there", 26, cannotStart(macWith(tahoe), tahoe), []string{anyOf}, cannotBuild},
		{"an Android order is not for it", 26, macWith("another"), []string{"android", ""}, noRoom},
		{"both platforms, and an image for neither", 26, func() store.Mac {
			m := macWith("another")
			m.Platforms, m.SaysMemory, m.MemoryMiB = []string{store.PlatformIOS, store.PlatformAndroid}, true, 1<<16
			return m
		}(), []string{"android", ""}, noRoom},
		{"an old program", 26, func() store.Mac { m := macWith(tahoe); m.Protocol = 1; return m }(), []string{""}, oldProgram},
		{"a program from before 0.1.7 on macOS 15", 15, before017(macWith(sequoia)), []string{anyOf}, oldProgram},
		{"a program from before 0.1.7 on macOS 26", 26, before017(macWith(sequoia, tahoe)), []string{anyOf}, noMac},
		{"it has no memory free", 26, func() store.Mac { m := macWith(tahoe); m.SaysMemory, m.MemoryMiB = true, 1; return m }(), []string{""}, noMac},
		{"it takes no builds for the iPhone", 26, func() store.Mac { m := macWith("another"); m.Platforms = []string{}; return m }(), []string{""}, noMac},
		{"it says it itself", 15, func() store.Mac { m := macWith("another"); m.CannotBuild = "no space"; return m }(), []string{anyOf}, noMac},
		{"nobody has ordered anything", 15, macWith("another"), nil, noMac},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			var log strings.Builder
			d.Log = slog.New(slog.NewTextHandler(&log, nil))
			if err := e.st.SetMacOS(bg, "a", c.macOS); err != nil {
				t.Fatal(err)
			}
			for _, label := range c.orders {
				if label == "android" {
					e.android(d, 1024, nil)
					continue
				}
				w := e.submitWith(d, tahoe, cmp.Or(label, "x=y"))
				if err := e.st.CancelWorkload(bg, w.ID, "customer"); err != nil { // what is over counts too
					t.Fatal(err)
				}
			}
			says := func(lines int) {
				t.Helper()
				e.poll(d, c.mac)
				e.sweep(d)
				if got := strings.Count(log.String(), "can get none"); got != lines {
					t.Errorf("%d lines, want %d: %s", got, lines, log.String())
				}
			}
			once := 0
			if c.because != noMac {
				once = 1
			}
			says(once)
			macs, err := d.Store.Macs(bg, d.now().Add(-time.Minute))
			if err != nil || len(macs) != 1 {
				t.Fatal(macs, err)
			}
			if why, err := d.NoOrderFor(bg, macs[0]); err != nil || why != noOrder[c.because] {
				t.Errorf("%q, %v; want %q", why, err, noOrder[c.because])
			}
			e.elapsed += saidAgain - time.Minute
			says(once)
			e.elapsed += time.Minute
			says(2 * once)
			e.elapsed += saidAgain
			e.sweep(d)
			if got := strings.Count(log.String(), "can get none"); got != 2*once {
				t.Errorf("%d lines about a Mac that has gone", got)
			}
			e.elapsed += askedWithin // orders of long ago say nothing
			says(2 * once)
		})
	}
}

// Whatever stands in the label, the image that the build names is there.
func TestAnyOf_AStrangeLabel(t *testing.T) {
	for _, label := range []string{"", "x", "[]", "{}", "null", `[1]`} {
		w := &store.Workload{Type: store.TypeIOSBuild, IOSBuild: &store.IOSBuildSpec{TartImage: tahoe}, Labels: map[string]string{store.LabelAnyOf: label}}
		if got := w.AnyOf(); len(got) != 1 || got[0] != (store.AnyOf{Image: tahoe}) {
			t.Errorf("%q: %+v", label, got)
		}
	}
}

// The mark is taken from the Mac after it got the build, before it has begun.
func TestTrust_CheckedAtEveryHandover(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d, "needs_trusted_mac=true")
	e.trusted["mac-1"] = Trust{Trusted: true}
	a := e.take(d, "mac-1", w)
	if err := d.CheckTrust(bg, w, "mac-1"); err != nil {
		t.Fatal(err)
	}

	// Not known at the moment: nothing is handed over, and nothing is lost.
	e.trustErr = errors.New("away")
	active, got, err := d.Poll(bg, newMac("mac-1"))
	if err != nil || len(got) != 0 || !slices.Equal(active, []string{a.ID}) {
		t.Fatalf("active %v, handed over %+v, %v", active, got, err)
	}
	if err := d.CheckTrust(bg, w, "mac-1"); err == nil || errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("not known: %v", err)
	}

	e.trusted["mac-1"], e.trustErr = Trust{}, nil
	if err := d.CheckTrust(bg, w, "mac-1"); !errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("no longer trusted: %v", err)
	}
	if active, got, err := d.Poll(bg, newMac("mac-1")); err != nil || len(active)+len(got) != 0 {
		t.Fatalf("no longer trusted: active %v, handed over %+v, %v", active, got, err)
	}
	e.want(w, store.StatusQueued)
	e.trusted["mac-2"] = Trust{Trusted: true}
	e.take(d, "mac-2", w)
}

// What the build-gateway adds, and what happens when it does not answer.
func TestJob_HandedOverOrNotAtAll(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		labels []string
		want   string // "" nothing, "old" only the old fields, "job"
	}{
		{"as usual", nil, nil, "job"},
		{"not from the build-gateway", nil, []string{"build_id="}, "old"},
		{"old build-gateway", ErrNoJob, nil, ""},
		{"ended there", store.ErrInvalidState, nil, ""},
		{"away", errors.New("connection refused"), nil, ""},
	} {
		e := newBuildEnv(t)
		d := e.replica()
		w := e.submit(d, c.labels...)
		e.jobErr[w.ID] = c.err
		got, is := e.poll(d, newMac("a")), ""
		if len(got) == 1 {
			is = "old"
			if got[0].Job != nil {
				is = "job"
			}
		}
		if is != c.want {
			t.Errorf("%s: got %q, want %q", c.name, is, c.want)
		}
		if c.want == "" {
			e.want(w, store.StatusQueued)
			delete(e.jobErr, w.ID)
			a := e.take(d, "a", w)
			// The Mac asks again, and now the build-gateway does not answer.
			e.jobErr[w.ID] = errors.New("connection refused")
			if active, got, err := d.Poll(bg, newMac("a")); err != nil || len(got) != 0 || !slices.Equal(active, []string{a.ID}) {
				t.Errorf("%s: active %v, handed over %+v, %v", c.name, active, got, err)
			}
			e.want(w, store.StatusDispatched)
		}
	}
	// One that has ended at the build-gateway does not hold up the others.
	e := newBuildEnv(t)
	d := e.replica()
	first := e.submit(d)
	e.jobErr[first.ID] = store.ErrInvalidState
	e.elapsed = time.Second
	e.take(d, "a", e.submit(d))
}

// A Mac that disappears gives its build back: once, if the build had begun there.
func TestBuild_GivenBackOnceWhenTheMacIsGone(t *testing.T) {
	for running, silent := range map[bool]time.Duration{false: SilentBeforeBegin, true: ProviderSilentLimit} {
		e := newBuildEnv(t)
		d := e.replica()
		w := e.submit(d)
		e.elapsed = time.Second
		later := e.submit(d)
		lost := func(mac string) *store.Assignment {
			t.Helper()
			a := e.take(d, mac, w)
			if running {
				e.report(d, a, store.StatusRunning)
			} else {
				e.elapsed += time.Second
				e.seen(d, a) // it has asked again
			}
			e.sweep(d)
			e.elapsed += silent - 2*time.Second
			e.sweep(d)
			if got := e.attempts(w); got[len(got)-1].ID != a.ID || got[len(got)-1].LatestStatus.Terminal() {
				t.Fatalf("running=%v: taken away too early", running)
			}
			e.elapsed += 2 * time.Second
			e.sweep(d)
			// It comes back after all: refused.
			if err := d.Report(bg, w.ID, a.ID, store.StatusSucceeded, "", &store.Result{}); !errors.Is(err, store.ErrInvalidState) {
				t.Fatalf("late report: err = %v, want ErrInvalidState", err)
			}
			return a
		}
		lost("mac-1")
		got := e.want(w, store.StatusQueued)
		if got.GivenBack+got.NotBegun != 1 || (got.GivenBack == 1) != running || !got.StartedAt.IsZero() {
			t.Fatalf("given back %d times, not begun %d, started %v", got.GivenBack, got.NotBegun, got.StartedAt)
		}
		if place, _, _ := d.Waiting(bg, w); place != 1 {
			t.Fatalf("it lost its place in the queue: %d", place)
		}
		lost("mac-2")
		if !running {
			e.want(w, store.StatusQueued)
			continue
		}
		got = e.want(w, store.StatusFailed)
		if !got.Result.Abandoned || got.Result.ExitCode != -1 || !strings.Contains(got.Result.Note, "second time") {
			t.Fatalf("result %+v", got.Result)
		}
		e.take(d, "mac-1", later) // that one may go on with something else
	}
}

// A Mac has gone while its question was open: the build is handed over, and nobody hears it. The next Mac gets it soon.
func TestBuild_HandedToAMacThatHasGone(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	e.sweep(d)
	e.elapsed = time.Hour
	w := e.submit(d)
	lost := e.take(d, "mac-1", w)
	e.elapsed += AskAgainWithin - time.Second
	e.sweep(d)
	if got := e.attempts(w); got[len(got)-1].LatestStatus.Terminal() {
		t.Fatal("taken away too early")
	}
	e.elapsed += time.Second
	e.sweep(e.replica()) // that one has only just begun: perhaps nobody could ask
	e.want(w, store.StatusDispatched)
	e.sweep(d)
	if got := e.want(w, store.StatusQueued); got.NotBegun != 1 || got.GivenBack != 0 {
		t.Errorf("not begun %d times, given back %d", got.NotBegun, got.GivenBack)
	}
	a := e.take(d, "mac-2", w)
	// The first one is there again, with an answer that came late. It is told to stop.
	if err := d.Report(bg, w.ID, lost.ID, store.StatusRunning, "", nil); !errors.Is(err, store.ErrInvalidState) {
		t.Errorf("late report: %v, want ErrInvalidState", err)
	}
	if active, _, err := d.Poll(bg, newMac("mac-1")); err != nil || len(active) != 0 {
		t.Errorf("mac-1 has %v, %v", active, err)
	}
	// One that asks again has it, however long it needs to begin.
	for range 60 {
		e.elapsed += 10 * time.Second
		e.seen(d, a)
	}
	e.elapsed += SilentBeforeBegin - time.Second
	e.sweep(d)
	if got := e.attempts(w); got[len(got)-1].ID != a.ID || got[len(got)-1].LatestStatus.Terminal() {
		t.Error("taken from a Mac that is there")
	}
}

// A Mac that sleeps wakes for some seconds now and then. It gets no build in such a moment, and one that stays gets the first.
func TestQueue_AMacThatHasJustWoken(t *testing.T) {
	e := newBuildEnv(t)
	e.sleeps = true
	d := e.replica()
	e.nothing(d, "mac-1")
	w := e.submit(d)
	for range 3 {
		e.elapsed += connectedFor + time.Second
		e.nothing(d, "mac-1")
		e.elapsed += 10 * time.Second
		e.nothing(d, "mac-1")
	}
	if _, why, err := d.Waiting(bg, w); err != nil || why != waitingForIOS[preparing] {
		t.Errorf("it waits for %q, %v", why, err)
	}
	for range 4 {
		e.elapsed += 10 * time.Second
		e.nothing(d, "mac-1")
	}
	e.elapsed += 10 * time.Second
	a := e.take(d, "mac-1", w)
	// What it has it keeps, also when it was away for a moment.
	e.elapsed += connectedFor + time.Second
	if got := e.poll(d, newMac("mac-1")); len(got) != 1 || got[0].Attempt.ID != a.ID {
		t.Errorf("it has %+v", got)
	}
}

// A lid that is closed again and again says nothing about the images of that Mac: it gets the next build when it is there. One that says
// itself that it cannot begin has to rest as before, also if the lid was closed in between.
func TestQueue_AMacThatWasAwayNeedsNoRest(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	e.sweep(d)
	e.elapsed = time.Hour
	away := func() {
		t.Helper()
		w := e.submit(d)
		e.take(d, "mac-1", w)
		e.elapsed += AskAgainWithin
		e.sweep(d)
		if got := e.want(w, store.StatusQueued); got.NotBegun != 1 {
			t.Fatalf("not begun %d times", got.NotBegun)
		}
		if err := e.st.CancelWorkload(bg, w.ID, "customer"); err != nil {
			t.Fatal(err)
		}
	}
	for range restAfter + 1 {
		away()
	}
	for i := range restAfter {
		w := e.submit(d)
		a := e.take(d, "mac-1", w)
		e.elapsed += time.Second
		e.giveBack(d, a, true)
		if err := e.st.CancelWorkload(bg, w.ID, "customer"); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			away()
		}
	}
	last := e.submit(d)
	e.nothing(d, "mac-1")
	e.take(d, "mac-2", last)
}

// What a customer reads when nobody takes his build again: a Mac that never began it has not tried to finish it.
func TestBuild_SaysWhetherItHadBegun(t *testing.T) {
	for _, begun := range []bool{false, true} {
		e := newBuildEnv(t)
		d := e.replica()
		w := e.submit(d)
		a := e.take(d, "mac-1", w)
		if begun {
			e.report(d, a, store.StatusRunning)
		}
		e.giveBack(d, a, true)
		e.sweep(d)
		e.elapsed += max(PlaceWithin, WaitAgain) + time.Second
		e.sweep(d)
		got := e.want(w, store.StatusRejected)
		if want := map[bool]string{false: "could not begin it", true: "could not finish it"}[begun]; !strings.Contains(got.Result.Note, want) {
			t.Errorf("begun=%v: %q, want %q", begun, got.Result.Note, want)
		}
	}
}

// Macs that take a build and are never heard of again do not pass it round for ever: after some of them the old limit holds.
func TestBuild_HandedToMacsThatGoEachTime(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	e.sweep(d)
	e.elapsed = time.Hour
	w := e.submit(d)
	for i := range maxNotBegun + 1 {
		e.take(d, fmt.Sprintf("mac-%d", i), w)
		e.elapsed += AskAgainWithin
		e.sweep(d)
	}
	e.want(w, store.StatusDispatched)
	e.elapsed += ProviderSilentLimit
	e.sweep(d)
	if got := e.want(w, store.StatusFailed); !got.Result.Abandoned {
		t.Errorf("result %+v", got.Result)
	}
}

// A Mac says that it did not do its part and that another one can.
func TestBuild_GivenBackByTheMac(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	a := e.take(d, "mac-1", w)
	e.report(d, a, store.StatusRunning)
	e.giveBack(d, a, true)
	if _, err := d.GiveBack(bg, w.ID, a.ID, "again"); !errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("repeated: %v", err)
	}
	// If there is no other one, it gets the build again.
	again := e.take(d, "mac-1", w)
	if again.ID == a.ID {
		t.Fatal("the same attempt")
	}
	e.report(d, again, store.StatusRunning)
	e.giveBack(d, again, false)
	e.report(d, again, store.StatusFailed)
}

// The virtual machines of one Mac do not start any more, and a healthy one is busy for
// a long time. No build is lost, and the broken Mac gets each of them only once.
func TestQueue_BrokenMacEndsNoBuild(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	long := e.submit(d)
	running := e.take(d, "healthy", long)
	e.report(d, running, store.StatusRunning)
	var builds []*store.Workload
	for range 6 {
		e.elapsed += time.Second
		builds = append(builds, e.submit(d))
	}
	had := map[string]int{}
	for range 80 {
		e.elapsed += 10 * time.Second
		for _, h := range e.poll(d, newMac("broken")) {
			had[h.Build.ID]++
			e.giveBack(d, h.Attempt, true)
		}
		e.nothing(d, "healthy") // it is busy
		e.sweep(d)
	}
	// After three in a row it has to rest, whatever it says about itself.
	if len(had) != restAfter {
		t.Fatalf("the broken Mac had %d builds, want %d", len(had), restAfter)
	}
	if place, why, err := d.Waiting(bg, builds[5]); err != nil || place != 6 || why != waitingForIOS[fits] {
		t.Fatalf("place %d, %q, %v", place, why, err)
	}
	e.elapsed += restFor
	e.nothing(d, "healthy")
	for _, h := range e.poll(d, newMac("broken")) {
		had[h.Build.ID]++
		e.giveBack(d, h.Attempt, true)
	}
	e.nothing(d, "broken")
	for id, n := range had {
		if n != 1 {
			t.Errorf("the broken Mac had build %s %d times", id, n)
		}
	}
	e.report(d, running, store.StatusSucceeded)
	for _, w := range builds {
		a := e.take(d, "healthy", w)
		e.report(d, a, store.StatusRunning)
		e.report(d, a, store.StatusSucceeded)
		if got := e.want(w, store.StatusSucceeded); got.GivenBack != 0 {
			t.Errorf("the return of build %s is spent", w.ID)
		}
	}
	// With nobody else around the build goes to the broken Mac again, but not for ever.
	last, times := e.submit(d), 0
	for ; times < 20; times++ {
		e.elapsed += restFor
		a := e.take(d, "broken", last)
		if back, err := d.GiveBack(bg, last.ID, a.ID, "x"); err != nil {
			t.Fatal(err)
		} else if !back {
			break
		}
	}
	if times != maxNotBegun {
		t.Errorf("it came back %d times, want %d", times, maxNotBegun)
	}
}

// Builds that can begin nowhere cost their sender nothing. A healthy Mac must go on with
// those of everybody else.
func TestQueue_BuildsThatCannotBeginStopNobodyElse(t *testing.T) {
	const usual, gone = "ghcr.io/cirruslabs/macos-sequoia-xcode:16.4", "ghcr.io/cirruslabs/macos-sequoia-xcode:gone"
	for _, c := range []struct {
		n     int
		image string
	}{
		{1, gone}, {2, gone}, {20, gone},
		{1, usual}, {2, usual}, // the image that the others need: only different builds count
	} {
		e := newBuildEnv(t)
		d := e.replica()
		for range c.n {
			e.submitWith(d, c.image)
			e.elapsed += time.Second
		}
		for next := range 3 {
			ordinary, polls := e.submit(d), 0
			for {
				if polls++; polls > restAfter*(maxNotBegun+1) {
					t.Fatalf("%+v: after %d polls ordinary build %d still waits", c, polls, next)
				}
				e.elapsed += 10 * time.Second
				got := e.poll(d, newMac("mac-1"))
				if len(got) != 1 {
					t.Fatalf("%+v: at poll %d the Mac gets %+v", c, polls, got)
				}
				if got[0].Build.ID == ordinary.ID {
					e.report(d, got[0].Attempt, store.StatusRunning)
					e.report(d, got[0].Attempt, store.StatusSucceeded)
					break
				}
				if back, err := d.GiveBack(bg, got[0].Build.ID, got[0].Attempt.ID, "no such image"); err != nil {
					t.Fatal(err)
				} else if !back {
					e.report(d, got[0].Attempt, store.StatusFailed)
				}
			}
		}
	}
}

// A build that came back waits from then on. What the customer reads says so.
func TestBuild_WaitsAnewAfterItCameBack(t *testing.T) {
	for _, running := range []bool{false, true} {
		e := newBuildEnv(t)
		d := e.replica()
		w := e.submit(d)
		e.sweep(d)
		e.elapsed = PlaceWithin - time.Minute
		a := e.take(d, "mac-1", w)
		if running {
			e.report(d, a, store.StatusRunning)
		}
		e.giveBack(d, a, true)
		for _, wait := range []time.Duration{2 * time.Minute, WaitAgain - 3*time.Minute} {
			e.elapsed += wait
			e.sweep(d)
			e.want(w, store.StatusQueued)
		}
		e.elapsed += 2 * time.Minute
		e.sweep(d)
		if got := e.want(w, store.StatusRejected); !strings.HasPrefix(got.Result.Note, "a Mac had the build") || !got.Result.Abandoned {
			t.Errorf("result %+v", got.Result)
		}
	}
}

// The Mac polls on, but forgot the build. Until it begins that costs nothing, and it may
// take long: an image is loaded for hours. After that the time of the build counts.
func TestBuild_TimesOutWhenLiveProviderNeverReports(t *testing.T) {
	for _, c := range []struct {
		labels []string
		begun  bool
		limit  time.Duration
	}{
		{nil, false, BeginWithin},
		{[]string{"timeout_secs=60"}, false, BeginWithin},
		{[]string{"timeout_secs=60"}, true, 21 * time.Minute},
		{[]string{"timeout_secs=7200"}, true, 140 * time.Minute},
		{nil, true, 140 * time.Minute}, // submitted by a build-gateway from before
	} {
		e := newBuildEnv(t)
		d := e.replica()
		w := e.submit(d, c.labels...)
		a, status := e.take(d, "mac-1", w), store.StatusDispatched
		if c.begun {
			e.elapsed, status = 2*time.Hour, store.StatusRunning // the image took so long
			e.seen(d, a)
			e.sweep(d)
			e.report(d, a, store.StatusRunning)
		}
		e.sweep(d)
		e.elapsed += c.limit - time.Minute
		e.seen(d, a)
		e.sweep(d)
		e.want(w, status)
		e.elapsed += 2 * time.Minute
		e.seen(d, a)
		e.sweep(d)
		if got := e.want(w, store.StatusTimedOut); got.Result.Abandoned == c.begun || got.StartedAt.IsZero() == c.begun {
			t.Errorf("%+v: started %v, result %+v", c, got.StartedAt, got.Result)
		} else if (got.Result.Failure == "time_limit") != c.begun {
			t.Errorf("%+v: failure %q", c, got.Result.Failure)
		}
	}
}

// A phone in the browser has no time limit (ADR 0006): build-gateway sends the number that
// stands for it, and while its Mac is heard no clock of this service ends the phone. It has
// to stay possible to end it.
func TestBuild_PhoneWithoutALimit(t *testing.T) {
	const noTimeLimit = 2 * 365 * 24 * 60 * 60 // builds.NoTimeLimit of build-gateway
	for name, order := range map[string]func(e *buildEnv, d *D) (*store.Workload, *store.Assignment){
		"iPhone": func(e *buildEnv, d *D) (*store.Workload, *store.Assignment) {
			w := e.submit(d, "demo=true", fmt.Sprintf("timeout_secs=%d", noTimeLimit))
			return w, e.take(d, "mac-1", w)
		},
		"Android": func(e *buildEnv, d *D) (*store.Workload, *store.Assignment) {
			w := e.android(d, 4096, func(s *store.AndroidBuildSpec) { s.TimeoutSecs, s.Demo = noTimeLimit, true })
			return w, e.poll(d, e.androidMac("mac-1", 1, 12288))[0].Attempt
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			w, a := order(e, d)
			e.report(d, a, store.StatusRunning)
			for e.elapsed < 90*24*time.Hour { // a build ends after 24 hours at the latest
				e.elapsed += 10 * time.Minute
				e.seen(d, a)
				e.sweep(d)
			}
			e.want(w, store.StatusRunning)
			e.report(d, a, store.StatusSucceeded)
			e.want(w, store.StatusSucceeded)
		})
	}
}

// After an outage every "last seen" is old. The providers get the time to
// report before anything is given up.
func TestBuild_NothingGivenUpRightAfterRestart(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	a := e.take(d, "mac-1", w)
	e.report(d, a, store.StatusRunning)
	e.elapsed = 2 * time.Hour // workloads-svc was away
	d = e.replica()
	e.sweep(d)
	e.elapsed += RestartGrace - time.Second
	e.sweep(d)
	e.want(w, store.StatusRunning)
	e.report(d, a, store.StatusSucceeded)
	e.sweep(d)
	e.want(w, store.StatusSucceeded)
}

// What the customer pays for begins with the "running" report. A Mac begins only when that
// has arrived: if it never sent one the build did not run, whatever its end says. A
// repeated report is fine.
func TestBuild_StartOfTheBuild(t *testing.T) {
	for _, st := range []store.Status{store.StatusSucceeded, store.StatusFailed, store.StatusTimedOut} {
		for _, reported := range []bool{true, false} {
			e := newBuildEnv(t)
			d := e.replica()
			w := e.submit(d)
			a := e.take(d, "mac-1", w)
			if reported {
				e.elapsed = 2 * time.Minute
				e.report(d, a, store.StatusRunning)
				e.elapsed = 3 * time.Minute
				e.report(d, a, store.StatusRunning) // the answer got lost
			}
			e.elapsed = 7 * time.Minute
			for range 2 {
				e.report(d, a, st)
				e.elapsed += time.Minute
			}
			got := e.want(w, st)
			if !reported {
				if !got.StartedAt.IsZero() {
					t.Errorf("%s: a start was made up: %v", st, got.StartedAt)
				}
			} else if took := got.FinishedAt.Sub(got.StartedAt).Round(time.Minute); took != 5*time.Minute {
				t.Errorf("%s: build took %s, want 5 minutes", st, took)
			}
		}
	}
}

// The customer cancels: what counts is the time until the Mac was last heard of.
func TestBuild_CancelledEndsWithTheLastSignOfLife(t *testing.T) {
	for _, begun := range []bool{true, false} {
		e := newBuildEnv(t)
		e.elapsed = -20 * time.Minute
		d := e.replica()
		w := e.submit(d)
		a := e.take(d, "mac-1", w)
		e.elapsed += 5 * time.Minute
		if begun {
			e.report(d, a, store.StatusRunning)
		}
		e.elapsed += 7 * time.Minute
		e.seen(d, a)
		if err := e.st.CancelWorkload(bg, w.ID, "customer"); err != nil {
			t.Fatal(err)
		}
		got := e.want(w, store.StatusCancelled)
		if begun {
			if took := got.FinishedAt.Sub(got.StartedAt).Round(time.Minute); took != 7*time.Minute {
				t.Errorf("it took %s, want 7 minutes", took)
			}
		} else if !got.StartedAt.IsZero() || got.FinishedAt.IsZero() {
			t.Errorf("not begun: from %v to %v", got.StartedAt, got.FinishedAt)
		}
	}
}

// Many Macs poll many replicas at the same time, each Mac several at once.
func TestQueue_ConcurrentPollsNeverDoubleDispatch(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	var builds []*store.Workload
	for range 12 {
		builds = append(builds, e.submit(d))
	}
	var (
		mu     sync.Mutex
		holder = map[string]string{}
		wg     sync.WaitGroup
	)
	for i := range 6 {
		mac := fmt.Sprintf("mac-%d", i%3) // two replicas for each Mac
		d := e.replica()
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 20 {
				_ = d.Sweep(bg)
			}
		}()
		go func() {
			defer wg.Done()
			for range 40 {
				active, got, err := d.Poll(bg, newMac(mac))
				if err != nil {
					t.Error(err)
					return
				}
				if len(active) > 1 {
					t.Errorf("%s has %d builds", mac, len(active))
				}
				for _, h := range got {
					mu.Lock()
					if other, ok := holder[h.Build.ID]; ok && other != mac {
						t.Errorf("build %s was collected by %s and %s", h.Build.ID, other, mac)
					}
					holder[h.Build.ID] = mac
					mu.Unlock()
					// The other poll of this Mac may have ended it already.
					if err := d.Report(bg, h.Build.ID, h.Attempt.ID, store.StatusSucceeded, "", nil); err != nil {
						t.Error(err)
					}
				}
			}
		}()
	}
	wg.Wait()
	for i, w := range builds {
		e.want(w, store.StatusSucceeded)
		if n := len(e.attempts(w)); n != 1 {
			t.Errorf("build %d was dispatched %d times", i, n)
		}
	}
}

func TestBuild_CancelledIsNotCollected(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w, taken := e.submit(d), (*store.Workload)(nil)
	if err := e.st.CancelWorkload(bg, w.ID, "customer"); err != nil {
		t.Fatal(err)
	}
	e.nothing(d, "mac-1")
	taken = e.submit(d)
	e.take(d, "mac-1", taken)
	if err := e.st.CancelWorkload(bg, taken.ID, "customer"); err != nil {
		t.Fatal(err)
	}
	if active, got, err := d.Poll(bg, newMac("mac-1")); err != nil || len(active)+len(got) != 0 {
		t.Fatalf("the Mac still has it: %v, %+v, %v", active, got, err)
	}
	e.elapsed = 30 * time.Hour
	e.sweep(d)
	e.want(w, store.StatusCancelled)
}

// Whatever ended the attempt of a build, and however little of that reached the
// build itself, no other Mac gets it. (Before, each of these ran a second time.)
func TestBuild_EndedAttemptIsNeverDispatchedAgain(t *testing.T) {
	for _, tc := range []struct {
		build, attempt store.Status
		collected      bool
	}{
		{store.StatusRunning, store.StatusSucceeded, true},
		{store.StatusRunning, store.StatusFailed, true},
		{store.StatusDispatched, store.StatusSucceeded, false}, // collected from a pod of an old release
		{store.StatusDispatched, store.StatusRejected, true},
		{store.StatusDispatched, store.StatusRejected, false},
		{store.StatusQueued, store.StatusTimedOut, false},
		{store.StatusQueued, store.StatusRejected, true},
	} {
		e := newBuildEnv(t)
		d := e.replica()
		w := e.submit(d)
		a := e.take(d, "mac-1", w)
		seen := a.CreatedAt.Add(4 * time.Minute).Truncate(time.Millisecond)
		if err := e.st.UpdateAttempt(bg, w.ID, a.ID, func(w *store.Workload, a *store.Assignment) (*store.Assignment, error) {
			w.Status, w.StartedAt = tc.build, a.CreatedAt
			a.LatestStatus, a.LastSeenAt = tc.attempt, seen
			if !tc.collected {
				a.DeliveredAt, a.LastSeenAt = time.Time{}, time.Time{}
			}
			return a, nil
		}); err != nil {
			t.Fatal(err)
		}
		e.elapsed = time.Minute
		e.nothing(d, "mac-1")
		e.nothing(d, "mac-2")
		e.sweep(d)
		got := e.want(w, tc.attempt)
		if n := len(e.attempts(w)); n != 1 {
			t.Errorf("%+v: %d attempts, want 1", tc, n)
		}
		e.nothing(d, "mac-2")
		// Settled for the time it was really there, or not at all.
		if got.Result == nil || got.Result.Abandoned == tc.collected || (tc.collected && !got.FinishedAt.Equal(seen)) {
			t.Errorf("%+v: finished %v, result %+v", tc, got.FinishedAt, got.Result)
		}
	}
}

// A build that is marked as dispatched but has no attempt at all: it is unknown
// who has it, so it is not placed, but it ends.
func TestBuild_DispatchedWithoutAttemptIsNotPlaced(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	if err := e.st.UpdateWorkloadStatus(bg, w.ID, store.StatusDispatched, ""); err != nil {
		t.Fatal(err)
	}
	e.sweep(d)
	e.nothing(d, "mac-1")
	e.elapsed = PlaceWithin + time.Second
	e.sweep(d)
	e.want(w, store.StatusRejected)
}

// A pod of the previous release picks a Mac itself, also while this one is being
// rolled out. The Mac gets that build, and if it does not come, another one does.
func TestBuild_PlacedByThePreviousRelease(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	placed := func(mac string) *store.Workload {
		t.Helper()
		w := e.submit(d)
		if err := e.st.UpdateAttempt(bg, w.ID, "", func(w *store.Workload, _ *store.Assignment) (*store.Assignment, error) {
			w.Status = store.StatusDispatched
			return &store.Assignment{
				ID: uuid.NewString(), WorkloadID: w.ID, ProviderID: mac, CreatedAt: d.now(),
				Deadline: d.now().Add(time.Minute), LatestStatus: store.StatusDispatched,
			}, nil
		}); err != nil {
			t.Fatal(err)
		}
		return w
	}
	here := e.take(d, "mac-1", placed("mac-1"))
	e.elapsed = time.Second
	e.seen(d, here)
	w := placed("mac-gone")
	e.sweep(d)
	e.nothing(d, "mac-2")
	e.elapsed = 2 * time.Minute
	e.seen(d, here)
	e.sweep(d)
	if got := e.want(w, store.StatusQueued); got.GivenBack != 0 {
		t.Fatal("it counts as lost, although no Mac had it")
	}
	e.take(d, "mac-2", w)
}

// One replica takes a build back, another one with a slower clock hands it out. The
// new attempt has to be the one that counts.
func TestBuild_HandedOutByReplicaWithSlowerClock(t *testing.T) {
	e := newBuildEnv(t)
	fast, slow := e.replica(), e.replica()
	fast.now = func() time.Time { return time.Now().UTC().Add(e.elapsed + 3*time.Second) }
	w := e.submit(slow)
	a := e.take(fast, "mac-1", w)
	if _, err := fast.GiveBack(bg, w.ID, a.ID, "x"); err != nil {
		t.Fatal(err)
	}
	b := e.take(slow, "mac-2", w)
	if all := e.attempts(w); len(all) != 2 || all[1].ID != b.ID {
		t.Fatalf("the newest attempt is not the live one: %+v", all)
	}
	e.sweep(slow)
	e.want(w, store.StatusDispatched)
}

// Declining is for a build that has not started.
func TestBuild_RunningCannotBeDeclined(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	a := e.take(d, "mac-1", w)
	e.report(d, a, store.StatusRunning)
	if err := d.Report(bg, w.ID, a.ID, store.StatusRejected, "busy", nil); !errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("err = %v, want ErrInvalidState", err)
	}
	e.want(w, store.StatusRunning)
}

// The provider reports the very status that the sweep has already written. That is
// no repetition of an accepted report: the build stays given up, and unpaid.
func TestBuild_GivenUpIsNotConfirmedByLateReport(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	a := e.take(d, "mac-1", w)
	e.sweep(d)
	e.elapsed = BeginWithin + time.Minute
	e.seen(d, a)
	e.sweep(d)
	e.want(w, store.StatusTimedOut)
	if err := d.Report(bg, w.ID, a.ID, store.StatusTimedOut, "", &store.Result{ExitCode: 65}); !errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("late report: err = %v, want ErrInvalidState", err)
	}
	if got := e.want(w, store.StatusTimedOut); !got.Result.Abandoned || got.Result.ExitCode != -1 {
		t.Fatalf("the late report replaced the result: %+v", got.Result)
	}
}

// An attempt taken back from mac-1 is stored as rejected. If mac-1 then declines
// it, that must not end the build, which mac-2 has by now. A Mac that has really
// declined its attempt may repeat that.
func TestBuild_TakenBackAttemptCannotBeDeclined(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.submit(d)
	first := e.take(d, "mac-1", w)
	if _, err := d.GiveBack(bg, w.ID, first.ID, "x"); err != nil {
		t.Fatal(err)
	}
	second := e.take(d, "mac-2", w)
	if err := d.Report(bg, w.ID, first.ID, store.StatusRejected, "busy", nil); !errors.Is(err, store.ErrInvalidState) {
		t.Fatalf("declining an attempt that was taken back: err = %v, want ErrInvalidState", err)
	}
	e.want(w, store.StatusDispatched)
	for i := range 2 {
		if err := d.Report(bg, w.ID, second.ID, store.StatusRejected, "busy", nil); err != nil {
			t.Fatalf("mac-2 declines, report %d: %v", i+1, err)
		}
	}
	e.want(w, store.StatusRejected)
}

// The machine of a demo (ADR 0006) goes behind the builds that wait, if there is only one
// Mac for it. The place that people read is the same order.
func TestQueue_DemosDoNotKeepBuildsWaiting(t *testing.T) {
	for _, c := range []struct {
		wait  DemosWait
		macs  int
		order string // what a Mac gets, one after the other
	}{
		{DemosWaitOneMac, 1, "build build demo demo"},
		{DemosWaitOneMac, 2, "demo build demo build"},
		{DemosWaitAlways, 2, "build build demo demo"},
		{DemosWaitNever, 1, "demo build demo build"},
		{DemosFirst, 1, "demo demo build build"},
		{DemosFirst, 2, "demo demo build build"},
	} {
		t.Run(fmt.Sprint(c.wait, " ", c.macs), func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			d.DemosWait = c.wait
			var all []*store.Workload
			for i, labels := range [][]string{{"demo=true", "needs_vm=true"}, nil, {"demo=true", "needs_vm=true"}, nil} {
				e.elapsed = time.Duration(i) * time.Second
				all = append(all, e.submit(d, labels...))
			}
			for i := range c.macs {
				m := newMac(fmt.Sprint("seen-", i))
				m.LastPollAt = d.now()
				if err := e.st.SaveMac(bg, &m); err != nil {
					t.Fatal(err)
				}
			}
			// A Mac that cannot run a demo does not count as a second one.
			native := nativeMac("native")
			native.LastPollAt = d.now()
			if err := e.st.SaveMac(bg, &native); err != nil {
				t.Fatal(err)
			}
			places := map[int]string{}
			for _, w := range all {
				place, _, err := d.Waiting(bg, w)
				if err != nil {
					t.Fatal(err)
				}
				places[place] = map[bool]string{true: "demo", false: "build"}[w.Demo()]
			}
			var got []string
			for i := range all {
				hand := e.poll(d, newMac("seen-0"))
				if len(hand) != 1 {
					t.Fatalf("got %d builds", len(hand))
				}
				kind := map[bool]string{true: "demo", false: "build"}[hand[0].Build.Demo()]
				if places[i+1] != kind {
					t.Errorf("place %d was a %s, and the Mac got a %s", i+1, places[i+1], kind)
				}
				got = append(got, kind)
				e.report(d, hand[0].Attempt, store.StatusRunning)
				e.report(d, hand[0].Attempt, store.StatusSucceeded)
			}
			if strings.Join(got, " ") != c.order {
				t.Errorf("%v, want %s", got, c.order)
			}
		})
	}
}

// What waits for another kind of Mac is not before a build that this one runs.
func TestWaiting_WhatOnlyOtherMacsRun(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	busy := e.submit(d)
	e.trusted["here"] = Trust{OwnerUserID: "customer"} // without a VM it builds only for its owner
	e.poll(d, nativeMac("here"))
	needsVM := e.submit(d, "needs_vm=true")
	forAndroid := e.android(d, 4096, nil)
	next := e.submit(d)
	last := e.submit(d)
	places := func(want ...int) {
		t.Helper()
		for i, w := range []*store.Workload{needsVM, forAndroid, next, last} {
			if place, _, err := d.Waiting(bg, w); err != nil || place != want[i] {
				t.Errorf("order %d has place %d (%v), want %d", i, place, err, want[i])
			}
		}
	}
	e.want(busy, store.StatusDispatched)
	places(1, 2, 1, 2) // nobody knows what the next Mac for the first two can run
	other := newMac("other")
	other.LastPollAt = d.now()
	if err := e.st.SaveMac(bg, &other); err != nil {
		t.Fatal(err)
	}
	places(1, 2, 2, 3) // that one would take the first one before them
}

// What the visitor of a demo reads (ADR 0006): how many builds go before him, and how many
// before the next visitor. It is the truth of the queue, for each way in which that can be.
// Whoever waits for a phone reads whether it is a line, or whether no connected Mac can run it at all.
func TestNoneCan(t *testing.T) {
	for _, c := range []struct {
		name string
		macs func() []store.Mac
		want bool
	}{
		{"no Mac is connected", func() []store.Mac { return nil }, true},
		{"a free Mac", func() []store.Mac { return []store.Mac{newMac("a")} }, false},
		{"a Mac that takes no builds", func() []store.Mac {
			m := newMac("a")
			m.Platforms = []string{"android"}
			return []store.Mac{m}
		}, true},
		{"one that cannot, and one that can", func() []store.Mac {
			m := newMac("a")
			m.CannotBuild = "its disk is full"
			return []store.Mac{m, newMac("b")}
		}, false},
		{"one with a problem", func() []store.Mac {
			m := newMac("a")
			m.CannotBuild = "its disk is full"
			return []store.Mac{m}
		}, true},
		{"one that is getting ready", func() []store.Mac {
			m := newMac("a")
			m.CannotBuild = preparingWord + "it makes its image"
			return []store.Mac{m}
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			e.trusted = map[string]Trust{"a": {Trusted: true}, "b": {Trusted: true}}
			d := e.replica()
			for _, m := range c.macs() {
				m.LastPollAt, m.Trusted = d.now(), true
				if err := e.st.SaveMac(bg, &m); err != nil {
					t.Fatal(err)
				}
			}
			w := e.submit(d, "demo=true", "needs_vm=true", "needs_trusted_mac=true")
			if none, err := d.NoneCan(bg, w); err != nil || none != c.want {
				t.Errorf("none can run it: %t (%v), want %t", none, err, c.want)
			}
		})
	}
}

func TestBuildsBefore(t *testing.T) {
	demo := []string{"demo=true", "needs_vm=true", "needs_trusted_mac=true"}
	const otherImage = "ghcr.io/cirruslabs/macos-tahoe-xcode:27.3"
	for _, c := range []struct {
		name         string
		do           func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload
		before, next int
	}{
		{"a free Mac and nobody else", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			see(newMac("a"))
			return e.submit(d, demo...)
		}, 0, 0},
		{"with one Mac also the builds that come later", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			see(newMac("a"))
			e.submit(d)
			w := e.submit(d, demo...)
			e.submit(d)
			return w
		}, 2, 2},
		{"two free Macs: one takes the build, the other one him", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			see(newMac("a"))
			see(newMac("b"))
			e.submit(d)
			w := e.submit(d, demo...)
			e.submit(d)
			return w
		}, 0, 1},
		{"two free Macs, and more builds before him", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			see(newMac("a"))
			see(newMac("b"))
			for range 3 {
				e.submit(d)
			}
			return e.submit(d, demo...)
		}, 2, 2},
		{"the one that the Mac has, and one that waits", func(e *buildEnv, d *D, _ func(store.Mac)) *store.Workload {
			e.submit(d)
			e.poll(d, newMac("a"))
			w := e.submit(d, demo...)
			e.submit(d)
			return w
		}, 2, 2},
		{"a build on the Mac, which has room for one more", func(e *buildEnv, d *D, _ func(store.Mac)) *store.Workload {
			m := newMac("a")
			m.MaxBuilds, d.BuildsPerMac = 2, 2
			e.submit(d)
			e.poll(d, m)
			return e.submit(d, demo...)
		}, 0, 0},
		{"a build on one Mac, and another one is free", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			e.submit(d)
			e.poll(d, newMac("a"))
			see(newMac("b"))
			return e.submit(d, demo...)
		}, 0, 0},
		{"two Macs at work: the first one that ends is enough", func(e *buildEnv, d *D, _ func(store.Mac)) *store.Workload {
			for _, mac := range []string{"a", "b"} {
				e.submit(d)
				e.poll(d, newMac(mac))
			}
			e.submit(d)
			w := e.submit(d, demo...)
			e.submit(d)
			return w
		}, 2, 3},
		{"a free Mac that no demo gets does not help", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			e.submit(d)
			e.poll(d, newMac("a"))
			see(newMac("not trusted"))
			return e.submit(d, demo...)
		}, 1, 1},
		{"a build that another Mac gave back", func(e *buildEnv, d *D, _ func(store.Mac)) *store.Workload {
			b := e.submit(d)
			e.giveBack(d, e.take(d, "not trusted", b), true)
			e.take(d, "a", b)
			return e.submit(d, demo...)
		}, 1, 1},
		{"a build that the Mac cannot run is not in the way", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			m := newMac("a")
			m.CannotStart = []string{otherImage}
			see(m)
			e.submitWith(d, otherImage)
			return e.submit(d, demo...)
		}, 0, 0},
		{"no Mac is there, so each build may be before him", func(e *buildEnv, d *D, _ func(store.Mac)) *store.Workload {
			e.submitWith(d, otherImage)
			e.submit(d)
			return e.submit(d, demo...)
		}, 2, 2},
		{"another demo is no build", func(e *buildEnv, d *D, see func(store.Mac)) *store.Workload {
			e.submit(d, demo...)
			e.poll(d, newMac("a"))
			e.submit(d, demo...)
			return e.submit(d, demo...)
		}, 0, 0},
		{"while his demo runs, for the next visitor", func(e *buildEnv, d *D, _ func(store.Mac)) *store.Workload {
			w := e.submit(d, demo...)
			e.poll(d, newMac("a"))
			e.submit(d)
			return w
		}, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			e.trusted = map[string]Trust{"a": {Trusted: true}, "b": {Trusted: true}}
			d := e.replica()
			w := c.do(e, d, func(m store.Mac) {
				m.LastPollAt, m.Trusted = d.now(), e.trusted[m.ProviderID].Trusted
				if err := e.st.SaveMac(bg, &m); err != nil {
					t.Fatal(err)
				}
			})
			before, next, err := d.BuildsBefore(bg, w)
			if err != nil || before != c.before || next != c.next {
				t.Errorf("before him %d and before the next one %d, want %d and %d (%v)", before, next, c.before, c.next, err)
			}
		})
	}
}
