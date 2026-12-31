//go:build integration

package demos

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/xcode"
)

// The whole way: a link, a visitor, his order, the machine, the picture, the end.
func TestDemo_WholeWay(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	if l.App != "Shop" || l.StartsLeft != nil || l.ExpiresAt != nil || l.IdleSeconds != nil {
		t.Fatalf("%+v", l)
	}
	d := e.start(reference)
	if d.State.State != Waiting || d.Place != 1 || d.Machine || d.App != "Shop" || d.UpTo != 240 {
		t.Fatalf("%+v", d)
	}
	e.round()
	order := e.order(d.ID)
	b, err := e.builds.Get(bg, maker, order)
	if err != nil {
		t.Fatal(err)
	}
	if b.BuildCommand != "bash demo/run.sh" || b.Source != builds.SourceUpload || !b.NeedsVM || !b.NeedsTrustedMac() || !b.HasSecrets || b.DemoID != d.ID ||
		b.TimeoutSecs != builds.NoTimeLimit || b.EnvVars["DEMO_SECONDS"] != "63072000" || len(b.ArtifactPaths) != 0 || b.EnvVars["DEMO_URL"] != "wss://builds.example/v1/demos/"+d.ID+"/device" || b.EnvVars["DEMO_APP"] != "app/app.zip" {
		t.Errorf("the order: %+v", b)
	}
	sent := e.macs.Submissions()[len(e.macs.Submissions())-1]
	if sent.BuildID != order || !sent.Demo || !sent.NeedsVM || !sent.NeedsTrustedMac {
		t.Errorf("handed over as %+v", sent)
	}
	_, src, err := e.builds.OpenSource(bg, order)
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(src)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	if !slices.Equal(names, []string{"demo/run.sh", "demo/bin/device", "app/app.zip"}) {
		t.Errorf("the source has %v", names)
	}

	if st := e.state(d); st.Builds != nil {
		t.Errorf("nobody has said how many builds are before him: %d", *st.Builds)
	}
	for _, n := range []int{2, 0} { // that there is none is said too
		e.macs.SetState(order, workloadclient.State{Status: "queued", QueuePosition: 7, BuildsBefore: &n, BuildsBeforeNext: new(int)})
		e.round()
		if st := e.state(d); st.State != Waiting || st.Place != 1 || !st.Machine || st.Builds == nil || *st.Builds != n {
			t.Errorf("behind %d builds: %+v", n, st)
		}
	}
	for _, none := range []bool{true, false} { // the Mac that can run it goes to sleep, and comes back
		e.macs.SetState(order, workloadclient.State{Status: "queued", BuildsBefore: new(int), BuildsBeforeNext: new(int), NoneCan: none})
		e.round()
		if st := e.state(d); st.State != Waiting || st.NoneCan != none {
			t.Errorf("no connected Mac can run it, %t: %+v", none, st)
		}
	}
	// His Mac makes the machine: he waits for nobody any more. If it gives the order back, he does.
	for _, c := range []struct {
		status string
		want   Status
	}{{"dispatched", Starting}, {"queued", Waiting}, {"dispatched", Starting}} {
		e.macs.SetState(order, workloadclient.State{Status: c.status, BuildsBefore: new(int), BuildsBeforeNext: new(int)})
		e.round()
		if st := e.state(d); st.State != c.want || (st.Builds == nil) != (c.want == Starting) {
			t.Errorf("%s: %+v", c.status, st)
		}
	}
	// While workloads-svc is away, nobody knows more than that the order went there.
	e.macs.SetState(order, workloadclient.State{Status: "dispatched"})
	e.round()
	if st := e.state(d); st.State != Waiting || st.Builds != nil {
		t.Errorf("nobody knows how far it is: %+v", st)
	}
	epoch := e.running(d)
	later := 1 // a build that came later: he has his Mac already
	e.macs.SetState(order, workloadclient.State{Status: "running", StartedAt: time.Now(), BuildsBefore: &later, BuildsBeforeNext: &later})
	e.round()
	if st := e.state(d); st.State != Running || st.Away != 0 || st.Machine || st.Builds != nil {
		t.Errorf("%+v", st)
	}
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, End: EndedByVisitor})
	if a.State.State != Ended || a.State.Reason != EndedByVisitor {
		t.Errorf("%+v", a)
	}
	e.round()
	if !slices.Contains(e.macs.Cancels(), order) {
		t.Error("the order goes on")
	}
	e.mac(order, builds.StatusCancelled)
	e.round()
	if !one[bool](e, `SELECT order_done FROM build_gateway_demos WHERE id = $1`, d.ID) {
		t.Error("the order is not done")
	}
	e.ended(d, EndedByVisitor) // that the order was cancelled is not the reason
	n := len(e.macs.Cancels())
	e.round()
	if len(e.macs.Cancels()) != n {
		t.Error("cancelled again")
	}
	if left := one[int](e, `SELECT starts_left FROM build_gateway_demo_links WHERE id = $1`, l.ID); left != manyStarts-1 {
		t.Errorf("%d starts left, want %d", left, manyStarts-1)
	}
}

func TestLink_OnlyForAnAppOfTheSimulator(t *testing.T) {
	e := newEnv(t)
	app := appZip("iPhoneSimulator")
	make := func(b *builds.Build, artifact string) error {
		_, err := e.pod().CreateLink(bg, by(maker, "maker"), b.ID, artifact, "", OwnLimits{})
		return err
	}
	refused(t, "an app for a real iPhone", make(e.built(maker, "Shop.app.zip", appZip("iPhoneOS")), ""), ErrNoApp)
	refused(t, "no result", make(e.built(maker), ""), ErrAppGone)
	refused(t, "another file", make(e.built(maker, "a.txt", "x"), ""), ErrNoApp)
	two := e.built(maker, "a.app.zip", app, "b.app.zip", app)
	refused(t, "two apps", make(two, ""), ErrNoApp)
	if err := make(two, "b.app.zip"); err != nil {
		t.Errorf("one of two: %v", err)
	}
	refused(t, "a name that is not there", make(two, "c.app.zip"), ErrNoApp)
	b, err := e.builds.Submit(bg, maker, "maker", "", builds.SubmitRequest{GitURL: "https://example.com/app.git", GitRef: "main", BuildCommand: "make"})
	if err != nil {
		t.Fatal(err)
	}
	refused(t, "a build that has not ended", make(b, ""), ErrBuildOpen)
	if _, err := e.pod().CreateLink(bg, by(other, "x"), two.ID, "b.app.zip", "", OwnLimits{}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("the build of another workspace: %v", err)
	}
	e.limits.App = 100
	refused(t, "too large", make(two, "b.app.zip"), ErrTooLarge)
	e.limits.App = 0
	for range 4 {
		if err := make(two, "b.app.zip"); err != nil {
			t.Fatal(err)
		}
	}
	refused(t, "a sixth link", make(two, "b.app.zip"), ErrManyLinks)
	e.off = true
	refused(t, "switched off", make(two, "b.app.zip"), ErrOff)
}

// The names in one archive can take 100 MB, so they are read for one call at a time.
func TestLink_ReadsOneArchiveAtATime(t *testing.T) {
	e := newEnv(t)
	b := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator"))
	s := e.pod()
	s.reads <- struct{}{} // somebody else reads
	short, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	defer cancel()
	if _, err := s.CreateLink(short, by(maker, "maker"), b.ID, "", "", OwnLimits{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a link while another archive is read: %v", err)
	}
	<-s.reads
	for range 2 {
		if _, err := s.CreateLink(bg, by(maker, "maker"), b.ID, "", "", OwnLimits{}); err != nil {
			t.Fatal(err)
		}
	}
}

// One archive is read at a time, for all customers. So one of them waits for it once, and not at
// all when he has his links already.
func TestLink_OneCustomerDoesNotHoldUpTheOthers(t *testing.T) {
	e := newEnv(t)
	b, foreign := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator")), e.built(other, "Shop.app.zip", appZip("iPhoneSimulator"))
	s := e.pod()
	s.reads <- struct{}{} // an archive is read
	first := make(chan error, 1)
	go func() {
		_, err := s.CreateLink(bg, by(maker, "maker"), b.ID, "", "", OwnLimits{})
		first <- err
	}()
	e.eventually("he waits", func() bool { _, waits := s.making.Load(maker); return waits })
	short, cancel := context.WithTimeout(bg, 5*time.Second)
	defer cancel()
	_, err := s.CreateLink(short, by(maker, "maker"), b.ID, "", "", OwnLimits{})
	refused(t, "a second one at the same moment", err, ErrOneLink)
	<-s.reads
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if _, err := s.CreateLink(bg, by(maker, "maker"), b.ID, "", "", OwnLimits{}); err != nil {
			t.Fatal(err)
		}
	}
	s.reads <- struct{}{}
	_, err = s.CreateLink(short, by(maker, "maker"), b.ID, "", "", OwnLimits{})
	refused(t, "a sixth, while an archive is read", err, ErrManyLinks)
	<-s.reads
	if _, err := s.CreateLink(bg, by(other, "other"), foreign.ID, "", "", OwnLimits{}); err != nil {
		t.Error(err)
	}
}

// Only a hash is stored: whoever reads the database cannot open a link, nor watch.
func TestSecretsAreNotStored(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.round()
	device := e.deviceKey(d.ID)
	for _, table := range []string{"build_gateway_demo_links", "build_gateway_demos", "build_gateway_builds"} {
		all := one[string](e, `SELECT COALESCE(string_agg(x::text, ' '), '') FROM `+table+` x`)
		for what, secret := range map[string]string{"reference": reference, "key of the visitor": d.ViewerKey, "key of the device": device} {
			if strings.Contains(all, secret) {
				t.Errorf("%s has the %s", table, what)
			}
		}
	}
}

func TestStart_Refusals(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	try := func(reference string) error {
		_, err := e.pod().Start(bg, reference)
		return err
	}
	unknown, _ := newKey()
	refused(t, "unknown", try(unknown), ErrNoLink)
	refused(t, "no key at all", try("' OR 1=1"), ErrNoLink)
	d := e.start(reference)
	refused(t, "twice on one link", try(reference), ErrRunning)
	_, second := e.link(maker)
	e.start(second)
	_, third := e.link(maker)
	refused(t, "a third of one workspace", try(third), ErrWorkspace)
	_, foreign := e.link(other)
	if err := try(foreign); err != nil {
		t.Errorf("another workspace: %v", err)
	}
	e.limits.Open = 3
	_, foreign = e.link(other)
	refused(t, "too many in all", try(foreign), ErrBusy)
	e.limits.Open = 0

	if err := e.pod().end(bg, d.ID, EndedByVisitor); err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE build_gateway_demo_links SET starts_left = 0 WHERE id = $1`, l.ID)
	refused(t, "used up", try(reference), ErrLinkUsedUp)
	e.sql(`UPDATE build_gateway_demo_links SET starts_left = 1, expires_at = now() - interval '1 second' WHERE id = $1`, l.ID)
	refused(t, "expired", try(reference), ErrLinkExpired)
	e.off = true
	refused(t, "switched off", try(third), ErrOff)
}

// Nobody counts the starts of a day, neither of a workspace nor of a link.
func TestStart_NoLimitOfADay(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	again := func() error {
		d, err := e.pod().Start(bg, reference)
		if err == nil {
			err = e.pod().end(bg, d.ID, EndedByVisitor)
		}
		return err
	}
	for n := range 120 {
		if err := again(); err != nil {
			t.Fatalf("start %d: %v", n+1, err)
		}
	}
}

// One person has made ten workspaces and opens the pages of 20 links in them. They bring him no more
// than one workspace does: the visitor of somebody else gets a place, and the next turn but one.
func TestStart_WorkspacesBringNeitherPlacesNorTurns(t *testing.T) {
	e := newEnv(t)
	var his []string
	for i := range 20 {
		_, r := e.linkBy("one person", fmt.Sprintf("33333333-3333-4333-8333-%012d", i%10))
		his = append(his, r)
	}
	open := func() (ids []string) {
		for _, r := range his {
			d, err := e.pod().Start(bg, r)
			if err == nil {
				ids = append(ids, d.ID)
			} else if !errors.Is(err, ErrRunning) {
				refused(t, "one more of his", err, ErrWorkspace)
			}
		}
		return ids
	}
	if n := len(open()); n != 2 {
		t.Errorf("he has %d places, want 2 as in one workspace", n)
	}
	_, foreign := e.link(other)
	d := e.start(foreign)
	if d.Place != 2 {
		t.Errorf("the visitor of somebody else has the place %d, want 2", d.Place)
	}
	e.round()
	first := one[string](e, `SELECT id FROM build_gateway_demos WHERE order_id IS NOT NULL`)
	if first == d.ID {
		t.Fatal("whoever came first is not the first: this test shows nothing")
	}
	if err := e.pod().end(bg, first, EndedByVisitor); err != nil {
		t.Fatal(err)
	}
	e.mac(e.order(first), builds.StatusCancelled)
	if err := e.pod().follow(bg); err != nil {
		t.Fatal(err)
	}
	if n := len(open()); n != 1 {
		t.Errorf("he has %d places again, want the one that is free", n)
	}
	if st := e.state(d); st.Place != 1 {
		t.Errorf("one of his is over, and the visitor of somebody else has the place %d", st.Place)
	}
	e.round()
	if e.order(d.ID) == "" {
		t.Error("the turn went to him a second time")
	}
}

// The other way round: the people of one workspace share its places and its turns.
func TestStart_PeopleOfOneWorkspaceShareIt(t *testing.T) {
	e := newEnv(t)
	_, a := e.linkBy("a", maker)
	_, b := e.linkBy("b", maker)
	_, c := e.linkBy("c", maker)
	first, second := e.start(a), e.start(b)
	_, err := e.pod().Start(bg, c)
	refused(t, "a third of one workspace", err, ErrWorkspace)
	_, foreign := e.link(other)
	d := e.start(foreign)
	if d.Place != 2 || e.state(second).Place != 3 {
		t.Errorf("the places %d and %d, want 2 for the visitor of somebody else and 3 for the second of the workspace", d.Place, e.state(second).Place)
	}
	e.round()
	if st := e.state(first); st.Place != 1 || !st.Machine {
		t.Errorf("it is his turn, and he reads %+v", st)
	}
	if err := e.pod().end(bg, first.ID, EndedByVisitor); err != nil {
		t.Fatal(err)
	}
	e.mac(e.order(first.ID), builds.StatusCancelled)
	e.round()
	e.round()
	if e.order(d.ID) == "" || e.order(second.ID) != "" {
		t.Error("the workspace has two turns, one after the other")
	}
}

// One person has a demo in two workspaces, and in the first of them a colleague had the last turn.
// The next order goes to the one that reads "place 1".
func TestStart_ThePlaceSaysWhoseTurnItIs(t *testing.T) {
	e := newEnv(t)
	_, colleagues := e.linkBy("colleague", maker)
	before := e.start(colleagues)
	e.round()
	order := e.order(before.ID)
	if order == "" {
		t.Fatal("the colleague had no turn: this test shows nothing")
	}
	if err := e.pod().end(bg, before.ID, EndedByVisitor); err != nil {
		t.Fatal(err)
	}
	e.mac(order, builds.StatusCancelled)
	if err := e.pod().follow(bg); err != nil {
		t.Fatal(err)
	}
	_, here := e.linkBy("one person", maker)
	_, there := e.linkBy("one person", other)
	first, second := e.start(here), e.start(there)
	if a, b := e.state(first).Place, e.state(second).Place; a != 1 || b != 2 {
		t.Fatalf("the places %d and %d", a, b)
	}
	e.round()
	if e.order(first.ID) == "" || e.order(second.ID) != "" {
		t.Error("the turn went to somebody who reads place 2")
	}
}

// A key may have no owner that we know. Two of those are not one person.
func TestStart_WithoutAPersonTheWorkspaceCounts(t *testing.T) {
	e := newEnv(t)
	var first *Started
	for i := range 4 {
		_, r := e.linkBy("", []string{maker, other}[i/2])
		if d := e.start(r); i == 0 {
			first = d
		} else if i == 2 && d.Place != 2 {
			t.Errorf("the first of the other workspace has the place %d, want 2", d.Place)
		}
	}
	if st := e.state(first); st.Place != 1 {
		t.Errorf("%+v", st)
	}
	_, r := e.linkBy("", maker)
	_, err := e.pod().Start(bg, r)
	refused(t, "a third of one workspace", err, ErrWorkspace)
}

// Somebody tries references all the time, and another one holds the lock of the starts up.
// Neither of them stops a visitor with a real one, nor a builder.
func TestStart_StrangersHoldNobodyUp(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	s := e.pod()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				unknown, _ := newKey()
				var no *Refusal
				if _, err := s.Start(bg, unknown); !errors.As(err, &no) || no != ErrNoLink && no != ErrBusy {
					t.Error(err)
					return
				}
			}
		})
	}
	for range 20 {
		begin := time.Now()
		d, err := s.Start(bg, reference)
		if err != nil {
			t.Fatal(err)
		}
		if took := time.Since(begin); took > 2*time.Second {
			t.Errorf("a start took %v", took)
		}
		if n := e.pool.Stat().AcquiredConns(); int(n) > s.limits.Calls {
			t.Errorf("visitors use %d connections", n)
		}
		if err := e.pod().end(bg, d.ID, StartFailed); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()

	// Two starts never count the open demos at the same time: a known reference waits for the
	// lock, an unknown one gets its answer without it.
	held, err := e.pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Rollback(bg) }()
	if _, err := held.Exec(bg, `SELECT pg_advisory_xact_lock(hashtextextended('build-demos', 0))`); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	defer cancel()
	if _, err := s.Start(short, reference); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a start while another one counts: %v", err)
	}
	unknown, _ := newKey()
	ctx, cancel := context.WithTimeout(bg, 2*time.Second)
	defer cancel()
	_, err = s.Start(ctx, unknown)
	refused(t, "while the lock is held", err, ErrNoLink)
}

func TestStart_ManyAtOnce(t *testing.T) {
	e := newEnv(t)
	e.limits = Limits{Open: 7, OpenPerSpace: 5}
	var references []string
	for i := range 20 {
		_, r := e.link([]string{maker, other}[i%2])
		references = append(references, r)
	}
	s := e.pod()
	var wg sync.WaitGroup
	for _, r := range references {
		for range 2 {
			wg.Go(func() {
				var no *Refusal
				if _, err := s.Start(bg, r); err != nil && !errors.As(err, &no) {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	if n := one[int](e, `SELECT count(*) FROM build_gateway_demos`); n != 7 {
		t.Errorf("%d demos, want 7", n)
	}
	if n := one[int](e, `SELECT max(n) FROM (SELECT count(*) n FROM build_gateway_demos GROUP BY workspace_id) x`); n > 5 {
		t.Errorf("%d of one workspace, want 5 at most", n)
	}
	if n := one[int](e, `SELECT max(n) FROM (SELECT count(*) n FROM build_gateway_demos GROUP BY link_id) x`); n > 1 {
		t.Errorf("%d on one link", n)
	}
}

// One order at a time; the others wait in the line and see their place.
func TestLine(t *testing.T) {
	e := newEnv(t)
	e.limits = Limits{OpenPerSpace: 10}
	var demos []*Started
	for range 3 {
		_, r := e.link(maker)
		demos = append(demos, e.start(r))
	}
	pods := []*Service{e.pod(), e.pod(), e.pod()}
	var wg sync.WaitGroup
	for _, s := range pods {
		wg.Go(func() {
			if err := s.promote(bg); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	e.eventually("the order is sent", func() bool {
		return pods[0].sending.Load()+pods[1].sending.Load()+pods[2].sending.Load() == 0
	})
	e.round()
	if n := one[int](e, `SELECT count(*) FROM build_gateway_demos WHERE order_id IS NOT NULL`); n != 1 {
		t.Fatalf("%d orders, want 1", n)
	}
	before, next := 3, 4
	e.macs.SetState(e.order(demos[0].ID), workloadclient.State{Status: "queued", BuildsBefore: &before, BuildsBeforeNext: &next})
	e.round()
	for i, d := range demos {
		builds := map[bool]int{true: before, false: next}[i == 0]
		if st := e.state(d); st.Place != i+1 || st.Machine != (i == 0) || st.Builds == nil || *st.Builds != builds {
			t.Errorf("visitor %d: %+v, want him behind %d builds", i, st, builds)
		}
	}
	// The maker of the second one has too many builds, so the third one goes first.
	e.sql(`UPDATE build_gateway_demos SET refused_at = now() WHERE id = $1`, demos[1].ID)
	if a, b := e.state(demos[1]).Place, e.state(demos[2]).Place; a != 3 || b != 2 {
		t.Errorf("the one that was refused has place %d and the other one %d, want 3 and 2", a, b)
	}
	e.sql(`UPDATE build_gateway_demos SET refused_at = '-infinity' WHERE id = $1`, demos[1].ID)
	// The first one goes. Its order still has the Mac, so the next one waits for that.
	for _, why := range []Reason{Left, EndedByVisitor} {
		if err := e.pod().end(bg, demos[0].ID, why); err != nil {
			t.Fatal(err)
		}
	}
	if st := e.state(demos[0]); st.Reason != Left {
		t.Errorf("the first reason counts: %+v", st)
	}
	e.round()
	if e.order(demos[1].ID) != "" {
		t.Error("two orders at a time")
	}
	if st := e.state(demos[1]); st.Place != 1 || st.Machine || st.Builds != nil {
		t.Errorf("%+v, and nobody knows a number while there is no order", st)
	}
	e.mac(e.order(demos[0].ID), builds.StatusCancelled)
	e.round() // sees that the order has ended
	e.round()
	if e.order(demos[1].ID) == "" || e.order(demos[2].ID) != "" {
		t.Error("not the next one")
	}
	if st := e.state(demos[2]); st.Place != 2 || st.Builds != nil {
		t.Errorf("%+v", st)
	}
}

// Two customers have apps that never show a picture, and somebody starts each of them again as
// soon as it may be. The visitor of a third one gets his turn all the same, and sees his place.
func TestLine_CustomersTakeTurns(t *testing.T) {
	e := newEnv(t)
	links := map[string][]string{}
	workspaces := []string{maker, other, "33333333-3333-4333-8333-333333333333"}
	for i, w := range workspaces {
		for range 2 - i/2 {
			_, r := e.link(w)
			links[w] = append(links[w], r)
		}
	}
	open := map[string]*Started{}
	again := func(w string) {
		for _, r := range links[w] {
			if open[r] == nil || e.state(open[r]).State == Ended {
				open[r] = e.start(r)
			}
		}
	}
	his := func() *Started { return open[links[workspaces[2]][0]] }
	for _, w := range workspaces {
		again(w)
	}
	if st := e.state(his()); st.Place != 3 {
		t.Errorf("he has the place %d, want 3: behind one of each", st.Place)
	}
	for turn := 1; ; turn++ {
		e.round()
		id := one[string](e, `SELECT id FROM build_gateway_demos WHERE order_id IS NOT NULL AND NOT order_done`)
		if id == his().ID {
			if turn != 3 {
				t.Errorf("his turn is number %d, want 3", turn)
			}
			return
		}
		if turn == 3 {
			t.Fatal("two customers keep the only place")
		}
		if st := e.state(his()); st.Place != 4-turn {
			t.Errorf("in turn %d he has the place %d, want %d", turn, st.Place, 4-turn)
		}
		if err := e.pod().end(bg, id, StartFailed); err != nil {
			t.Fatal(err)
		}
		e.mac(e.order(id), builds.StatusCancelled)
		if err := e.pod().follow(bg); err != nil { // sees that the order has ended
			t.Fatal(err)
		}
		again(maker)
		again(other)
	}
}

// A customer has had a turn, some hours ago, and is in the line again. Whoever had none yet goes
// before him, though he came later.
func TestLine_ATurnIsRemembered(t *testing.T) {
	e := newEnv(t)
	_, his := e.link(maker)
	_, foreign := e.link(other)
	first := e.start(his)
	e.round()
	order := e.order(first.ID)
	if err := e.pod().end(bg, first.ID, StartFailed); err != nil {
		t.Fatal(err)
	}
	e.mac(order, builds.StatusCancelled)
	if err := e.pod().follow(bg); err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE build_gateway_demos SET created_at = created_at - interval '5 hours', ordered_at = ordered_at - interval '5 hours'`)
	again, new := e.start(his), e.start(foreign)
	if a, b := e.state(again).Place, e.state(new).Place; a != 2 || b != 1 {
		t.Errorf("they have the places %d and %d, want 2 and 1", a, b)
	}
	e.round()
	if e.order(again.ID) != "" || e.order(new.ID) == "" {
		t.Error("the one who had a turn goes first")
	}
}

// An order that never got its source was a turn, too. But only the one of that moment.
func TestLine_AnOrderWithoutASourceIsATurn(t *testing.T) {
	e := newEnv(t)
	const third = "33333333-3333-4333-8333-333333333333"
	references := map[string]string{}
	for i, w := range []string{maker, other, third} {
		_, references[w] = e.link(w)
		d := e.start(references[w])
		e.round()
		order := e.order(d.ID)
		if err := e.pod().end(bg, d.ID, StartFailed); err != nil {
			t.Fatal(err)
		}
		e.mac(order, builds.StatusCancelled)
		if err := e.pod().follow(bg); err != nil {
			t.Fatal(err)
		}
		e.ago(d.ID, time.Duration(3-i)*time.Hour)
	}
	e.sql(`UPDATE build_gateway_demos SET ordered_at = NULL WHERE workspace_id = $1`, other)
	last, second, first := e.start(references[third]), e.start(references[other]), e.start(references[maker])
	if a, b, c := e.state(first).Place, e.state(second).Place, e.state(last).Place; a != 1 || b != 2 || c != 3 {
		t.Errorf("their turns were 3, 2 and 1 hours ago, and they have the places %d, %d and %d", a, b, c)
	}
}

// The pod with the session is gone, or the database was away for 40 s, while somebody waits in
// the line. His page tries again every 8 s at the latest, but nobody can take the demo before the
// lease is over. He keeps his place.
func TestLine_WhoWaitsOutlivesThePod(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	viewer := HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)}
	e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: viewer.KeySHA256})
	e.ago(d.ID, 45*time.Second)
	e.round()
	if a := e.hold(d.ID, viewer); !a.Mine || a.State.State != Waiting {
		t.Fatalf("%+v", a)
	}
	// Whoever does not come back has left.
	e.ago(d.ID, 5*time.Minute+31*time.Second)
	e.round()
	e.ended(d, Left)
}

// A phone locks itself while its visitor waits, and stops the page. For 5 minutes his place is
// kept. But nobody gets a Mac who is not here: others go first, and he is the next one when he is back.
func TestLine_WhoIsAwayKeepsHisPlace(t *testing.T) {
	e := newEnv(t)
	_, his := e.link(maker)
	_, foreign := e.link(other)
	first := e.start(his)
	if first.Away != 300 {
		t.Errorf("he may be away for %d s", first.Away)
	}
	e.ago(first.ID, 4*time.Minute+58*time.Second)
	e.round()
	if st := e.state(first); st.State != Waiting || st.Place != 1 || e.order(first.ID) != "" {
		t.Fatalf("away for nearly 5 minutes: %+v, order %q", st, e.order(first.ID))
	}
	second := e.start(foreign)
	if st := e.state(second); st.Place != 2 {
		t.Errorf("the place of the one who is away may come back, so it counts: %+v", st)
	}
	e.round()
	if e.order(second.ID) == "" || e.order(first.ID) != "" {
		t.Fatal("the Mac waits for somebody who is not here")
	}
	if err := e.pod().end(bg, second.ID, EndedByVisitor); err != nil {
		t.Fatal(err)
	}
	e.mac(e.order(second.ID), builds.StatusCancelled)
	e.start(foreign)
	e.hold(first.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(first.ViewerKey)})
	e.round()
	if e.order(first.ID) == "" {
		t.Fatal("he is back, and has lost his place")
	}
	// A phone starts for him now. Nobody asks any more if his page is open.
	if st := e.state(first); st.Away != 0 {
		t.Errorf("with a phone he may be away for %d s", st.Away)
	}
	e.sql(`UPDATE build_gateway_demos SET viewer_seen_at = now() - interval '14 minutes', lease_until = now() - interval '14 minutes' WHERE id = '` + first.ID + `'`)
	e.round()
	if st := e.state(first); st.State == Ended {
		t.Errorf("away for 14 minutes: %+v", st)
	}
}

// The order of a demo was refused, so it goes behind all that were not tried yet. The next demo
// of the same customer does not go behind with it.
func TestLine_ARefusedOneHoldsNoneOfHisOwnUp(t *testing.T) {
	e := newEnv(t)
	_, foreign := e.link(other)
	_, his := e.link(maker)
	_, hisSecond := e.link(maker)
	had := e.start(foreign)
	e.round()
	order := e.order(had.ID)
	if err := e.pod().end(bg, had.ID, StartFailed); err != nil {
		t.Fatal(err)
	}
	e.mac(order, builds.StatusCancelled)
	if err := e.pod().follow(bg); err != nil {
		t.Fatal(err)
	}
	refused := e.start(his)
	e.sql(`UPDATE build_gateway_demos SET refused_at = now() WHERE id = '` + refused.ID + `'`)
	again := e.start(foreign)
	if a, b := e.state(again).Place, e.state(refused).Place; a != 1 || b != 2 {
		t.Errorf("they have the places %d and %d, want 1 and 2: the refused one goes behind", a, b)
	}
	second := e.start(hisSecond)
	if a, b, c := e.state(second).Place, e.state(again).Place, e.state(refused).Place; a != 1 || b != 2 || c != 3 {
		t.Errorf("they have the places %d, %d and %d, want 1, 2 and 3", a, b, c)
	}
	e.round()
	if e.order(second.ID) == "" {
		t.Error("whoever had a turn goes before one who had none")
	}
}

// faulty is our own side while something is wrong with it.
type faulty struct {
	Builds
	err error
}

func (f faulty) Submit(context.Context, string, string, string, builds.SubmitRequest) (*builds.Build, error) {
	return nil, f.err
}

// Our database, or another part of ours, was away in the moment in which a visitor had his turn.
// He is still the next one, before all who come meanwhile, also when a pod was stopped at it.
func TestLine_AFaultOfOursCostsNoTurn(t *testing.T) {
	for what, turn := range map[string]func(e *env){
		"a fault": func(e *env) {
			s := e.pod()
			s.builds = faulty{s.builds, errors.New("it is away")}
			if err := s.Round(bg); err != nil {
				t.Fatal(err)
			}
			e.eventually("it was tried", func() bool { return s.sending.Load() == 0 })
		},
		"a pod that was stopped": func(e *env) {
			if _, ok, err := e.pod().claim(bg); err != nil || !ok {
				t.Fatal(ok, err)
			}
		},
	} {
		e := newEnv(t)
		_, his := e.link(maker)
		_, foreign := e.link(other)
		first := e.start(his)
		turn(e)
		if e.order(first.ID) != "" || !one[bool](e, `SELECT claimed_until > now() FROM build_gateway_demos`) {
			t.Fatalf("%s: he has an order, or it was not tried: this test shows nothing", what)
		}
		second := e.start(foreign)
		if a, b := e.state(first).Place, e.state(second).Place; a != 1 || b != 2 {
			t.Errorf("%s: they have the places %d and %d, want 1 and 2", what, a, b)
		}
		e.round()
		if e.order(second.ID) != "" {
			t.Errorf("%s: somebody else goes first while it is tried again", what)
		}
		e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second' WHERE claimed_until > now()`) // later
		e.round()
		if e.order(first.ID) == "" || e.order(second.ID) != "" {
			t.Errorf("%s: it was his turn", what)
		}
	}
}

// A demo that keeps its turn must not keep it for something that never works.
func TestLine_WhatNeverWorksEnds(t *testing.T) {
	e := newEnv(t)
	l, his := e.link(maker)
	d := e.start(his)
	e.sql(`DELETE FROM build_gateway_builds WHERE id = $1`, l.BuildID) // a database that was set back
	e.round()
	e.ended(d, StartFailed)
}

// Every way in which a demo ends without demo-gateway, and what happens to its order and
// to the start of the link.
func TestEnds(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(e *env, d *Started)
		want Reason
		left int // starts of 20
	}{
		{"he never came", func(e *env, d *Started) { e.ago(d.ID, 5*time.Minute+time.Second) }, Left, 19},
		{"nobody took the order", func(e *env, d *Started) {
			e.round()
			e.ago(d.ID, 31*time.Minute)
			e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		}, NoMachine, 20},
		{"the device came, and the Mac did not say that it had begun", func(e *env, d *Started) {
			e.round()
			a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true})
			e.ago(d.ID, 31*time.Minute)
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true})
			e.round()
			if st := e.state(d); st.State == Ended {
				e.t.Errorf("ended as %s while the device is there", st.Reason)
			}
			e.mac(e.order(d.ID), builds.StatusRunning)
			e.mac(e.order(d.ID), builds.StatusFailed)
		}, StartFailed, 19},
		{"the order was refused", func(e *env, d *Started) { e.round(); e.mac(e.order(d.ID), builds.StatusRejected) }, NoMachine, 20},
		{"the order failed before the picture", func(e *env, d *Started) {
			e.round()
			e.mac(e.order(d.ID), builds.StatusRunning)
			e.mac(e.order(d.ID), builds.StatusFailed)
		}, StartFailed, 19},
		{"no picture came", func(e *env, d *Started) {
			e.round()
			e.mac(e.order(d.ID), builds.StatusRunning)
			e.round()
			e.ago(d.ID, 16*time.Minute)
			e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		}, StartFailed, 19},
		{"no picture was taken from the device", func(e *env, d *Started) {
			e.round()
			e.mac(e.order(d.ID), builds.StatusRunning)
			e.round()
			a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true})
			e.ago(d.ID, 16*time.Minute)
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true})
		}, StartFailed, 19},
		{"the app is broken, so the device says hello and gives up", func(e *env, d *Started) {
			e.round()
			e.mac(e.order(d.ID), builds.StatusRunning)
			e.round()
			a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true, End: DeviceLost})
		}, DeviceLost, 19},
		{"the pod is gone before the first picture", func(e *env, d *Started) {
			e.round()
			a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true, Device: true})
			e.ago(d.ID, 40*time.Second)
		}, Interrupted, 20},
		{"switched off before the first picture", func(e *env, d *Started) { e.round(); e.off = true }, SwitchedOff, 20},
		{"the order ended while it ran", func(e *env, d *Started) { e.running(d); e.mac(e.order(d.ID), builds.StatusFailed) }, DeviceLost, 19},
		{"the pod with the session is gone", func(e *env, d *Started) { e.running(d); e.ago(d.ID, 40*time.Second) }, Interrupted, 19},
		{"its owner ended it", func(e *env, d *Started) {
			e.running(d)
			if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
				e.t.Fatal(err)
			}
		}, EndedByMaker, 19},
		{"switched off", func(e *env, d *Started) { e.running(d); e.off = true }, SwitchedOff, 19},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			_, reference := e.link(maker)
			e.sql(`UPDATE build_gateway_demo_links SET starts_left = 20`)
			d := e.start(reference)
			c.do(e, d)
			e.round()
			e.ended(d, c.want)
			if left := one[int](e, `SELECT starts_left FROM build_gateway_demo_links`); left != c.left {
				t.Errorf("%d starts left, want %d", left, c.left)
			}
			order := e.order(d.ID)
			if order == "" {
				return
			}
			b, err := e.builds.Get(bg, maker, order)
			if err != nil {
				t.Fatal(err)
			}
			if !b.Status.Terminal() {
				e.round()
				if !slices.Contains(e.macs.Cancels(), order) {
					t.Error("its machine goes on")
				}
			}
		})
	}
}

func TestEndLink(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	d := e.start(reference)
	if err := e.pod().EndLink(bg, other, l.BuildID, l.ID); !errors.Is(err, ErrNoLink) {
		t.Fatalf("another workspace: %v", err)
	}
	for range 2 {
		if err := e.pod().EndLink(bg, maker, l.BuildID, l.ID); err != nil {
			t.Fatal(err)
		}
	}
	e.ended(d, LinkEnded)
	_, err := e.pod().Start(bg, reference)
	refused(t, "a link that was ended", err, ErrLinkExpired)
	links, err := e.pod().Links(bg, maker, l.BuildID)
	if err != nil || len(links) != 1 || links[0].EndedAt == nil || links[0].URL != "" {
		t.Errorf("%+v %v", links, err)
	}
}

func TestEndWorkspace(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	_, unused := e.link(maker)
	_, others := e.link(other)
	for range 2 {
		if err := e.pod().EndWorkspace(bg, maker); err != nil {
			t.Fatal(err)
		}
	}
	e.ended(d, LinkEnded)
	for _, r := range []string{reference, unused} {
		_, err := e.pod().Start(bg, r)
		refused(t, "a link of the workspace", err, ErrLinkExpired)
	}
	e.start(others)
}

// A phone runs until its owner ends it. When his workspace is closed he can end nothing any more,
// so the closing does it, however long the phone runs; the phone of somebody else goes on.
func TestEndWorkspace_APhoneWithoutAnEnd(t *testing.T) {
	e := newEnv(t)
	e.limits.Orders = 2
	_, reference := e.link(maker)
	_, foreign := e.link(other)
	his := e.start(reference)
	e.running(his)
	theirs := e.start(foreign)
	epoch := e.running(theirs)
	theirsGoesOn := func() {
		t.Helper()
		a := e.hold(theirs.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
		if a.State.State != Running {
			t.Errorf("the phone of another workspace: %+v", a.State)
		}
	}
	for _, d := range []*Started{his, theirs} {
		e.ago(d.ID, 400*24*time.Hour)
	}
	theirsGoesOn()
	if err := e.pod().EndWorkspace(bg, maker); err != nil {
		t.Fatal(err)
	}
	e.ended(his, LinkEnded)
	e.round()
	if c := e.macs.Cancels(); len(c) != 1 || c[0] != e.order(his.ID) {
		t.Errorf("cancelled: %v", c)
	}
	if left := one[int](e, `SELECT count(*) FROM build_gateway_demo_links WHERE workspace_id = $1 AND ended_at IS NULL`, maker); left != 0 {
		t.Errorf("%d links have no end", left)
	}
	theirsGoesOn()
}

// The pod with the session hears only with its next call that the maker has ended the link. That
// call must not bring the demo back, or his DELETE would last for 5 s.
func TestEndLink_NoCallOfThePodUndoesIt(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	d := e.start(reference)
	epoch := e.running(d)
	if err := e.pod().EndLink(bg, maker, l.BuildID, l.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Viewer: true, Device: true, Picture: true})
		if a.State.State != Ended || a.State.Reason != LinkEnded {
			t.Fatalf("the pod hears %+v", a)
		}
		e.ended(d, LinkEnded)
	}
}

// A start that goes on while its link is ended would leave a demo that EndLink has not seen. So
// EndLink waits for the lock that each start has.
func TestEndLink_WaitsForAStart(t *testing.T) {
	e := newEnv(t)
	l, _ := e.link(maker)
	held, err := e.pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Rollback(bg) }()
	if _, err := held.Exec(bg, `SELECT pg_advisory_xact_lock(hashtextextended('build-demos', 0))`); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	defer cancel()
	if err := e.pod().EndLink(short, maker, l.BuildID, l.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("while a start goes on: %v", err)
	}
}

// The maker ends a link in the moment in which its demo ends and gives the start back. Each
// of the two locks the link and the demo.
func TestEndLink_WhileItsDemoEnds(t *testing.T) {
	e := newEnv(t)
	for range 30 {
		l, reference := e.link(maker)
		d := e.start(reference)
		s := e.pod()
		var byMaker, byUs error
		var wg sync.WaitGroup
		wg.Go(func() { byMaker = s.EndLink(bg, maker, l.BuildID, l.ID) })
		wg.Go(func() { byUs = s.end(bg, d.ID, NoMachine) })
		wg.Wait()
		if byMaker != nil || byUs != nil {
			t.Fatalf("the maker: %v, the round: %v", byMaker, byUs)
		}
	}
}

// The results of a build go after 3 days, but not while a link needs them.
func TestLinkKeepsTheApp(t *testing.T) {
	e := newEnv(t)
	l, _ := e.link(maker)
	kept := func() bool {
		b, err := e.builds.Get(bg, maker, l.BuildID)
		if err != nil {
			t.Fatal(err)
		}
		return len(b.Artifacts) == 1
	}
	b, _ := e.builds.Get(bg, maker, l.BuildID)
	if v := e.builds.Views(bg, b)[0]; v.ExpiresAt != nil || b.KeepUntil == nil || !b.KeepUntil.Equal(builds.KeepForGood) {
		t.Errorf("the maker reads %v, and it is kept until %v", v.ExpiresAt, b.KeepUntil)
	}
	e.sql(`UPDATE build_gateway_builds SET submitted_at = submitted_at - interval '4 days',
  record = jsonb_set(record, '{finished_at}', to_jsonb(now() - interval '4 days'))`)
	if err := e.builds.Purge(bg); err != nil {
		t.Fatal(err)
	}
	if !kept() {
		t.Fatal("deleted while the link lives")
	}
	if err := e.pod().EndLink(bg, maker, l.BuildID, l.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.builds.Purge(bg); err != nil {
		t.Fatal(err)
	}
	if kept() {
		t.Error("kept after the end of the link")
	}
	_, err := e.pod().CreateLink(bg, by(maker, "maker"), l.BuildID, "", "", OwnLimits{})
	refused(t, "a link to an app that is gone", err, ErrAppGone)
}

// heldKeep is the builds with a word about an app that takes its time.
type heldKeep struct {
	Builds
	asked, goOn chan struct{}
}

func (k heldKeep) Keep(ctx context.Context, id string, until *time.Time) error {
	close(k.asked)
	<-k.goOn
	return k.Builds.Keep(ctx, id, until)
}

// The last link of an app ends in the moment in which a new one is made, by another pod.
func TestLinkKeepsTheApp_WhenAnotherOneEnds(t *testing.T) {
	e := newEnv(t)
	l, _ := e.link(maker)
	s := e.pod()
	k := heldKeep{s.builds, make(chan struct{}), make(chan struct{})}
	s.builds = k
	ended, made := make(chan error, 1), make(chan error, 1)
	go func() { ended <- s.EndLink(bg, maker, l.BuildID, l.ID) }()
	<-k.asked // it has seen that there is no link any more
	var next *Link
	go func() {
		var err error
		last := time.Now().Add(9 * 24 * time.Hour).Truncate(time.Second)
		next, err = e.pod().CreateLink(bg, by(maker, "maker"), l.BuildID, "", "", OwnLimits{ExpiresAt: &last})
		made <- err
	}()
	e.eventually("the new link is there", func() bool {
		return one[int](e, `SELECT count(*) FROM build_gateway_demo_links WHERE ended_at IS NULL`) == 1
	})
	time.Sleep(200 * time.Millisecond) // and its maker says how long the app is needed
	close(k.goOn)
	if err := errors.Join(<-ended, <-made); err != nil {
		t.Fatal(err)
	}
	b, err := e.builds.Get(bg, maker, l.BuildID)
	if err != nil || b.KeepUntil == nil || !b.KeepUntil.Equal(*next.ExpiresAt) {
		t.Errorf("the app is kept until %v, want %v (%v)", b.KeepUntil, next.ExpiresAt, err)
	}
}

// Many links end at once, and there are few connections to the database.
func TestKeep_ManyAtOnce(t *testing.T) {
	e := newEnv(t)
	l, _ := e.link(maker)
	c := e.pool.Config()
	c.MaxConns = 3
	few, err := pgxpool.NewWithConfig(bg, c)
	if err != nil {
		t.Fatal(err)
	}
	defer few.Close()
	s := e.pod()
	s.pool = few
	s.builds = builds.NewService(builds.Options{Store: store.NewPostgres(few, nil), Dispatcher: e.macs, Storage: e.files, Credit: e.credit, Logger: slog.New(slog.DiscardHandler)})
	begin := time.Now()
	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			if err := s.keep(bg, l.BuildID); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("it took %v", took)
	}
}

// The maker's browser is closed while his link is made. What was begun is done.
func TestKeep_AlsoWhenTheCallerIsGone(t *testing.T) {
	e := newEnv(t)
	l, _ := e.link(maker)
	e.sql(`UPDATE build_gateway_builds SET job = job - 'keep_until'`)
	gone, cancel := context.WithCancel(bg)
	cancel()
	if err := e.pod().keep(gone, l.BuildID); err != nil {
		t.Fatal(err)
	}
	if b, err := e.builds.Get(bg, maker, l.BuildID); err != nil || b.KeepUntil == nil {
		t.Errorf("not kept: %v", err)
	}
}

// Each start without a picture costs the maker up to a quarter of an hour on a Mac. After three
// in a row the link has ended, and he can read why.
func TestLink_EndsWhenItsAppDoesNotStart(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	try := func(end func(d *Started)) {
		t.Helper()
		d := e.start(reference)
		e.round()
		end(d)
		if st := e.state(d); st.State != Ended {
			t.Fatalf("%+v", st)
		}
		if order := e.order(d.ID); order != "" {
			if b, _ := e.builds.Get(bg, maker, order); !b.Status.Terminal() {
				e.mac(order, builds.StatusCancelled)
			}
			e.round()
		}
	}
	failed := func(d *Started) { // the Mac says so
		e.mac(e.order(d.ID), builds.StatusRunning)
		e.round()
		e.mac(e.order(d.ID), builds.StatusFailed)
		e.round()
	}
	lost := func(d *Started) { // demo-gateway says so
		a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true})
		e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, End: DeviceLost})
	}
	pictured := func(d *Started) {
		a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true, Picture: true})
		e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, End: DeviceLost})
	}
	notBegun := func(why Reason) func(d *Started) {
		return func(d *Started) {
			if err := e.pod().end(bg, d.ID, why); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func() Link {
		t.Helper()
		links, err := e.pod().Links(bg, maker, l.BuildID)
		if err != nil || len(links) != 1 {
			t.Fatalf("%+v %v", links, err)
		}
		return links[0]
	}
	for _, end := range []func(*Started){
		failed, failed, pictured, // a picture: from the beginning
		failed, notBegun(Left), notBegun(NoMachine), notBegun(StartFailed), lost, // no Mac, no cost
	} {
		try(end)
		if now := read(); now.EndedAt != nil || now.EndedWhy != "" {
			t.Fatalf("ended too early: %+v", now)
		}
	}
	try(failed)
	if now := read(); now.EndedAt == nil || now.EndedWhy != "app_does_not_start" {
		t.Fatalf("after three in a row: %+v", now)
	}
	_, err := e.pod().Start(bg, reference)
	refused(t, "a fourth start", err, ErrNoStart)

	// He can look at the app, and make another link to it.
	kept := func() *time.Time {
		t.Helper()
		if err := e.pod().keep(bg, l.BuildID); err != nil {
			t.Fatal(err)
		}
		b, err := e.builds.Get(bg, maker, l.BuildID)
		if err != nil {
			t.Fatal(err)
		}
		return b.KeepUntil
	}
	if until := kept(); until == nil || time.Until(*until) < 167*time.Hour || time.Until(*until) > 168*time.Hour {
		t.Errorf("the app is kept until %v, want 7 days", until)
	}
	next, err := e.pod().CreateLink(bg, by(maker, "maker"), l.BuildID, "", "", OwnLimits{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{next.ID, l.ID} {
		if err := e.pod().EndLink(bg, maker, l.BuildID, id); err != nil {
			t.Fatal(err)
		}
	}
	if until := kept(); until != nil {
		t.Errorf("he has ended both, and the app is kept until %v", until)
	}
	_, err = e.pod().Start(bg, reference)
	refused(t, "a link that he has ended himself since", err, ErrLinkExpired)
}

// A connection to the database hangs. The round comes back, and the next one does the work. An
// order that it has begun is not cut off with it.
func TestRound_HasATimeLimit(t *testing.T) {
	e := newEnv(t)
	e.limits.step = 300 * time.Millisecond
	_, reference := e.link(maker)
	d := e.start(reference)
	s := e.pod()
	slow := &slowSource{Builds: s.builds, takes: 3 * e.limits.step}
	s.builds = slow
	if err := s.Round(bg); err != nil {
		t.Fatal(err)
	}
	e.eventually("the order is sent", func() bool { return s.sending.Load() == 0 })
	if !one[bool](e, `SELECT ordered_at IS NOT NULL FROM build_gateway_demos WHERE id = $1`, d.ID) {
		t.Error("the order was cut off with the round")
	}

	held, err := e.pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Rollback(bg) }()
	if _, err := held.Exec(bg, `LOCK TABLE build_gateway_demos IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	back := make(chan error, 1)
	go func() { back <- e.pod().Round(bg) }()
	select {
	case err := <-back:
		if err == nil {
			t.Error("nothing could be done, and the round says that all was")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the round hangs")
	}
	if err := held.Rollback(bg); err != nil {
		t.Fatal(err)
	}
	if err := e.pod().Round(bg); err != nil {
		t.Error(err)
	}
}

// slowSource takes the source of an order slowly.
type slowSource struct {
	Builds
	takes time.Duration
}

func (b *slowSource) PutDemoSource(ctx context.Context, workspaceID, id, sum string, size int64, body io.Reader) (*builds.Build, error) {
	select {
	case <-time.After(b.takes):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.Builds.PutDemoSource(ctx, workspaceID, id, sum, size, body)
}

func TestHold(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	viewer := hexHash(d.ViewerKey)
	wrong, _ := newKey()
	ask := func(req HoldRequest) error { _, err := e.pod().Hold(bg, d.ID, req); return err }
	refused(t, "a wrong key", ask(HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(wrong)}), ErrNoDemo)
	refused(t, "no key", ask(HoldRequest{Relay: "a:1", As: AsViewer}), ErrNoDemo)
	refused(t, "a device before the order", ask(HoldRequest{Relay: "a:1", As: AsDevice}), ErrNoDemo)
	refused(t, "the visitor's key as that of a device", ask(HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: viewer}), ErrNoDemo)
	refused(t, "no such role", ask(HoldRequest{Relay: "a:1", As: "maker", KeySHA256: viewer}), ErrNoDemo)
	refused(t, "a reason that is not its own", ask(HoldRequest{Relay: "a:1", Epoch: 1, End: SwitchedOff}), ErrNoDemo)
	if one[int64](e, `SELECT epoch FROM build_gateway_demos`) != 0 {
		t.Fatal("somebody without a key took the lease")
	}

	first := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: viewer})
	if !first.Mine || first.Epoch != 1 || first.LeaseSeconds != 30 || first.IdleSeconds != builds.NoTimeLimit || first.RunSeconds != builds.NoTimeLimit || first.State.Away != 300 ||
		!first.Direct || !slices.Equal(first.Stun, []string{"stun.example:3478"}) {
		t.Fatalf("%+v", first)
	}
	if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: viewer}); a.Mine || a.Holder != "a:1" || a.Epoch != 1 {
		t.Fatalf("two have it: %+v", a)
	}
	refused(t, "the number of another pod", ask(HoldRequest{Relay: "b:1", Epoch: 1, Viewer: true}), ErrLost)

	// The first pod is silent for too long, another one takes over.
	e.ago(d.ID, 31*time.Second)
	if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: viewer}); !a.Mine || a.Epoch != 2 {
		t.Fatalf("%+v", a)
	}
	refused(t, "the old pod wakes up", ask(HoldRequest{Relay: "a:1", Epoch: 1, End: Idle}), ErrLost)
	if st := e.state(d); st.State != Waiting {
		t.Fatalf("the old pod has ended it: %+v", st)
	}

	// A pod that stops lets it go, and the next one has it at once.
	e.hold(d.ID, HoldRequest{Relay: "b:1", Epoch: 2, Release: true})
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: viewer}); !a.Mine || a.Epoch != 3 {
		t.Fatalf("%+v", a)
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: 3, Release: true})

	// The key of the device is spent at its hello, not before.
	e.round()
	device := hexHash(e.deviceKey(d.ID))
	for range 2 {
		if a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: device}); a.Epoch != 4 {
			t.Fatalf("%+v", a)
		}
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: 4, Device: true, Viewer: true})
	refused(t, "a second device", ask(HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: device}), ErrSpent)

	// The pod with the device is gone, and nothing brings that session back.
	e.ago(d.ID, 31*time.Second)
	if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: viewer}); a.State.State != Ended || a.State.Reason != Interrupted {
		t.Fatalf("%+v", a)
	}
	if a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: viewer}); a.State.State != Ended {
		t.Fatalf("%+v", a)
	}
}

// Many pods ask at the same moment: one has it.
func TestHold_ManyAtOnce(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	s := e.pod()
	var mu sync.Mutex
	mine := map[string]bool{}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			relay := fmt.Sprintf("10.0.0.%d:1", i)
			a, err := s.Hold(bg, d.ID, HoldRequest{Relay: relay, As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			if err != nil {
				t.Error(err)
			} else if a.Mine {
				mu.Lock()
				mine[relay] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(mine) != 1 {
		t.Errorf("%d have it", len(mine))
	}
}

// Strangers who try keys share a few connections to the database. A pod that renews its
// lease does not wait behind them.
func TestHold_StrangersWait(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
	s := e.pod()
	for range cap(s.checks) {
		s.checks <- struct{}{}
	}
	short, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	defer cancel()
	unknown, _ := newKey()
	_, err := s.Hold(short, d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(unknown)})
	refused(t, "a key while all places are taken", err, ErrBusy)
	if _, err := s.Hold(bg, d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true}); err != nil {
		t.Errorf("a renewal: %v", err)
	}
	<-s.checks
	for range s.limits.Calls { // however many call at the other door
		s.calls <- struct{}{}
	}
	for range 2 * cap(s.checks) { // each gives its place back
		if _, err := s.Hold(bg, d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(unknown)}); !errors.Is(err, ErrNoDemo) {
			t.Fatal(err)
		}
	}
}

// Many keys at a time while the database is slow. They have two of its ten connections, beside the
// four of the visitors, and the builds have the others.
func TestHold_KeysShareTwoConnections(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	slow, err := e.pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = slow.Rollback(bg) }()
	if _, err := slow.Exec(bg, `SELECT 1 FROM build_gateway_demos WHERE id = $1 FOR UPDATE`, d.ID); err != nil {
		t.Fatal(err)
	}
	s := e.pod()
	ctx, cancel := context.WithCancel(bg)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	for range 20 {
		wg.Go(func() {
			_, _ = s.Hold(ctx, d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		})
	}
	used := func() int32 { return e.pool.Stat().AcquiredConns() - 1 }
	e.eventually("they ask", func() bool { return used() >= 2 })
	for range 20 {
		if n := used(); n != 2 {
			t.Fatalf("they have %d connections", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The database is slow and strangers go on calling. Only so many wait, the others hear it at once.
func TestStart_FewStrangersWait(t *testing.T) {
	e := newEnv(t)
	s := e.pod()
	for range s.limits.Calls {
		leave, err := s.enter(bg)
		if err != nil {
			t.Fatal(err)
		}
		defer leave()
	}
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	most := int64(waitPerCall * s.limits.Calls)
	for range most - int64(s.limits.Calls) {
		go func() { _, _ = s.enter(ctx) }()
	}
	e.eventually("they wait", func() bool { return s.waiting.Load() == most })
	begin := time.Now()
	unknown, _ := newKey()
	_, err := s.Start(bg, unknown)
	refused(t, "one more", err, ErrBusy)
	if took := time.Since(begin); took > time.Second {
		t.Errorf("he waited %v", took)
	}
	cancel()
	e.eventually("their places are free", func() bool { return s.waiting.Load() == int64(s.limits.Calls) })
}

// A maker who has as many builds as he may gets no order. The demos of others go on.
func TestOrder_AFullWorkspaceHoldsNobodyUp(t *testing.T) {
	e := newEnv(t)
	_, blocked := e.link(maker)
	_, free := e.link(other)
	for n := 0; ; n++ {
		if _, err := e.builds.Submit(bg, maker, "maker", "", builds.SubmitRequest{Source: builds.SourceUpload, BuildCommand: "make", ArtifactPaths: []string{}}); err != nil {
			break
		}
		if n == 1000 {
			t.Fatal("this workspace is never full: this test shows nothing")
		}
	}
	first, second := e.start(blocked), e.start(free)
	e.round()
	if e.order(first.ID) != "" || e.order(second.ID) != "" {
		t.Fatal("the full workspace has an order, or was not the first: this test shows nothing")
	}
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second' WHERE claimed_until > now()`) // 10 s later
	e.round()
	if e.order(second.ID) == "" || e.order(first.ID) != "" {
		t.Error("the demo of another customer still waits")
	}
	if a, b := e.state(first).Place, e.state(second).Place; a != 2 || b != 1 {
		t.Errorf("they have the places %d and %d, want 2 and 1", a, b)
	}
}

// A maker who sends his own sources slowly has all of his places taken. His demo has an order
// by then, and with it the only place for a demo: it must get its source all the same.
func TestOrder_TheMakersUploadsHoldNobodyUp(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	var err error
	for n := 0; !errors.Is(err, builds.ErrBusy); n++ {
		if n == 10 {
			t.Fatal("his places are never taken: this test shows nothing")
		}
		b, submitted := e.builds.Submit(bg, maker, "maker", "", builds.SubmitRequest{Source: builds.SourceUpload, BuildCommand: "make", ArtifactPaths: []string{}})
		if submitted != nil {
			t.Fatal(submitted)
		}
		r, w := io.Pipe()
		ended := make(chan error, 1)
		go func() {
			_, err := e.builds.PutSource(bg, maker, b.ID, strings.Repeat("ab", 32), 1<<20, r)
			_ = r.CloseWithError(io.ErrClosedPipe)
			ended <- err
		}()
		if _, refused := w.Write([]byte("slow")); refused != nil {
			err = <-ended
		}
		t.Cleanup(func() { _ = w.CloseWithError(io.ErrUnexpectedEOF) })
	}
	d := e.start(reference)
	e.round()
	if b, err := e.builds.Get(bg, maker, e.order(d.ID)); err != nil || b.Status != builds.StatusDispatched {
		t.Errorf("the order of the demo is %s, %v", b.Status, err)
	}
}

// Nor can he send a source to the order of a demo himself.
func TestOrder_TheSourceComesFromUs(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	c, _, err := e.pod().claim(bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pod().submit(bg, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.builds.PutSource(bg, maker, e.order(d.ID), strings.Repeat("ab", 32), 4, strings.NewReader("mine")); !errors.Is(err, builds.ErrOtherSource) {
		t.Errorf("a source from the maker: %v", err)
	}
}

// The room for his files is gone when the order is there already. That stays so for days.
func TestOrder_NoRoomForTheSource(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	c, _, err := e.pod().claim(bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pod().submit(bg, c); err != nil {
		t.Fatal(err)
	}
	e.sql(`INSERT INTO build_gateway_files (key, build_id, place, workspace_id, bytes, touched_at) VALUES ('k', 'b', 'source', $1, 1::bigint << 40, now())`, maker)
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second'`)
	for range 3 { // it ends, its order is cancelled, and that is recorded
		e.round()
	}
	if b, err := e.builds.Get(bg, maker, e.order(d.ID)); err != nil || !b.Status.Terminal() {
		t.Errorf("the order is %s, %v", b.Status, err)
	}
	if !one[bool](e, `SELECT order_done AND status = 'ended' FROM build_gateway_demos`) {
		t.Error("the demo still has the place of the next one")
	}
	// It ends within seconds, so a visitor could use up the maker's starts of the day.
	if left := one[int](e, `SELECT starts_left FROM build_gateway_demo_links`); left != manyStarts-1 {
		t.Errorf("%d starts left, want %d", left, manyStarts-1)
	}
}

// The same before there is an order: his visitor does not wait half an hour for a Mac.
func TestOrder_NoRoomForTheOrder(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.sql(`INSERT INTO build_gateway_files (key, build_id, place, workspace_id, bytes, touched_at) VALUES ('k', 'b', 'source', $1, 1::bigint << 40, now())`, maker)
	e.round()
	e.ended(d, NoRoom)
}

// An app may be built with a version of Xcode that no trusted Mac has. Its order would wait
// for such a Mac, with the only place for a demo. So all demos run on the same one.
func TestOrder_TheMakerDoesNotChooseTheMachine(t *testing.T) {
	e := newEnv(t)
	b := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator"))
	e.sql(`UPDATE build_gateway_builds SET record = jsonb_set(record, '{xcode_version}', '"27.3"') WHERE id = $1`, b.ID)
	if b, err := e.builds.Get(bg, maker, b.ID); err != nil || b.XcodeVersion != "27.3" {
		t.Fatalf("%+v %v", b, err)
	}
	l, err := e.pod().CreateLink(bg, by(maker, "maker"), b.ID, "", "", OwnLimits{})
	if err != nil {
		t.Fatal(err)
	}
	_, reference, _ := strings.Cut(l.URL, "#")
	d := e.start(reference)
	e.round()
	if order, err := e.builds.Get(bg, maker, e.order(d.ID)); err != nil || order.XcodeVersion != xcode.Latest {
		t.Errorf("the order wants Xcode %s, %v", order.XcodeVersion, err)
	}
}

// A pod is stopped while it sends the order. The next one sends the same again.
func TestOrder_GoesOnAfterAStop(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	c, ok, err := e.pod().claim(bg)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := e.pod().submit(bg, c); err != nil {
		t.Fatal(err)
	}
	order, key := e.order(d.ID), e.deviceKey(d.ID)
	e.round()
	if b, _ := e.builds.Get(bg, maker, order); b.Status != builds.StatusAwaitingSource {
		t.Fatalf("another pod did not wait: %s", b.Status)
	}
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second'`)
	e.round()
	b, err := e.builds.Get(bg, maker, order)
	if err != nil || b.Status != builds.StatusDispatched || e.order(d.ID) != order || e.deviceKey(d.ID) != key {
		t.Errorf("%s, order %s, was %s, %v", b.Status, e.order(d.ID), order, err)
	}
}

func TestOrder_TriesAgainAndGivesUp(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	d := e.start(reference)
	e.files.Fail(errors.New("the store is away"))
	e.round()
	if st := e.state(d); st.State != Waiting {
		t.Fatalf("%+v", st)
	}
	e.files.Fail(nil)
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second'`)
	e.round()
	if b, _ := e.builds.Get(bg, maker, e.order(d.ID)); b.Status != builds.StatusDispatched {
		t.Fatalf("%s", b.Status)
	}
	if err := e.pod().end(bg, d.ID, Left); err != nil {
		t.Fatal(err)
	}
	e.mac(e.order(d.ID), builds.StatusCancelled)
	e.round()

	// The app is gone: that does not get better.
	d = e.start(reference)
	if err := e.files.DeletePrefix(bg, "builds/"+l.BuildID); err != nil {
		t.Fatal(err)
	}
	e.round()
	e.ended(d, StartFailed)
}

// A demo that ends while its order still waits for the source, because a pod was stopped: the
// order goes, or it would keep the one place of all demos until nobody waits for the source.
func TestOrder_EndsWithoutItsSource(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	c, _, err := e.pod().claim(bg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pod().submit(bg, c); err != nil {
		t.Fatal(err)
	}
	if err := e.pod().end(bg, d.ID, Left); err != nil {
		t.Fatal(err)
	}
	e.round()
	e.round()
	if b, err := e.builds.Get(bg, maker, e.order(d.ID)); err != nil || !b.Status.Terminal() {
		t.Errorf("the order is %s, %v", b.Status, err)
	}
	if !one[bool](e, `SELECT order_done FROM build_gateway_demos`) {
		t.Error("the order still has the place of the next one")
	}
}

// A demo that ends in the moment in which its order is made leaves no order behind.
func TestOrder_ForADemoThatHasJustEnded(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	c, _, err := e.pod().claim(bg)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.pod().end(bg, d.ID, Left); err != nil {
		t.Fatal(err)
	}
	if id, err := e.pod().submit(bg, c); id != "" || err != nil {
		t.Fatalf("%q %v", id, err)
	}
	list, err := e.builds.List(bg, builds.ListFilter{WorkspaceID: maker})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range list {
		if !b.Status.Terminal() {
			t.Errorf("build %s is %s", b.ID, b.Status)
		}
	}
	e.round()
	if one[bool](e, `SELECT order_done FROM build_gateway_demos`) {
		t.Error("done while another pod may still make the order")
	}
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second'`)
	e.round()
	if !one[bool](e, `SELECT order_done FROM build_gateway_demos`) {
		t.Error("not done")
	}
}

// How long a start can take comes from the last ten, but for the longest of them. Until there are
// ten nobody hears less than what a new machine takes. The time in which builds of others went first
// is not in it: that is different each time.
func TestHowLongAStartCanTake(t *testing.T) {
	e := newEnv(t)
	e.limits = Limits{OpenPerSpace: 100}
	_, r := e.link(maker)
	d := e.start(r)
	n := 0
	started := func(seconds ...int) {
		for _, s := range seconds {
			n++
			e.sql(`INSERT INTO build_gateway_demos (id, link_id, workspace_id, person, viewer_key_sha256, status, order_done, ordered_at, begun_at, picture_at)
SELECT 'old' || $1::int, link_id, workspace_id, person, '', 'ended', TRUE, now() - interval '1 hour', p - make_interval(secs => $2), p
  FROM (SELECT *, now() - interval '1 day' + $1::int * interval '1 minute' AS p FROM build_gateway_demos WHERE id = $3) d`, n, s, d.ID)
		}
	}
	for _, c := range []struct {
		starts []int
		want   int
	}{
		{nil, 240},
		{[]int{60, 60, 60}, 240}, // the image was prepared: too few to say so
		{[]int{400}, 400},        // longer than we thought is true at once
		{[]int{61, 62, 63, 64, 65}, 400},
		{[]int{66}, 66},                   // ten, and the 400 is the longest of them
		{[]int{500, 450}, 450},            // and now it is not any more
		{slices.Repeat([]int{70}, 9), 70}, // what was before the last ten is forgotten
	} {
		started(c.starts...)
		if got := e.state(d).UpTo; got != c.want {
			t.Errorf("after %d starts, the last ones %v: up to %d s, want %d", n, c.starts, got, c.want)
		}
	}
	e.running(d)
	if got := e.state(d).UpTo; got != 0 {
		t.Errorf("it runs, and he hears that the start can take %d s", got)
	}
}

func TestTidy(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	if err := e.pod().end(bg, d.ID, Left); err != nil {
		t.Fatal(err)
	}
	e.round()
	if n := one[int](e, `SELECT count(*) FROM build_gateway_demos`); n != 1 {
		t.Error("deleted too early")
	}
	e.sql(`UPDATE build_gateway_demos SET ended_at = ended_at - interval '91 days'`)
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = now() - interval '91 days'`)
	e.round()
	if n := one[int](e, `SELECT (SELECT count(*) FROM build_gateway_demos) + (SELECT count(*) FROM build_gateway_demo_links)`); n != 0 {
		t.Error("kept for longer than 90 days")
	}
}

// Several pods start at the same time, and no table is there yet.
func TestEnsureSchema_ManyAtOnce(t *testing.T) {
	e := newEnv(t)
	for range 10 {
		e.sql(`DROP TABLE build_gateway_demo_gaps, build_gateway_demos, build_gateway_demo_link_apps, build_gateway_demo_links`)
		var wg sync.WaitGroup
		for range 5 {
			s := e.pod()
			wg.Go(func() {
				if err := s.EnsureSchema(bg); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
}
