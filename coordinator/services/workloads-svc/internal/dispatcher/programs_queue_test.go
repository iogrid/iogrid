package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

const programImage = "docker.io/library/busybox@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// programs is a replica that can hand over programs.
func (e *buildEnv) programs() *D {
	d := e.replica()
	d.ProgramJob = func(_ context.Context, run string) (map[string]json.RawMessage, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return map[string]json.RawMessage{}, e.jobErr[run]
	}
	return d
}

// computer is one of this owner, in a home of its own, that can give this much.
func (e *buildEnv) computer(id, owner string) store.Mac {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.trusted[id] = Trust{OwnerUserID: owner, Country: "DE"}
	return store.Mac{ProviderID: id, Protocol: 2, Platforms: []string{store.PlatformProgram}, Address: "home of " + id,
		Program: store.Offer{Processor: "amd64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}}
}

// run orders a copy of a program that stays.
func (e *buildEnv) run(d *D, program string, copy, copies uint32, change func(*store.Workload)) *store.Workload {
	e.t.Helper()
	w := &store.Workload{
		ID: uuid.NewString(), Type: store.TypeProgram, SubmittedAt: d.now(), SubmittedByUserID: "customer", Priority: "normal",
		Program: &store.ProgramSpec{ProgramID: program, Copy: copy, Copies: copies, Image: programImage, Processor: "amd64", CPUs: 1, MemoryMiB: 1024},
	}
	w.Labels = map[string]string{"build_id": strings.ReplaceAll(w.ID, "-", "")}
	if change != nil {
		change(w)
	}
	if err := e.st.CreateWorkload(bg, w); err != nil {
		e.t.Fatal(err)
	}
	return w
}

func (e *buildEnv) hands(d *D, m store.Mac, want ...*store.Workload) *store.Assignment {
	e.t.Helper()
	got := e.poll(d, m)
	var w []string
	for _, one := range want {
		w = append(w, one.ID)
	}
	if !slices.Equal(ids(got), w) {
		e.t.Fatalf("%s gets %v, want %v", m.ProviderID, ids(got), w)
	}
	if len(got) == 0 {
		return nil
	}
	return got[0].Attempt
}

func (e *buildEnv) tells(d *D, a *store.Assignment, r ProgramReport) {
	e.t.Helper()
	if err := d.ReportProgram(bg, a.WorkloadID, a.ID, r); err != nil {
		e.t.Fatal(err)
	}
}

func (e *buildEnv) stage(d *D, a *store.Assignment, stage string) {
	e.t.Helper()
	e.tells(d, a, ProgramReport{Status: store.StatusRunning, Stage: stage})
}

func (e *buildEnv) now(w *store.Workload) *store.Workload {
	e.t.Helper()
	got, err := e.st.GetWorkload(bg, w.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func TestPrograms_OnlyAComputerThatCanGiveAllOfIt(t *testing.T) {
	order := func(change func(p *store.ProgramSpec)) func(*store.Workload) {
		return func(w *store.Workload) { change(w.Program) }
	}
	for _, c := range []struct {
		name     string
		order    func(*store.Workload)
		computer func(m *store.Mac, t *Trust)
		want     fit
	}{
		{"all is right", nil, nil, fits},
		{"it takes only builds", nil, func(m *store.Mac, _ *Trust) { m.Platforms = []string{store.PlatformIOS} }, notOffered},
		{"it says nothing of what it can give", nil, func(m *store.Mac, _ *Trust) { m.Program = store.Offer{} }, notOffered},
		{"nobody knows whose it is", nil, func(_ *store.Mac, t *Trust) { t.OwnerUserID = "" }, notOffered},
		{"its owner has paused it", nil, func(_ *store.Mac, t *Trust) { t.Paused = true }, notOffered},
		{"an administrator has stopped it", nil, func(_ *store.Mac, t *Trust) { t.Held = true }, notOffered},
		{"it needs a new version first", nil, func(_ *store.Mac, t *Trust) { t.MustHave = "0.2.0" }, notOffered},
		{"it does not understand protocol 2", nil, func(m *store.Mac, _ *Trust) { m.Protocol = 1 }, oldProgram},
		{"it is from before the protections for a customer's program", nil, func(m *store.Mac, _ *Trust) { m.Program.Guard = 0 }, oldProgram},
		{"another processor", order(func(p *store.ProgramSpec) { p.Processor = "arm64" }), nil, wrongProcessor},
		{"its image is for both", order(func(p *store.ProgramSpec) { p.Processor = "" }), nil, fits},
		{"its image is for both, and the computer does not say its own", order(func(p *store.ProgramSpec) { p.Processor = "" }),
			func(m *store.Mac, _ *Trust) { m.Program.Processor = "" }, notOffered},
		{"too few processors", order(func(p *store.ProgramSpec) { p.CPUs = 5 }), nil, noMemory},
		{"as many as it has", order(func(p *store.ProgramSpec) { p.CPUs, p.MemoryMiB = 4, 8192 }), nil, fits},
		{"too little memory", order(func(p *store.ProgramSpec) { p.MemoryMiB = 8193 }), nil, noMemory},
		{"no card", order(func(p *store.ProgramSpec) { p.CardMemoryMiB = 4096 }), nil, noCard},
		{"a card that is large enough", order(func(p *store.ProgramSpec) { p.CardMemoryMiB = 4096 }),
			func(m *store.Mac, _ *Trust) { m.Program.CardMemoryMiB = 4096 }, fits},
		{"no space for three times the image", order(func(p *store.ProgramSpec) { p.ImageMiB = 16000 }), nil, noRoom},
		{"space for it", order(func(p *store.ProgramSpec) { p.ImageMiB = 15000 }), nil, fits},
		{"it wants the internet, and the owner has not said yes", order(func(p *store.ProgramSpec) { p.Internet = true }), nil, noInternet},
		{"he has", order(func(p *store.ProgramSpec) { p.Internet = true }), func(m *store.Mac, _ *Trust) { m.Program.Internet = true }, fits},
		{"it never ends, and there only what ends has a place", order(func(p *store.ProgramSpec) { p.EndsAfterSecs = 0 }),
			func(m *store.Mac, _ *Trust) { m.Program.OnlyEnds = true }, onlyEnds},
		{"it ends within an hour", order(func(p *store.ProgramSpec) { p.EndsAfterSecs = 3600 }),
			func(m *store.Mac, _ *Trust) { m.Program.OnlyEnds = true }, fits},
		{"it ends later than that", order(func(p *store.ProgramSpec) { p.EndsAfterSecs = 3601 }),
			func(m *store.Mac, _ *Trust) { m.Program.OnlyEnds = true }, onlyEnds},
		{"it ends later, and there anything has a place", order(func(p *store.ProgramSpec) { p.EndsAfterSecs = 21600 }), nil, fits},
		{"only a checked one", order(func(p *store.ProgramSpec) { p.Checked = true }), nil, notTrusted},
		{"it is checked", order(func(p *store.ProgramSpec) { p.Checked = true }), func(_ *store.Mac, t *Trust) { t.Trusted = true }, fits},
		{"another country", order(func(p *store.ProgramSpec) { p.Country = "FR" }), nil, wrongCountry},
		{"the right one", order(func(p *store.ProgramSpec) { p.Country = "DE" }), nil, fits},
		{"only the computer says where it is", order(func(p *store.ProgramSpec) { p.Country = "FR" }), func(m *store.Mac, _ *Trust) { m.Country = "FR" }, wrongCountry},
		{"two copies, and its address is not known", order(func(p *store.ProgramSpec) { p.Copies = 2 }), func(m *store.Mac, _ *Trust) { m.Address = "" }, sameHome},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.programs()
			w := e.run(d, "p", 1, 1, c.order)
			e.waits(d, w, 1, "no computer is connected")
			m := e.computer("a", "owner a")
			if c.computer != nil {
				trust := e.trusted["a"]
				c.computer(&m, &trust)
				e.trusted["a"] = trust
			}
			if c.want == fits {
				e.hands(d, m, w)
				return
			}
			e.hands(d, m)
			e.waits(e.programs(), w, 1, waitingForProgram[c.want])
		})
	}
}

// Nobody knows whom a computer belongs to while providers-svc is away.
func TestPrograms_NoneWhileNobodySaysWhoseComputerItIs(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	w := e.run(d, "p", 1, 1, nil)
	m := e.computer("a", "owner a")
	e.trustErr = errors.New("away")
	e.hands(d, m)
	e.trustErr = nil
	e.hands(d, m, w)
}

func TestPrograms_CopiesLiveInDifferentHomes(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	first, second := e.run(d, "p", 1, 2, nil), e.run(d, "p", 2, 2, nil)
	e.elapsed = betterFirst
	a := e.hands(d, e.computer("a", "owner a"), first)
	e.stage(d, a, store.StageReady)

	e.hands(d, e.computer("a", "owner a")) // it has the other copy
	e.hands(d, e.computer("a2", "owner a"))
	neighbour := e.computer("b", "owner b")
	neighbour.Address = "home of a"
	e.hands(d, neighbour)
	e.waits(d, second, 1, waitingForProgram[sameHome])
	b := e.hands(d, e.computer("b", "owner b"), second)
	e.stage(d, b, store.StageReady)

	// Another program may go to the same home.
	other := e.run(d, "q", 1, 1, nil)
	e.elapsed += betterFirst
	e.hands(d, e.computer("a", "owner a"), other)

	// The first computer goes away. Its copy gets a new run, which finds a third home, or the first one again.
	e.sweep(d)
	e.elapsed += ProgramSilentLimit
	e.hands(d, e.computer("b", "owner b"))
	e.stage(d, b, store.StageReady)
	e.sweep(d)
	if w := e.now(first); w.Status != store.StatusFailed || w.Result.Failure != failureGone {
		t.Fatalf("the run of a computer that went away: %s, %+v", w.Status, w.Result)
	}
	again := e.run(d, "p", 1, 2, nil)
	e.elapsed += betterFirst
	e.hands(d, e.computer("b2", "owner b"))
	e.hands(d, e.computer("a", "owner a"), again)
}

// providers-svc does not answer for one poll of the computer that has the first copy. Its owner stays known, so the
// other copy does not go to another computer of the same owner.
func TestPrograms_CopiesStayApartWhileNobodySaysWhoseComputersTheyAre(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	first, second := e.run(d, "p", 1, 2, nil), e.run(d, "p", 2, 2, nil)
	e.elapsed = betterFirst
	e.stage(d, e.hands(d, e.computer("a", "owner a"), first), store.StageReady)
	e.hands(d, e.computer("a2", "owner a"))

	known := func(id string) store.Mac {
		t.Helper()
		m, err := e.st.Mac(bg, id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	a := e.computer("a", "owner a")
	e.trusted["a"] = Trust{OwnerUserID: "owner a", Country: "DE", Trusted: true}
	e.hands(d, a)
	trust := e.trusted["a"]
	e.trusted["a"], e.trustErr = Trust{}, errors.New("away")
	e.hands(d, a)
	e.trusted["a"], e.trustErr = trust, nil
	if m := known("a"); m.OwnerUserID != "owner a" || m.Country != "DE" || !m.Trusted {
		t.Errorf("after a poll without an answer about it: %+v", m)
	}
	e.hands(d, e.computer("a2", "owner a"))

	// Nor does it go anywhere as long as the owner or the home of the first copy is not known at all.
	b := e.computer("b", "owner b")
	for name, unknown := range map[string]store.Mac{"owner": {Address: "home of a"}, "home": {OwnerUserID: "owner a"}} {
		unknown.ProviderID, unknown.Platforms, unknown.LastPollAt = "a", []string{store.PlatformProgram}, d.now()
		if err := e.st.SaveMac(bg, &unknown); err != nil {
			t.Fatal(err)
		}
		e.hands(d, b)
		claim := &store.Assignment{ID: uuid.NewString(), WorkloadID: second.ID, ProviderID: "b", LatestStatus: store.StatusDispatched, CreatedAt: d.now()}
		if err := e.st.ClaimProgram(bg, claim); !errors.Is(err, store.ErrInvalidState) {
			t.Errorf("its %s is not known, and the store gives the other copy away: %v", name, err)
		}
	}
	e.hands(d, a)
	e.hands(d, b, second)
}

// Two people live in one home, and one of their computers comes over IPv4, the other over IPv6. Nobody can see from
// these addresses whether it is one home, so the second copy waits for one of which it can be seen.
func TestPrograms_AHomeHasTwoKindsOfAddresses(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	at := func(id, address string) store.Mac {
		m := e.computer(id, "owner "+id)
		m.Address = address
		return m
	}
	first, second := e.run(d, "p", 1, 2, nil), e.run(d, "p", 2, 2, nil)
	e.elapsed = betterFirst
	a := e.hands(d, at("a", "2001:db8:1:2::/64"), first)
	e.stage(d, a, store.StageReady)
	for id, address := range map[string]string{"b": "192.0.2.7", "c": "2001:db8:1:3::/64"} {
		m := at(id, address)
		e.hands(d, m)
		claim := &store.Assignment{ID: uuid.NewString(), WorkloadID: second.ID, ProviderID: id, LatestStatus: store.StatusDispatched, CreatedAt: d.now()}
		if err := e.st.ClaimProgram(bg, claim); !errors.Is(err, store.ErrInvalidState) {
			t.Errorf("the store gives the other copy to %s: %v", address, err)
		}
	}
	e.waits(d, second, 1, waitingForProgram[sameHome])
	e.hands(d, at("d", "2001:db8:2::/64"), second)
}

// Both copies wait, and both computers of one owner ask two replicas at the same moment.
func TestPrograms_TwoReplicasKeepTheCopiesApart(t *testing.T) {
	e := newBuildEnv(t)
	for i := range 20 {
		d := e.programs()
		p := "p" + strconv.Itoa(i)
		for c := range uint32(2) {
			e.run(d, p, c+1, 2, func(w *store.Workload) { w.SubmittedAt = w.SubmittedAt.Add(-time.Hour) })
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		got := 0
		for _, id := range []string{"x", "y"} {
			m, d := e.computer(id+p, "owner "+p), e.programs()
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, h, err := d.Poll(bg, m)
				mu.Lock()
				defer mu.Unlock()
				if got += len(h); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if got != 1 {
			t.Fatalf("round %d: one owner has %d copies", i, got)
		}
		// The other one finds a home, so that it is not in the way of the next round.
		if h := e.poll(d, e.computer("z"+p, "other "+p)); len(h) != 1 {
			t.Fatalf("round %d: the second copy finds no home", i)
		}
	}
}

// One computer asks two replicas at the same moment: it gets one program, not two.
func TestPrograms_OneForEachAnswer(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	for _, p := range []string{"p", "q", "r"} {
		e.run(d, p, 1, 1, nil)
	}
	m := e.computer("a", "owner a")
	var wg sync.WaitGroup
	for range 4 {
		d := e.programs()
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := d.Poll(bg, m); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	live, err := e.st.DeliverAssignments(bg, "a", store.PartAll, nil)
	if err != nil || len(live) != 1 {
		t.Fatalf("it has %d (%v), want 1", len(live), err)
	}
	e.stage(d, live[0], store.StageFetching)
	if got := e.poll(d, m); len(got) != 1 {
		t.Fatalf("once it has begun it gets %d more, want 1", len(got))
	}
}

func TestPrograms_TheBestForTheOwnerFirst(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	pays := func(n string, by, priority string) func(*store.Workload) {
		return func(w *store.Workload) {
			w.Labels[LabelIncome], w.SubmittedByUserID, w.Priority = n, by, priority
		}
	}
	little := e.run(d, "1", 1, 1, pays("2000000", "customer", "normal"))
	much := e.run(d, "2", 1, 1, pays("30000000", "customer", "normal"))
	his := e.run(d, "3", 1, 1, pays("0", "owner a", "normal"))
	ours := e.run(d, "4", 1, 1, pays("0", "us", "high"))
	for _, w := range []*store.Workload{ours, his, much, little} {
		e.stage(d, e.hands(d, e.computer("a", "owner a"), w), store.StageFetching)
	}
}

func TestPrograms_ThatStayGoToAComputerThatIsThereMostOfTheTime(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	there := func(m store.Mac, hours int) {
		for h := range hours {
			m := m
			m.LastPollAt = d.now().Add(-time.Duration(h) * time.Hour)
			if err := e.st.SaveMac(bg, &m); err != nil {
				t.Fatal(err)
			}
		}
	}
	seldom, often, always := e.computer("seldom", "1"), e.computer("often", "2"), e.computer("always", "3")
	there(seldom, 5)
	there(often, 50)
	there(always, steadyHours+1)
	for _, m := range []store.Mac{seldom, often, always} { // all are connected
		e.hands(d, m)
	}
	ends := e.run(d, "ends", 1, 1, func(w *store.Workload) { w.Program.EndsAfterSecs = 60 })
	e.stage(d, e.hands(d, seldom, ends), store.StageFetching)

	w := e.run(d, "p", 1, 1, nil)
	e.hands(d, seldom)
	e.hands(d, often)
	e.hands(d, always, w)
	// Without a steady one the best gets it, and after a minute whoever asks.
	always.Program = store.Offer{}
	e.stage(d, e.now2(always.ProviderID), store.StageFetching)
	e.hands(d, always)
	w = e.run(d, "q", 1, 1, nil)
	e.hands(d, seldom)
	e.stage(d, e.hands(d, often, w), store.StageFetching)
	often.Program.CPUs = 4
	e.hands(d, often)
	w = e.run(d, "r", 1, 1, nil)
	e.hands(d, seldom)
	e.elapsed += betterFirst
	e.hands(d, seldom, w)
}

// now2 returns the only attempt of a computer.
func (e *buildEnv) now2(id string) *store.Assignment {
	e.t.Helper()
	live, err := e.st.DeliverAssignments(bg, id, store.PartAll, nil)
	if err != nil || len(live) != 1 {
		e.t.Fatalf("%s has %d runs (%v)", id, len(live), err)
	}
	return live[0]
}

func TestPrograms_ReportsOfAComputer(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	var told []string
	d.TellProgram = func(_ context.Context, run string) error { told = append(told, run); return nil }
	w := e.run(d, "p", 1, 1, nil)
	a := e.hands(d, e.computer("a", "owner a"), w)

	e.stage(d, a, store.StageFetching)
	if got := e.now(w); got.Status != store.StatusRunning || !got.StartedAt.IsZero() {
		t.Fatalf("it is charged while it fetches the image: %+v", got)
	}
	e.stage(d, a, store.StageStarting)
	e.elapsed = 5 * time.Minute
	e.stage(d, a, store.StageReady)
	ready := e.now(w).StartedAt
	e.elapsed = 6 * time.Minute
	e.stage(d, a, store.StageStarting) // held up on the way
	e.stage(d, a, store.StageReady)
	if got := e.now(w); got.StartedAt.IsZero() || !got.StartedAt.Equal(ready) {
		t.Fatalf("ready at %v, then %v", ready, got.StartedAt)
	}
	if got, err := e.st.GetAssignment(bg, a.ID); err != nil || got.Stage != store.StageReady {
		t.Errorf("stage %+v, %v", got, err)
	}
	e.tells(d, a, ProgramReport{Status: store.StatusFailed, ExitCode: 3, Failure: "program", Retry: true})
	got := e.now(w)
	if got.Result.Retry || got.Result.ExitCode != 3 || got.Result.Failure != "program" || got.FinishedAt.Sub(ready).Round(time.Second) != time.Minute {
		t.Errorf("the end: %+v, %v after ready", got.Result, got.FinishedAt.Sub(ready))
	}
	e.tells(d, a, ProgramReport{Status: store.StatusFailed, ExitCode: 3, Failure: "program"}) // it asks twice
	if err := d.ReportProgram(bg, w.ID, a.ID, ProgramReport{Status: store.StatusSucceeded}); !errors.Is(err, store.ErrInvalidState) {
		t.Errorf("another end: %v", err)
	}
	if err := d.ReportProgram(bg, w.ID, a.ID, ProgramReport{Status: store.StatusRunning, Stage: store.StageReady}); !errors.Is(err, store.ErrInvalidState) {
		t.Errorf("it runs again: %v", err)
	}
	if want := w.Labels["build_id"]; len(told) != 6 || slices.ContainsFunc(told, func(s string) bool { return s != want }) {
		t.Errorf("build-gateway hears %v", told)
	}
}

// Nothing is ever deleted in the queue. So what a customer has said of a program goes with its end, whoever ends it.
func TestPrograms_TheQueueForgetsWhatWasSaidOfOne(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	for name, end := range map[string]func(*store.Workload, *store.Assignment){
		"it ends": func(_ *store.Workload, a *store.Assignment) {
			e.tells(d, a, ProgramReport{Status: store.StatusSucceeded})
		},
		"its customer stops it": func(w *store.Workload, _ *store.Assignment) {
			if err := e.st.CancelWorkload(bg, w.ID, "stopped"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		w := e.run(d, name, 1, 1, func(w *store.Workload) {
			w.Program.Port, w.Program.Ready, w.Program.EnvNames = 80, "/theirs", []string{"*"}
		})
		a := e.hands(d, e.computer(name, "owner of "+name), w)
		e.stage(d, a, store.StageReady)
		if p := e.now(w).Program; p.Image != programImage || p.Ready != "/theirs" || len(p.EnvNames) != 1 {
			t.Errorf("%s: while it runs %+v", name, p)
		}
		end(w, a)
		if p := e.now(w).Program; p.Image+p.Ready != "" || p.EnvNames != nil || p.ProgramID != name || p.MemoryMiB != 1024 {
			t.Errorf("%s: after it %+v", name, p)
		}
		if a, err := e.st.GetAssignment(bg, a.ID); err != nil || a.Image != "" {
			t.Errorf("%s: its attempt still has %+v, %v", name, a, err)
		}
	}
}

// The program has ended three minutes after it was ready, and the computer can say so only an hour later. The customer
// pays for three minutes: the question of a computer is no sign of life of a program that it does not name any more.
func TestPrograms_AnEndThatIsHeardLate(t *testing.T) {
	for name, c := range map[string]struct{ ago, ran time.Duration }{
		"57 minutes later":       {57 * time.Minute, 3 * time.Minute},
		"at once":                {0, time.Hour},
		"before it was ready":    {5 * time.Hour, 0},
		"it ends in the future?": {-time.Hour, time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.programs()
			w := e.run(d, "p", 1, 1, func(w *store.Workload) { w.Program.EndsAfterSecs = 7200 })
			m := e.computer("a", "owner a")
			a := e.hands(d, m, w)
			seen := func() time.Time {
				got, err := e.st.GetAssignment(bg, a.ID)
				if err != nil {
					t.Fatal(err)
				}
				return got.LastSeenAt
			}
			// The answer with the order was lost: the computer asks again and gets it again.
			last := seen()
			m.Runs = []string{}
			e.hands(d, m, w)
			if got := seen(); !got.After(last) {
				t.Errorf("it is given the program again, and has no sign of life after %v", last)
			}
			e.stage(d, a, store.StageReady)
			ready := e.now(w).StartedAt
			last = seen()
			e.elapsed = time.Hour
			e.poll(d, m)
			if got := seen(); !got.Equal(last) {
				t.Errorf("it does not run any more, and has a sign of life at %v after %v", got, last)
			}
			m.Runs = []string{"another", a.ID}
			e.poll(d, m)
			if got := seen(); !got.After(last) {
				t.Errorf("it runs, and has no sign of life after %v", last)
			}
			e.tells(d, a, ProgramReport{Status: store.StatusSucceeded, Ago: c.ago})
			got := e.now(w)
			if ran := got.FinishedAt.Sub(ready).Round(time.Minute); got.Status != store.StatusSucceeded || ran != c.ran {
				t.Errorf("%s, it ran for %v, want %v", got.Status, ran, c.ran)
			}
		})
	}
}

// Our own entry is away for an hour. Nobody is heard, so no other computer could take a program either: each stays where
// it runs. When they are heard again, the one that has really gone loses its program after the usual time.
func TestPrograms_AllFallSilentTogether(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	var all []*store.Workload
	var has []*store.Assignment
	for i := range 4 {
		w := e.run(d, "p"+strconv.Itoa(i), 1, 1, nil)
		e.elapsed += betterFirst
		id := strconv.Itoa(i)
		all, has = append(all, w), append(has, e.hands(d, e.computer(id, "owner "+id), w))
	}
	heard := func(ids ...int) {
		t.Helper()
		for _, i := range ids {
			id := strconv.Itoa(i)
			e.poll(d, e.computer(id, "owner "+id))
			e.stage(d, has[i], store.StageReady)
		}
	}
	runs := func(want ...int) {
		t.Helper()
		for i, w := range all {
			if got := e.now(w).Status; (got == store.StatusRunning) != slices.Contains(want, i) {
				t.Errorf("after %v: program %d is %s, want these to run: %v", e.elapsed, i, got, want)
			}
		}
	}
	pass := func(whole time.Duration, heardAgain ...int) {
		t.Helper()
		for until := e.elapsed + whole; e.elapsed < until; {
			heard(heardAgain...)
			e.elapsed += SweepInterval
			e.sweep(d)
		}
	}
	e.sweep(d)
	heard(0, 1, 2, 3)
	pass(time.Hour)
	runs(0, 1, 2, 3)
	pass(ProgramSilentLimit-SweepInterval, 0, 1, 2)
	runs(0, 1, 2, 3)
	pass(SweepInterval, 0, 1, 2)
	runs(0, 1, 2)

	// Two of three homes are cut off, and one is heard all the time: the way to us is broken for most. But not for ever.
	pass(cutOffFor, 2)
	runs(0, 1, 2)
	pass(ProgramSilentLimit+SweepInterval, 2)
	runs(2)
}

// Our entry is away for a quarter of an hour, and all computers have one owner. Each program goes on where it runs.
func TestPrograms_AllComputersOfOneOwnerAreCutOff(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	var all []*store.Workload
	var has []*store.Assignment
	for i := range 2 {
		w := e.run(d, "p"+strconv.Itoa(i), 1, 1, nil)
		e.elapsed += betterFirst
		all, has = append(all, w), append(has, e.hands(d, e.computer(strconv.Itoa(i), "ioGrid"), w))
	}
	pass := func(whole time.Duration, heard ...int) {
		t.Helper()
		for until := e.elapsed + whole; e.elapsed < until; {
			for _, i := range heard {
				e.poll(d, e.computer(strconv.Itoa(i), "ioGrid"))
				e.stage(d, has[i], store.StageReady)
			}
			e.elapsed += SweepInterval
			e.sweep(d)
		}
	}
	e.sweep(d)
	pass(RestartGrace, 0, 1)
	pass(15 * time.Minute)
	for _, w := range all {
		e.want(w, store.StatusRunning)
	}
	pass(ProgramSilentLimit+SweepInterval, 1) // the other one has really gone
	e.want(all[0], store.StatusFailed)
	e.want(all[1], store.StatusRunning)
}

// Two homes were without power for an hour. The ioGrid of the first one begins anew: it says that the program was
// interrupted, and when it has begun itself. Paid is until the last sign of life, for nobody knows more.
func TestPrograms_AComputerThatWasOff(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	w := e.run(d, "p", 1, 1, nil)
	a := e.hands(d, e.computer("a", "owner a"), w)
	e.poll(d, e.computer("b", "owner b"))
	e.sweep(d)
	e.stage(d, a, store.StageReady)
	for until := e.elapsed + time.Hour; e.elapsed < until; {
		e.elapsed += SweepInterval
		e.sweep(d)
	}
	e.want(w, store.StatusRunning)
	e.tells(d, a, ProgramReport{Status: store.StatusFailed, ExitCode: -1, Failure: "owner", Ago: 5 * time.Second})
	got := e.want(w, store.StatusFailed)
	if ran := got.FinishedAt.Sub(got.StartedAt); ran > time.Minute {
		t.Errorf("it was off since it was ready, and its customer pays for %v", ran)
	}
}

// Two computers of one owner go away together while others are heard: the line of that home is off.
func TestPrograms_OneOwnerIsNoProofAgainstUs(t *testing.T) {
	now := time.Now()
	mac := func(owner string, ago time.Duration) store.Mac {
		return store.Mac{ProviderID: uuid.NewString(), OwnerUserID: owner, LastPollAt: now.Add(-ago)}
	}
	for name, c := range map[string]struct {
		macs []store.Mac
		want bool
	}{
		"nobody was there":                 {nil, false},
		"one owner, and another is heard":  {[]store.Mac{mac("a", 2*time.Minute), mac("a", 2*time.Minute), mac("b", 0)}, false},
		"one owner, and nobody is heard":   {[]store.Mac{mac("a", 2*time.Minute), mac("a", 2*time.Minute)}, true},
		"one computer":                     {[]store.Mac{mac("a", 2*time.Minute)}, false},
		"nobody knows whose they are":      {[]store.Mac{mac("", 2*time.Minute), mac("", 2*time.Minute), mac("b", 0)}, false},
		"two owners":                       {[]store.Mac{mac("a", 2*time.Minute), mac("b", 2*time.Minute)}, true},
		"one after the other":              {[]store.Mac{mac("a", 2*time.Minute), mac("b", 3*time.Minute), mac("c", 0)}, false},
		"one of the two is heard":          {[]store.Mac{mac("a", 2*time.Minute), mac("a", time.Second), mac("b", 2*time.Minute)}, false},
		"as many are heard":                {[]store.Mac{mac("a", 2*time.Minute), mac("b", 2*time.Minute), mac("c", 0), mac("d", 0)}, false},
		"more fell silent":                 {[]store.Mac{mac("a", 2*time.Minute), mac("b", 2*time.Minute), mac("c", 0)}, true},
		"more fell silent, but hours ago":  {[]store.Mac{mac("a", 2*time.Hour), mac("b", 2*time.Hour), mac("c", 0)}, false},
		"hours ago, and nobody came since": {[]store.Mac{mac("a", 2*time.Hour), mac("b", 2*time.Hour)}, true},
	} {
		if got := cutOff(c.macs, now); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Whatever a run was doing when its computer went away: it is over, and it ended at the last sign of life.
func TestPrograms_AComputerGoesAwayInEachState(t *testing.T) {
	for _, stage := range []string{"", store.StageFetching, store.StageStarting, store.StageReady} {
		t.Run("while "+stage, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.programs()
			w := e.run(d, "p", 1, 1, nil)
			m := e.computer("a", "owner a")
			a := e.hands(d, m, w)
			if stage != "" {
				e.stage(d, a, stage)
			}
			e.sweep(d)
			last, err := e.st.GetAssignment(bg, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			e.elapsed = ProgramSilentLimit - 10*time.Second
			e.sweep(d)
			if got := e.now(w).Status; stage != "" && got != store.StatusRunning {
				t.Fatalf("too early: %s", got)
			}
			e.elapsed = ProgramSilentLimit + time.Second
			e.sweep(d)
			got := e.now(w)
			if got.Status != store.StatusFailed || got.Result.Failure != failureGone || !got.Result.Abandoned || !got.FinishedAt.Equal(last.LastSeenAt) {
				t.Fatalf("%s, %+v, ended %v, last heard of %v", got.Status, got.Result, got.FinishedAt, last.LastSeenAt)
			}
			if err := d.ReportProgram(bg, w.ID, a.ID, ProgramReport{Status: store.StatusRunning, Stage: store.StageReady}); !errors.Is(err, store.ErrInvalidState) {
				t.Errorf("it comes back: %v", err)
			}
			// The answer to its next question does not name the run, so it stops it.
			if active, _, err := d.Poll(bg, m); err != nil || len(active) != 0 {
				t.Errorf("it may go on with %v (%v)", active, err)
			}
		})
	}
}

// A computer that this service has not been able to hear, because it was away itself, keeps its programs.
func TestPrograms_AServiceThatStartsWaitsForTheComputers(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	w := e.run(d, "p", 1, 1, nil)
	e.stage(d, e.hands(d, e.computer("a", "owner a"), w), store.StageReady)
	e.elapsed = time.Hour
	d = e.programs()
	e.sweep(d)
	e.elapsed += ProgramSilentLimit - time.Second
	e.sweep(d)
	if got := e.now(w).Status; got != store.StatusRunning {
		t.Fatalf("%s right after the start of the service", got)
	}
}

func TestPrograms_AComputerThatGivesItBack(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	broken := e.computer("broken", "owner a")
	back := ProgramReport{Status: store.StatusFailed, ExitCode: -1, Failure: failureOwner, Retry: true}
	of := func(customer string) func(*store.Workload) {
		return func(w *store.Workload) { w.WorkspaceID = customer }
	}
	// Not the same one again at once, but any other computer. Two programs of one customer say no more than one.
	for _, c := range [][2]string{{"p", "1"}, {"q", "1"}, {"r", "2"}, {"s", "3"}} {
		w := e.run(d, c[0], 1, 1, of(c[1]))
		e.tells(d, e.hands(d, broken, w), back)
		if got := e.now(w); !got.Result.Retry || got.Status != store.StatusFailed {
			t.Fatalf("%s, %+v", got.Status, got.Result)
		}
		again := e.run(d, c[0], 1, 1, of(c[1]))
		e.hands(d, broken)
		if c[0] == "p" {
			e.waits(d, again, 1, waitingForProgram[handedBack])
		}
		e.stage(d, e.hands(d, e.computer("works", "owner b"), again), store.StageReady)
	}
	// One that could not run what others can gets nothing more for a while.
	last := e.run(d, "t", 1, 1, nil)
	e.hands(d, broken)
	e.elapsed += programRest + time.Minute
	e.hands(d, broken, last)
}

// Three customers may be three accounts of one person, who has a computer that says ready of everything. Whatever they
// say of the other computers, a program waits for one of these no longer than betterFirst.
func TestPrograms_ThreeCustomersTakeNoComputerAway(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	m := e.computer("a", "owner a")
	for _, c := range []string{"1", "2", "3"} {
		of := func(w *store.Workload) { w.WorkspaceID = c }
		e.stage(d, e.hands(d, e.computer("own", "customer"), e.run(d, "p"+c, 1, 1, of)), store.StageReady)
		e.elapsed += betterFirst
		again := e.run(d, "p"+c, 1, 1, of)
		e.tells(d, e.hands(d, m, again), ProgramReport{Status: store.StatusFailed, ExitCode: -1, Failure: failureOwner, Retry: true})
	}
	good := e.run(d, "good", 1, 1, nil)
	e.hands(d, m)
	e.elapsed += betterFirst
	e.hands(d, m, good)
}

// Customers order programs that no computer can take, and pay more for them than the others. Each computer hands
// them back, again and again. That stops nobody else.
func TestPrograms_OrdersThatNoComputerCanTakeStopNobody(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	order := func(name, income string) *store.Workload {
		return e.run(d, name, 1, 1, func(w *store.Workload) {
			w.WorkspaceID, w.Labels[LabelIncome] = "customer of "+name, income
			w.SubmittedAt = w.SubmittedAt.Add(-betterFirst)
		})
	}
	const bad = 4
	for i := range bad {
		order("bad "+strconv.Itoa(i), "200")
	}
	var good *store.Workload
	for minute := range 100 {
		e.elapsed = time.Duration(minute) * time.Minute
		if minute == 45 {
			good = order("good", "100")
		}
		for c := range 5 {
			got := e.poll(d, e.computer("c"+strconv.Itoa(c), "owner "+strconv.Itoa(c)))
			if len(got) == 0 {
				continue
			}
			if got[0].Build.Program.ProgramID == "good" {
				if waited := e.elapsed - 45*time.Minute; waited > bad*time.Minute {
					t.Errorf("it waited %s", waited)
				}
				return
			}
			e.tells(d, got[0].Attempt, ProgramReport{Status: store.StatusFailed, ExitCode: -1, Failure: failureOwner, Retry: true})
			order(got[0].Build.Program.ProgramID, "200")
		}
	}
	t.Errorf("a good program waits for %s beside 5 computers: %+v", e.elapsed-45*time.Minute, e.now(good))
}

// After it was ready, a program goes to another computer that is there, and back to the same one if there is none.
// What a computer says of its end changes nothing about that, if it had it for long.
func TestPrograms_WhoMayHaveItAgain(t *testing.T) {
	for _, c := range []struct {
		says  ProgramReport
		after time.Duration
		again bool
	}{
		{ProgramReport{Status: store.StatusFailed, Failure: failureOwner}, time.Minute, true},
		{ProgramReport{Status: store.StatusFailed, Failure: failureGone}, time.Minute, true}, // it cannot say so, that is ours
		{ProgramReport{Status: store.StatusCancelled}, time.Minute, false},
		{ProgramReport{Status: store.StatusTimedOut, Failure: "time"}, time.Minute, false},
		{ProgramReport{Status: store.StatusFailed, Failure: "ready"}, time.Minute, false},
		{ProgramReport{Status: store.StatusFailed, Failure: failureProgram, ExitCode: 1}, time.Minute, false},
		{ProgramReport{Status: store.StatusFailed, Failure: failureProgram, ExitCode: 1}, programWorked, true},
		{ProgramReport{Status: store.StatusCancelled}, programWorked, true},
	} {
		t.Run(string(c.says.Status)+" "+c.says.Failure+" after "+c.after.String(), func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.programs()
			m := e.computer("a", "owner a")
			w := e.run(d, "p", 1, 1, nil)
			a := e.hands(d, m, w)
			e.stage(d, a, store.StageReady)
			e.elapsed += c.after
			e.tells(d, a, c.says)
			if got := e.now(w); got.Result.HandedBack == c.again || got.Result.Failure == failureGone {
				t.Errorf("%+v", got.Result)
			}
			next := e.run(d, "p", 1, 1, nil)
			other := e.computer("b", "owner b")
			other.Program = store.Offer{}
			if c.again {
				e.hands(d, other)
				e.hands(d, m, next)
				return
			}
			e.hands(d, m)
			e.elapsed += betterFirst
			e.hands(d, m)
			e.hands(d, e.computer("b", "owner b"), next)
		})
	}

	// Another computer goes first.
	e := newBuildEnv(t)
	d := e.programs()
	m, other := e.computer("a", "owner a"), e.computer("b", "owner b")
	a := e.hands(d, m, e.run(d, "p", 1, 1, nil))
	e.stage(d, a, store.StageReady)
	e.hands(d, other)
	e.tells(d, a, ProgramReport{Status: store.StatusFailed, Failure: failureOwner})
	next := e.run(d, "p", 1, 1, nil)
	e.hands(d, m)
	e.hands(d, other, next)
}

func TestPrograms_LimitsOfTime(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	ends := func(w *store.Workload) { w.Program.EndsAfterSecs = 600 }
	stays, waits := e.run(d, "stays", 1, 1, func(w *store.Workload) { w.Program.Country = "FR" }), e.run(d, "waits", 1, 1, func(w *store.Workload) { ends(w); w.Program.Country = "FR" })
	slow, late := e.run(d, "slow", 1, 1, nil), e.run(d, "late", 1, 1, ends)
	m := e.computer("a", "owner a")
	as, al := e.hands(d, m, slow), (*store.Assignment)(nil)
	e.stage(d, as, store.StageFetching)
	al = e.hands(d, m, late)
	e.stage(d, al, store.StageReady)
	ready := e.now(late).StartedAt
	e.sweep(d)
	step := func(until time.Duration) {
		for ; e.elapsed < until; e.elapsed += time.Minute {
			for w, a := range map[*store.Workload]*store.Assignment{slow: as, late: al} {
				if !e.now(w).Status.Terminal() {
					e.stage(d, a, store.StageFetching) // it lives
				}
			}
			e.sweep(d)
		}
	}
	step(20 * time.Minute)
	if got := e.now(late); got.Status != store.StatusTimedOut || got.Result.Failure != "time" || !got.FinishedAt.Equal(ready.Add(10*time.Minute)) {
		t.Errorf("its time was up: %s, %+v, after %v", got.Status, got.Result, got.FinishedAt.Sub(ready))
	}
	if got := e.now(slow); got.Status != store.StatusRunning {
		t.Errorf("a slow one: %s", got.Status)
	}
	step(programReadyWithin + 2*time.Minute)
	if got := e.now(slow); got.Status != store.StatusFailed || !got.Result.Retry {
		t.Errorf("one that never gets ready: %s, %+v", got.Status, got.Result)
	}
	e.elapsed = 30 * 24 * time.Hour
	e.sweep(d)
	if got := e.now(waits); got.Status != store.StatusRejected {
		t.Errorf("one that ends waits for a month: %s", got.Status)
	}
	if got := e.now(stays); got.Status != store.StatusQueued {
		t.Errorf("one that stays: %s", got.Status)
	}
}

func TestPrograms_AComputerThatLosesItsMark(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	checked := func(w *store.Workload) { w.Program.Checked = true }
	runs, waits := e.run(d, "p", 1, 1, checked), e.run(d, "q", 1, 1, checked)
	m := e.computer("a", "owner a")
	e.trusted["a"] = Trust{OwnerUserID: "owner a", Trusted: true}
	e.stage(d, e.hands(d, m, runs), store.StageReady)
	e.hands(d, m, waits) // handed over, and not begun
	e.trusted["a"] = Trust{OwnerUserID: "owner a"}
	e.hands(d, m)
	for _, w := range []*store.Workload{runs, waits} {
		if got := e.now(w); got.Status != store.StatusFailed || got.Result.Failure != failureGone {
			t.Errorf("%s: %s, %+v", w.Program.ProgramID, got.Status, got.Result)
		}
	}
}

// Without the yes of its owner to the terms that name them a computer gets no programs of others, and with a no it
// loses them. Builds, and programs of this owner, have nothing to do with it.
func TestPrograms_OnlyWithTheYesOfTheOwner(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	m := e.androidMac("a", 1, 32<<10)
	m.Platforms = append(m.Platforms, store.PlatformProgram)
	m.Address, m.Program = "home", store.Offer{Processor: "amd64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}
	says := func(yes *bool) {
		e.oldTrust = yes == nil
		e.trusted["a"] = Trust{Trusted: true, OwnerUserID: "owner a", Programs: yes}
	}
	of := func(id string) store.Offer {
		t.Helper()
		known, err := e.st.Mac(bg, id)
		if err != nil {
			t.Fatal(err)
		}
		return known.Program
	}
	theirs := e.run(d, "p", 1, 1, nil)
	own := e.run(d, "q", 1, 1, func(w *store.Workload) { w.SubmittedByUserID = "owner a" })
	says(new(false))
	e.stage(d, e.hands(d, m, own), store.StageReady)
	e.hands(d, m)
	e.waits(d, theirs, 1, waitingForProgram[notOffered])
	if o := of("a"); o.Processor != "" {
		t.Errorf("the others see it as a computer for programs: %+v", o)
	}
	build := e.submit(d)
	e.report(d, e.hands(d, m, build), store.StatusRunning)

	says(new(true))
	e.stage(d, e.hands(d, m, theirs), store.StageReady)
	begun := e.run(d, "r", 1, 1, nil)
	e.hands(d, m, begun) // handed over, and not begun
	later := e.run(d, "s", 1, 1, nil)
	// A providers-svc that does not answer, or that does not know the question, takes nothing away.
	e.trustErr = errors.New("away")
	e.hands(d, m, begun)
	e.trustErr = nil
	says(nil)
	e.hands(d, m, begun)
	if got := e.now(theirs); got.Status != store.StatusRunning {
		t.Errorf("without an answer: %s", got.Status)
	}

	says(new(false))
	e.hands(d, m)
	for _, w := range []*store.Workload{theirs, begun} {
		if got := e.now(w); got.Status != store.StatusFailed || got.Result.Failure != failureGone {
			t.Errorf("%s: %s, %+v", w.Program.ProgramID, got.Status, got.Result)
		}
	}
	for w, want := range map[*store.Workload]store.Status{own: store.StatusRunning, build: store.StatusRunning, later: store.StatusQueued} {
		if got := e.now(w); got.Status != want {
			t.Errorf("%s: %s, want %s", w.ID, got.Status, want)
		}
	}
	says(new(true))
	e.hands(d, m, later)
}

// Its owner takes it out of ioGrid.
func TestPrograms_AComputerIsRemoved(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	w := e.run(d, "p", 1, 1, nil)
	m := e.computer("a", "owner a")
	e.stage(d, e.hands(d, m, w), store.StageReady)
	e.trusted["a"] = Trust{OwnerUserID: "owner a", Removed: true}
	if err := d.Release(bg, "a"); err != nil {
		t.Fatal(err)
	}
	if got := e.now(w); got.Status != store.StatusFailed || got.Result.Failure != failureGone || got.StartedAt.IsZero() {
		t.Errorf("%s, %+v", got.Status, got.Result)
	}
}

// Phones and builds do not notice that a computer also runs programs.
func TestPrograms_TakeNoPlaceOfABuild(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	m := e.androidMac("mac", 1, 32<<10)
	e.trusted["mac"] = Trust{Trusted: true, OwnerUserID: "owner a"}
	m.Platforms = append(m.Platforms, store.PlatformProgram)
	m.Address, m.Program = "home", store.Offer{Processor: "arm64", CPUs: 4, MemoryMiB: 8192, DiskMiB: 50000, Guard: 1}
	arm := func(w *store.Workload) { w.Program.Processor = "arm64" }
	first := e.run(d, "p", 1, 1, arm)
	e.stage(d, e.hands(d, m, first), store.StageReady)

	// A build goes before a program that waits, and has its place beside the one that runs.
	second := e.run(d, "q", 1, 1, arm)
	build := e.submit(d)
	a := e.hands(d, m, build)
	e.waits(d, second, 1, waitingForProgram[fits])
	e.report(d, a, store.StatusRunning)
	if place, reason, err := d.Waiting(bg, e.submit(d)); err != nil || place != 1 || reason != waitingForIOS[fits] {
		t.Errorf("place %d, %q (%v) for the next build", place, reason, err)
	}
	e.hands(d, m, second)

	why, err := d.NoOrderFor(bg, m)
	if err != nil || why != "" {
		t.Errorf("its owner reads %q (%v)", why, err)
	}
}

// Two ask on one computer: one for builds, one for programs. Each gives back what it does not know, so it hears
// only of its own, and what one of them says wipes out nothing that the other one has said.
func TestPrograms_TwoAskOnOneComputer(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	m := e.computer("a", "owner a")
	builder := newMac("a")
	order := e.submit(d)
	program := e.run(d, "p", 1, 1, nil)

	build := e.hands(d, builder, order)
	run := e.hands(d, m, program)
	for _, c := range []struct {
		asks store.Mac
		has  string
	}{{builder, build.ID}, {m, run.ID}, {builder, build.ID}} {
		active, _, err := d.Poll(bg, c.asks)
		if err != nil || !slices.Equal(active, []string{c.has}) {
			t.Fatalf("%s hears %v (%v), want only %s", c.asks.Part(), active, err, c.has)
		}
	}
	if err := d.Report(bg, order.ID, build.ID, store.StatusRunning, "", nil); err != nil {
		t.Fatal(err)
	}
	e.stage(d, run, store.StageReady)

	macs, err := e.st.Macs(bg, d.now().Add(-connectedFor))
	if err != nil || len(macs) != 1 {
		t.Fatalf("%+v, %v", macs, err)
	}
	both := macs[0]
	if !both.Takes(store.PlatformIOS) || !both.Takes(store.PlatformProgram) || both.Program.CPUs != 4 || both.Address != m.Address {
		t.Errorf("it is known as %+v", both)
	}
	// A second copy knows that the first one is there, though the last question was about builds.
	if runs, err := e.st.ProgramRuns(bg, "p", d.now()); err != nil || len(runs) != 1 || runs[0].Address != m.Address || runs[0].OwnerUserID != "owner a" {
		t.Errorf("%+v, %v", runs, err)
	}

	// The one that asks for programs is gone, and the other goes on: no program waits for this computer.
	e.elapsed += connectedFor + time.Second
	e.hands(d, builder)
	if macs, err = e.st.Macs(bg, d.now().Add(-connectedFor)); err != nil || len(macs) != 1 || macs[0].Takes(store.PlatformProgram) {
		t.Errorf("%+v, %v", macs, err)
	}
}

// A model of ours goes only to a computer that has named it, and nothing else goes to a place that has room only for those.
func TestPrograms_OurOwnModels(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	ours := func(model string) func(*store.Workload) {
		return func(w *store.Workload) { w.Program.Image, w.Program.Processor = store.OwnAI+model, "arm64" }
	}
	listens := e.run(d, "listens", 1, 1, ours("whisper-small.en"))
	speaks := e.run(d, "speaks", 1, 1, ours("zonos3-mini"))
	customer := e.run(d, "p", 1, 1, func(w *store.Workload) { w.Program.Processor = "arm64" })

	usual := e.computer("usual", "owner a")
	usual.Program.Processor = "arm64"
	e.hands(d, usual, customer)

	native := e.computer("native", "owner b")
	native.Program = store.Offer{Processor: "arm64", AI: []string{"piper", "zonos3-mini"}}
	e.stage(d, e.hands(d, native, speaks), store.StageReady)
	native.Program.AI = []string{"piper"}
	e.hands(d, native)
	if _, reason, err := d.Waiting(bg, listens); err != nil || reason != waitingForProgram[noModel] {
		t.Errorf("%q, %v", reason, err)
	}
	native.Program.AI = []string{"whisper-small.en"}
	e.hands(d, native, listens)
}

// Builds and phones come first on a Mac. One that comes while a model of ours starts must not take it away for long.
func TestPrograms_AModelOfOursComesBackAfterABuild(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	mac := e.computer("mac", "owner a")
	mac.Program = store.Offer{Processor: "arm64", AI: []string{"zonos3-mini"}}
	back := ProgramReport{Status: store.StatusFailed, ExitCode: -1, Failure: "owner", Retry: true}
	for range 12 {
		w := e.run(d, "speaks", 1, 1, func(w *store.Workload) { w.Program.Image, w.Program.Processor = store.OwnAI+"zonos3-mini", "arm64" })
		e.tells(d, e.hands(d, mac, w), back)
		again := e.run(d, "speaks", 1, 1, func(w *store.Workload) { w.Program.Image, w.Program.Processor = store.OwnAI+"zonos3-mini", "arm64" })
		e.hands(d, mac) // not in the same moment: then it would start and end all the time
		e.elapsed += modelRest + time.Second
		e.tells(d, e.hands(d, mac, again), back)
		e.elapsed += modelRest + time.Second
	}
}

// A build pushes a model out of a Mac that has not room for both. So it goes to a Mac that serves nothing, also when
// the one with the model asks first, and also when the other one is busy: the build waits there, the voice goes on.
func TestPrograms_ABuildLeavesAServingMacAlone(t *testing.T) {
	e := newBuildEnv(t)
	d := e.programs()
	d.BuildsPerMac = 1
	model := func(w *store.Workload) { w.Program.Image, w.Program.Processor = store.OwnAI+"zonos3-mini", "arm64" }
	speaker := e.computer("speaker", "owner a")
	speaker.Program = store.Offer{Processor: "arm64", AI: []string{"zonos3-mini"}}
	voice := e.hands(d, speaker, e.run(d, "speaks", 1, 1, model))
	e.stage(d, voice, store.StageReady)

	serving, other := e.mac16("speaker", 12<<10), e.mac16("other", 12<<10)
	serving.Platforms, other.Platforms = []string{store.PlatformIOS}, []string{store.PlatformIOS}
	e.gets(d, other)
	first, second := e.submit(d), e.submit(d)
	e.gets(d, serving)
	got := e.gets(d, other, first)
	e.report(d, got[0], store.StatusRunning)
	other.MemoryMiB -= first.BuildMemoryMiB()
	other.Runs = []string{got[0].ID}
	e.gets(d, serving)
	e.gets(d, other)

	// Without the other one there is nobody else for it.
	e.elapsed += connectedFor + time.Second
	e.gets(d, serving, second)
}
