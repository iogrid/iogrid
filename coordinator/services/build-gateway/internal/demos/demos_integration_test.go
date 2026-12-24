//go:build integration

package demos

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/xcode"
)

// The whole way: a link, a visitor, his order, the machine, the picture, the end.
func TestDemo_WholeWay(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	if l.App != "Shop" || l.StartsLeft != 20 || l.ExpiresAt.Sub(l.CreatedAt) != 7*24*time.Hour {
		t.Fatalf("%+v", l)
	}
	d := e.start(reference)
	if d.State.State != Waiting || d.Place != 1 || d.Machine || d.App != "Shop" || d.Typical != 0 {
		t.Fatalf("%+v", d)
	}
	e.round()
	order := e.order(d.ID)
	b, err := e.builds.Get(bg, maker, order)
	if err != nil {
		t.Fatal(err)
	}
	if b.BuildCommand != "bash demo/run.sh" || b.Source != builds.SourceUpload || !b.NeedsVM || !b.NeedsTrustedMac() || !b.HasSecrets || b.DemoID != d.ID ||
		b.TimeoutSecs != 27*60 || len(b.ArtifactPaths) != 0 || b.EnvVars["DEMO_URL"] != "wss://builds.example/v1/demos/"+d.ID+"/device" || b.EnvVars["DEMO_APP"] != "app/app.zip" {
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
	epoch := e.running(d)
	later := 1 // a build that came later: he has his Mac already
	e.macs.SetState(order, workloadclient.State{Status: "running", StartedAt: time.Now(), BuildsBefore: &later, BuildsBeforeNext: &later})
	e.round()
	if st := e.state(d); st.State != Running || st.Left < 590 || st.Left > 600 || st.Machine || st.Builds != nil {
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
	if left := one[int](e, `SELECT starts_left FROM build_gateway_demo_links WHERE id = $1`, l.ID); left != 19 {
		t.Errorf("%d starts left, want 19", left)
	}
}

func TestLink_OnlyForAnAppOfTheSimulator(t *testing.T) {
	e := newEnv(t)
	app := appZip("iPhoneSimulator")
	make := func(b *builds.Build, artifact string) error {
		_, err := e.pod().CreateLink(bg, maker, "maker", b.ID, artifact)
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
	if _, err := e.pod().CreateLink(bg, other, "x", two.ID, "b.app.zip"); err == nil || !strings.Contains(err.Error(), "not found") {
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
	if _, err := s.CreateLink(short, maker, "maker", b.ID, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a link while another archive is read: %v", err)
	}
	<-s.reads
	for range 2 {
		if _, err := s.CreateLink(bg, maker, "maker", b.ID, ""); err != nil {
			t.Fatal(err)
		}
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

func TestStart_LimitOfADay(t *testing.T) {
	e := newEnv(t)
	e.limits = Limits{DayPerSpace: 3}
	_, reference := e.link(maker)
	again := func() error {
		d, err := e.pod().Start(bg, reference)
		if err == nil {
			err = e.pod().end(bg, d.ID, EndedByVisitor)
		}
		return err
	}
	if err := errors.Join(again(), again(), again()); err != nil {
		t.Fatal(err)
	}
	refused(t, "a fourth of one workspace", again(), ErrWorkspace)
	e.sql(`UPDATE build_gateway_demos SET created_at = created_at - interval '25 hours'`)
	if err := again(); err != nil {
		t.Errorf("a day later: %v", err)
	}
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
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second' WHERE id = $1`, demos[1].ID)
	if a, b := e.state(demos[1]).Place, e.state(demos[2]).Place; a != 3 || b != 2 {
		t.Errorf("the one that was refused has place %d and the other one %d, want 3 and 2", a, b)
	}
	e.sql(`UPDATE build_gateway_demos SET claimed_until = '-infinity' WHERE id = $1`, demos[1].ID)
	// The first one goes. Its order still has the Mac, so the next one waits for that.
	if err := e.pod().end(bg, demos[0].ID, Left); err != nil {
		t.Fatal(err)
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

// Every way in which a demo ends without demo-gateway, and what happens to its order and
// to the start of the link.
func TestEnds(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(e *env, d *Started)
		want Reason
		left int // starts of 20
	}{
		{"he never came", func(e *env, d *Started) { e.ago(d.ID, 31*time.Second) }, Left, 19},
		{"he left with an order", func(e *env, d *Started) { e.round(); e.ago(d.ID, 31*time.Second) }, Left, 19},
		{"nobody took the order", func(e *env, d *Started) {
			e.round()
			e.ago(d.ID, 31*time.Minute)
			e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
		}, NoMachine, 20},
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
		{"nobody ended it in time", func(e *env, d *Started) {
			epoch := e.running(d)
			e.ago(d.ID, 11*time.Minute)
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Viewer: true, Device: true, Picture: true})
		}, TimeOver, 19},
		{"switched off", func(e *env, d *Started) { e.running(d); e.off = true }, SwitchedOff, 19},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			_, reference := e.link(maker)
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
	if v := e.builds.Views(bg, b)[0]; v.ExpiresAt == nil || !v.ExpiresAt.Equal(l.ExpiresAt) {
		t.Errorf("the maker reads %v, want %v", v.ExpiresAt, l.ExpiresAt)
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
	_, err := e.pod().CreateLink(bg, maker, "maker", l.BuildID, "")
	refused(t, "a link to an app that is gone", err, ErrAppGone)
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
	if !first.Mine || first.Epoch != 1 || first.LeaseSeconds != 30 || first.IdleSeconds != 120 || first.RunSeconds != 600 || first.AwaySeconds != 30 {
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
	refused(t, "the old pod wakes up", ask(HoldRequest{Relay: "a:1", Epoch: 1, End: EndedByVisitor}), ErrLost)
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
	for range s.limits.Calls {
		s.calls <- struct{}{}
	}
	short, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	defer cancel()
	unknown, _ := newKey()
	_, err := s.Hold(short, d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(unknown)})
	refused(t, "a key while all places are taken", err, ErrBusy)
	if _, err := s.Hold(bg, d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Viewer: true}); err != nil {
		t.Errorf("a renewal: %v", err)
	}
	<-s.calls
	for range 2 * s.limits.Calls { // each gives its place back
		if _, err := s.Hold(bg, d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(unknown)}); !errors.Is(err, ErrNoDemo) {
			t.Fatal(err)
		}
	}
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
	if e.order(second.ID) == "" {
		t.Error("the demo of another customer still waits")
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
	if left := one[int](e, `SELECT starts_left FROM build_gateway_demo_links`); left != 19 {
		t.Errorf("%d starts left, want 19", left)
	}
}

// The same before there is an order: his visitor does not wait half an hour for a Mac.
func TestOrder_NoRoomForTheOrder(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.sql(`INSERT INTO build_gateway_files (key, build_id, place, workspace_id, bytes, touched_at) VALUES ('k', 'b', 'source', $1, 1::bigint << 40, now())`, maker)
	e.round()
	e.ended(d, StartFailed)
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
	l, err := e.pod().CreateLink(bg, maker, "maker", b.ID, "")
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

// The time that the page tells is measured: the middle of the last starts, or nothing. The
// time in which builds of others went first is not in it: that is different each time.
func TestTypicalStart(t *testing.T) {
	e := newEnv(t)
	e.limits = Limits{OpenPerSpace: 100}
	for _, secs := range []int{100, 300, 200} {
		_, r := e.link(maker)
		d := e.start(r)
		e.sql(`UPDATE build_gateway_demos SET ordered_at = now() - interval '1 hour', begun_at = now() - make_interval(secs => $2), picture_at = now(), status = 'ended', order_done = TRUE WHERE id = $1`, d.ID, secs)
	}
	_, r := e.link(maker)
	if d := e.start(r); d.Typical != 200 || d.OfStarts != 3 {
		t.Errorf("%+v", d)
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
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = expires_at - interval '98 days'`)
	e.round()
	if n := one[int](e, `SELECT (SELECT count(*) FROM build_gateway_demos) + (SELECT count(*) FROM build_gateway_demo_links)`); n != 0 {
		t.Error("kept for longer than 90 days")
	}
}

// Several pods start at the same time, and no table is there yet.
func TestEnsureSchema_ManyAtOnce(t *testing.T) {
	e := newEnv(t)
	for range 10 {
		e.sql(`DROP TABLE build_gateway_demos, build_gateway_demo_links`)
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
