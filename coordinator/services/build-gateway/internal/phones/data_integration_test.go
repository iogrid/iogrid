//go:build integration

package phones

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// opened is a phone whose machine has begun, at the first or the next opening.
func (e *env) opened(p *Phone, base string, c Choice) *machine {
	e.t.Helper()
	d, fresh, err := e.pod().Open(bg, ours, p.ID, c)
	if err != nil || !fresh {
		e.t.Fatalf("fresh %v, %v", fresh, err)
	}
	m := e.machine(base, d)
	e.eventually("the source of the order", func() bool { // no Mac gets an order without one
		return one[bool](e, `SELECT ordered_at IS NOT NULL FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	e.mac(m.order, builds.StatusRunning)
	m.begin().must(e.t, "begin", 200, "")
	return m
}

func (e *env) pause(p *Phone) {
	e.t.Helper()
	if err := e.pod().Pause(bg, ours, p.ID); err != nil {
		e.t.Fatal(err)
	}
}

// closed is a whole opening that has saved this.
func (e *env) closed(p *Phone, base, content string) {
	e.t.Helper()
	m := e.opened(p, base, Choice{})
	m.save(1, content).must(e.t, "save", 200, "")
	e.pause(p)
	m.done(1, "").must(e.t, "done", 204, "")
	m.gone()
}

// cancelled says whether the order of the phone was ended. A Mac that has it is told to stop, and says itself when it has. As long as the
// source is on its way no Mac has it, and it is over at once.
func (m *machine) cancelled() bool {
	m.e.t.Helper()
	if err := m.e.demos().Round(bg); err != nil {
		m.e.t.Fatal(err)
	}
	b, err := m.e.builds.Get(bg, ours, m.order)
	if err != nil {
		m.e.t.Fatal(err)
	}
	return b.Status == builds.StatusCancelled || strings.HasPrefix(b.StatusNote, "cancel requested")
}

func (e *env) current(p *Phone) string {
	e.t.Helper()
	return one[string](e, `SELECT f.place FROM build_gateway_phones p JOIN build_gateway_phone_files f ON f.phone_id = p.id AND f.version = p.version WHERE p.id = $1`, p.ID)
}

// stored is what the store has of a phone, and each of them has its row.
func (e *env) stored(p *Phone, want int) {
	e.t.Helper()
	keys := e.data.Keys("phones/" + p.ID + "/")
	if rows := one[int](e, `SELECT count(*)::int FROM build_gateway_phone_files WHERE phone_id = $1`, p.ID); len(keys) != want || rows != want {
		e.t.Errorf("%d files and %d rows, want %d", len(keys), rows, want)
	}
}

// He closes his phone, opens it on another Mac, and everything is there.
func TestData_IsThereAgain(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	if !p.Keeps || p.Data != nil {
		t.Fatalf("a new phone: %+v", p)
	}
	m := e.opened(p, base, Choice{})
	if got := m.fetch(); got.code() != "no_data" {
		t.Errorf("the first opening fetches %d %s", got.status, got.body)
	}
	m.save(1, "my notes").must(t, "save", 200, "")
	if now := e.get(p); now.State != Running || now.Data == nil || now.Data.Version != 1 || now.Data.Bytes != 8 || time.Since(now.Data.SavedAt) > time.Minute || now.Before != nil {
		t.Errorf("saved while it runs: %+v", now)
	}

	e.pause(p)
	now := e.get(p)
	if now.State != Saving || now.Opening != nil || now.Trouble != "" || now.SavesUntil == nil || time.Until(*now.SavesUntil) < 9*time.Minute || time.Until(*now.SavesUntil) > 10*time.Minute {
		t.Fatalf("while it is saved: %+v", now)
	}
	if m.cancelled() {
		t.Fatal("its machine is taken away before it has saved")
	}
	_, _, err := e.pod().Open(bg, ours, p.ID, Choice{})
	refused(t, "open while it is saved", err, demos.ErrSaving)
	m.save(2, "my notes, and one more").must(t, "the last save", 200, "")
	m.done(2, "").must(t, "done", 204, "")
	if now := e.get(p); now.State != Paused || now.Trouble != "" || now.Data.Version != 2 || now.Before.Version != 1 || now.SavesUntil != nil || now.Last.Reason != demos.Paused {
		t.Errorf("saved: %+v", now)
	}
	if !m.cancelled() {
		t.Error("the machine goes on although all is saved")
	}
	m.gone()

	next := e.opened(p, base, Choice{})
	got := next.fetch().must(t, "fetch", 200, "")
	if got.body != "my notes, and one more" || got.header.Get("Cache-Control") != "no-store" {
		t.Errorf("he finds %q, %v", got.body, got.header)
	}

	// Nothing of it lies in the store or in the database as it is, and neither does a key.
	for _, place := range e.data.Keys("") {
		f, _, _ := e.data.Open(bg, place)
		b, _ := io.ReadAll(f)
		if strings.Contains(string(b), "notes") {
			t.Errorf("%s has it in the clear", place)
		}
	}
	for _, secret := range []string{m.key, m.own, next.key} {
		for _, table := range []string{"build_gateway_phones", "build_gateway_phone_openings", "build_gateway_phone_files", "build_gateway_demos", "build_gateway_builds"} {
			if one[bool](e, `SELECT EXISTS (SELECT 1 FROM `+table+` t WHERE t::text LIKE '%' || $1 || '%')`, secret) {
				t.Errorf("%s has a key", table)
			}
		}
	}
	if m.key == next.key || len(m.key) != 43 {
		t.Error("two openings have the same key")
	}
}

// Its Mac vanishes. Whatever was saved until then is there, and the page can say what is lost.
func TestData_TheMacVanishes(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	m.save(1, "until five minutes ago").must(t, "save", 200, "")

	// The order ends without a word of the machine.
	e.pause(p)
	m.gone()
	now := e.get(p)
	if now.State != Paused || now.Trouble != cutOff || now.Data.Version != 1 {
		t.Fatalf("the Mac is gone: %+v", now)
	}

	// The order does not end either: nobody waits longer than ten minutes.
	m = e.opened(p, base, Choice{})
	if e.get(p).Trouble != "" {
		t.Error("the page still speaks of the opening before")
	}
	e.pause(p)
	if m.cancelled() {
		t.Error("the machine is taken away at once")
	}
	e.sql(`UPDATE build_gateway_demos SET ended_at = now() - interval '9 minutes 50 seconds' WHERE id = $1`, m.demo.ID)
	if now := e.get(p); now.State != Saving || m.cancelled() {
		t.Errorf("after 9:50 minutes: %+v", now)
	}
	e.sql(`UPDATE build_gateway_demos SET ended_at = now() - interval '10 minutes 1 second' WHERE id = $1`, m.demo.ID)
	if now := e.get(p); now.State != Paused || now.Trouble != cutOff || !m.cancelled() {
		t.Errorf("after ten minutes: %+v", now)
	}
	// It comes back all the same, and nobody has opened the phone since: that counts.
	m.save(1, "it was only slow").must(t, "a late save", 200, "")

	// He does not want to wait: he opens it as it was, and what the old machine still says counts no more.
	old := e.opened(p, base, Choice{})
	e.pause(p)
	_, _, err := e.pod().Open(bg, ours, p.ID, Choice{})
	refused(t, "without a word", err, demos.ErrSaving)
	next := e.opened(p, base, Choice{Now: true})
	if !old.cancelled() {
		t.Error("the old machine goes on")
	}
	old.save(1, "too late").must(t, "the old machine saves", 409, "not_newest")
	old.done(0, "").must(t, "the old machine is done", 409, "not_newest")
	if got := next.fetch(); got.body != "it was only slow" {
		t.Errorf("he finds %q", got.body)
	}
	if now := e.get(p); now.State != Running || now.Data.Version != 2 {
		t.Errorf("%+v", now)
	}
}

// between does something before each look that the service takes beside the one at the phones.
type between struct {
	*demos.Service
	look func()
}

type looks struct {
	demos.Reader
	look func()
}

func (b between) AppsOf(ctx context.Context, q demos.Reader, links []string) (map[string][]demos.OwnedApp, error) {
	return b.Service.AppsOf(ctx, looks{q, b.look}, links)
}

func (b between) StandOf(ctx context.Context, q demos.Reader, ids []string) (map[string]demos.Stand, error) {
	return b.Service.StandOf(ctx, looks{q, b.look}, ids)
}

func (l looks) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	l.look()
	return l.Reader.Query(ctx, sql, args...)
}

func (l looks) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	l.look()
	return l.Reader.QueryRow(ctx, sql, args...)
}

// His machine saves and says that it is done just while somebody looks at the phone, between any two of the looks that this takes. He
// sees the phone as it was before that or as it is afterwards, and is never told that something is lost.
func TestData_SeenAtOneMoment(t *testing.T) {
	for what, c := range map[string]struct {
		before, during func(e *env, p *Phone, m *machine)
		is             State
	}{
		"the last save is over": {
			before: func(e *env, p *Phone, m *machine) { e.pause(p); m.save(2, "the end").must(e.t, "save", 200, "") },
			during: func(e *env, _ *Phone, m *machine) { m.done(2, "").must(e.t, "done", 204, "") },
			is:     Saving,
		},
		"it saves and is over": {
			before: func(e *env, p *Phone, _ *machine) { e.pause(p) },
			during: func(e *env, _ *Phone, m *machine) {
				m.save(2, "the end").must(e.t, "save", 200, "")
				m.done(2, "").must(e.t, "done", 204, "")
			},
			is: Saving,
		},
		"he pauses it, and it is over": {
			before: func(*env, *Phone, *machine) {},
			during: func(e *env, p *Phone, m *machine) {
				e.pause(p)
				m.save(2, "the end").must(e.t, "save", 200, "")
				m.done(2, "").must(e.t, "done", 204, "")
			},
			is: Running,
		},
	} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t)
			base := e.serve(e.pod())
			for at, all := 1, 1; at <= all; at++ {
				p := e.android()
				m := e.opened(p, base, Choice{})
				m.save(1, "until then").must(t, "save", 200, "")
				c.before(e, p, m)
				want := e.get(p)
				n := 0
				s := e.podWith(between{e.demos(), func() {
					if n++; n == at {
						c.during(e, p, m)
					}
				}}, secret)
				saw, err := s.Get(bg, ours, p.ID)
				if err != nil {
					t.Fatal(err)
				}
				if saw.State != c.is || saw.Trouble != "" || saw.Last != nil && saw.State == Running || *saw.Data != *want.Data {
					t.Errorf("look %d: %s, trouble %q, ended %+v, saved is %+v and not %+v", at, saw.State, saw.Trouble, saw.Last, saw.Data, want.Data)
				}
				if now := e.get(p); now.State != Paused || now.Trouble != "" || now.Data.Version != 2 {
					t.Errorf("look %d, afterwards: %s, trouble %q, saved is %+v", at, now.State, now.Trouble, now.Data)
				}
				m.gone()
				all = n
			}
		})
	}
}

// He pauses his phone while its Mac has no line. Nobody knows whether that still saves: he hears so, waits for nothing that he
// pays for, and may go on elsewhere. When the Mac comes back in time, what it has counts.
func TestData_PausedWhileTheMacHasNoLine(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	p := e.android()
	// shut pauses the phone, minutes after its line broke. 0: it has one.
	shut := func(minutes time.Duration) *machine {
		t.Helper()
		m := e.opened(p, base, Choice{})
		job, err := e.builds.Job(bg, m.order)
		if err != nil {
			t.Fatal(err)
		}
		a := e.hold(m.demo, demos.HoldRequest{As: demos.AsDevice, KeySHA256: hashOf(job.Secrets["DEMO_DEVICE_KEY"])})
		e.hold(m.demo, demos.HoldRequest{Epoch: a.Epoch, Viewer: true, Device: true, Picture: true, AgainSHA256: hashOf("again")})
		if minutes > 0 {
			e.hold(m.demo, demos.HoldRequest{Epoch: a.Epoch, Viewer: true, Gaps: []demos.Gap{{From: time.Now().Add(-minutes)}}})
		}
		e.pause(p)
		return m
	}
	free := func(m *machine) time.Duration {
		t.Helper()
		now := time.Now()
		away, err := e.demos().Away(bg, m.order, now.Add(-time.Hour), now.Add(8*time.Minute)) // it ends in eight minutes
		if err != nil {
			t.Fatal(err)
		}
		return away.Round(time.Minute)
	}

	m := shut(0)
	if now := e.get(p); now.State != Saving || now.Last.Away || free(m) != 0 {
		t.Errorf("with a line: %+v %+v, %s cost nothing", now, now.Last, free(m))
	}
	m.done(0, "").must(t, "done", 204, "")
	m.gone()

	m = shut(3 * time.Minute)
	now := e.get(p)
	if now.State != Saving || now.Last.Reason != demos.Paused || !now.Last.Away || m.cancelled() {
		t.Errorf("%+v %+v", now, now.Last)
	}
	if free(m) != 11*time.Minute {
		t.Errorf("%s cost nothing, want the three before the end and the eight after it", free(m))
	}
	m.save(1, "it came back").must(t, "save", 200, "")
	m.done(1, "").must(t, "done", 204, "")
	m.gone()
	if now := e.get(p); now.State != Paused || now.Trouble != "" || now.Data.Version != 1 {
		t.Errorf("after it came back: %+v", now)
	}
}

// Its Mac was away for so long that workloads-svc took the order back, or says itself that it has lost the machine. Then nobody
// saves any more, and nobody waits. As long as workloads-svc does not answer, nobody knows it.
func TestData_NoMacHasTheOrder(t *testing.T) {
	for _, paused := range []bool{false, true} {
		t.Run(fmt.Sprintf("paused before %v", paused), func(t *testing.T) {
			e := newEnv(t)
			base := e.serve(e.pod())
			p := e.android()
			m := e.opened(p, base, Choice{})
			m.save(1, "until then").must(t, "save", 200, "")
			e.sql(`UPDATE build_gateway_demos SET device_at = now() WHERE id = $1`, m.demo.ID)
			why := demos.DeviceLost
			if paused {
				why = demos.Paused
				e.pause(p)
			}
			e.macs.SetState(m.order, workloadclient.State{Status: string(builds.StatusQueued), GivenBack: 1, BuildsBefore: new(int)})
			e.macs.FailLookups(errors.New("away"))
			if m.cancelled() || m.cancelled() {
				t.Error("the machine is taken away, and nobody knows whether there is one")
			}
			e.macs.FailLookups(nil)
			if paused != m.cancelled() || !m.cancelled() { // the first round ends the visit, if nobody has
				t.Error("everybody waits for a Mac that does not have the phone")
			}
			m.gone()
			if now := e.get(p); now.State != Paused || now.Last.Reason != why || now.Trouble != cutOff || now.Data.Version != 1 {
				t.Errorf("%+v %+v", now, now.Last)
			}
		})
	}
}

// slow is a package that stops before its end until it is let go.
type slow struct {
	io.Reader
	reached, letGo chan struct{}
	once           sync.Once
}

func slowly(text string) *slow {
	return &slow{Reader: strings.NewReader(text), reached: make(chan struct{}), letGo: make(chan struct{})}
}

func (s *slow) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		s.once.Do(func() { close(s.reached) })
		<-s.letGo
	}
	return n, err
}

func in(number int64, text string) Incoming {
	return Incoming{Number: number, Recipe: "android-1", System: "34", Sum: hashOf(text), Size: int64(len(text))}
}

// While a save of the old machine is on its way, the phone is opened again: the old one must not win.
func TestData_AnOldMachineSavesWhileTheNextOneOpens(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	p := e.android()
	e.closed(p, base, "the state")
	old := e.opened(p, base, Choice{})
	e.pause(p)
	text := slowly("of the old machine")
	var late error
	var wait sync.WaitGroup
	s := e.pod()
	wait.Go(func() { _, late = s.Save(bg, p.ID, old.number, old.own, in(1, "of the old machine"), text) })
	<-text.reached
	next := e.opened(p, base, Choice{Now: true})
	next.save(1, "of the new machine").must(t, "the new machine saves", 200, "")
	close(text.letGo)
	wait.Wait()
	refused(t, "the old one", late, ErrNotNewest)
	e.pause(p)
	next.done(1, "").must(t, "done", 204, "")
	next.gone()
	if got := e.opened(p, base, Choice{}).fetch(); got.body != "of the new machine" {
		t.Errorf("he finds %q", got.body)
	}
	e.stored(p, 2)
}

// The same package comes twice at the same time: the first connection was given up by the machine, not yet by us.
func TestData_TheSameSaveTwiceAtATime(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	const text = "the same"
	first := slowly(text)
	var version int64
	var err error
	var wait sync.WaitGroup
	s := e.pod()
	wait.Go(func() { version, err = s.Save(bg, p.ID, 1, m.own, in(1, text), first) })
	<-first.reached
	if got := m.save(1, text).must(t, "again", 200, ""); got.field("version") != 1.0 {
		t.Errorf("again: %s", got.body)
	}
	close(first.letGo)
	wait.Wait()
	if err != nil || version != 1 {
		t.Errorf("the first one: %d, %v", version, err)
	}
	if n := one[int64](e, `SELECT versions FROM build_gateway_phones WHERE id = $1`, p.ID); n != 1 {
		t.Errorf("it counts %d times", n)
	}
	e.sql(`UPDATE build_gateway_phone_files SET touched_at = now() - interval '6 minutes'`)
	e.sweep()
	e.stored(p, 1)
}

// The keys of one phone, and what the store has of it, are nothing to another one.
func TestData_OfAnotherPhone(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	mine, other := e.android(), e.make(theirs, e.built(builds.PlatformAndroid, theirs), NewPhone{})
	e.closed(mine, base, "my notes")
	m := e.opened(mine, base, Choice{})
	d, _, err := e.pod().Open(bg, theirs, other.ID, Choice{})
	if err != nil {
		t.Fatal(err)
	}
	o := e.machine(base, d)
	o.own = strings.Repeat("B", 42) + "A"
	o.begin().must(t, "begin", 200, "")
	thief := *o
	thief.address = m.address
	thief.fetch().must(t, "another phone's key fetches", 401, "bad_key")
	thief.save(1, "changed").must(t, "another phone's key saves", 401, "bad_key")
	thief.done(0, "").must(t, "another phone's key ends", 401, "bad_key")
	thief.begin().must(t, "another phone's key begins", 401, "bad_key")

	// Whoever can write to the store, or to the rows of the files, still cannot give the notes to the other phone.
	o.save(1, "theirs!!").must(t, "save", 200, "")
	copyOf(t, e.data, e.current(mine), e.current(other))
	if err := e.pod().Pause(bg, theirs, other.ID); err != nil {
		t.Fatal(err)
	}
	o.done(1, "").must(t, "done", 204, "")
	o.gone()
	d, _, err = e.pod().Open(bg, theirs, other.ID, Choice{})
	if err != nil {
		t.Fatal(err)
	}
	o = e.machine(base, d)
	o.begin().must(t, "begin", 200, "")
	o.fetch().must(t, "with my file in its place", 404, "no_data")
}

func copyOf(t *testing.T, store *s3artifact.InMemory, from, to string) {
	t.Helper()
	f, _, err := store.Open(bg, from)
	if err == nil {
		err = store.Put(bg, to, "", f)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// change spoils a file in the store from one byte on.
func (e *env) change(place string, at int) {
	e.t.Helper()
	f, _, err := e.data.Open(bg, place)
	if err != nil {
		e.t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	b[at] ^= 1
	if err := e.data.Put(bg, place, "", strings.NewReader(string(b))); err != nil {
		e.t.Fatal(err)
	}
}

// What was saved last is damaged in the store. The phone does not start empty and does not start with half of it, nothing is
// overwritten, and its owner chooses.
func TestData_Damaged(t *testing.T) {
	long := strings.Repeat("0123456789abcdef", 3*pieceSize/16)
	for name, spoil := range map[string]func(*env, string){
		"at its begin": func(e *env, place string) { e.change(place, headBytes+3) },
		"at its end":   func(e *env, place string) { e.change(place, headBytes+3*(pieceSize+tagSize)-20) },
		"gone":         func(e *env, place string) { _ = e.data.DeletePrefix(bg, place) },
		"shorter":      func(e *env, place string) { _ = e.data.Put(bg, place, "", strings.NewReader("short")) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			base := e.serve(e.pod())
			p := e.android()
			e.closed(p, base, "the version before")
			e.closed(p, base, long)
			spoil(e, e.current(p))

			m := e.opened(p, base, Choice{})
			if got := m.fetch(); got.err == nil && got.code() != "no_data" {
				t.Fatalf("it comes as %d with %d bytes", got.status, len(got.body))
			}
			m.fetch().must(t, "again", 404, "no_data") // so the program stops
			e.pause(p)
			m.done(0, "").must(t, "done", 204, "")
			m.gone()
			now := e.get(p)
			if now.State != Paused || now.Trouble != unreadable || now.Data.Version != 2 || now.Before.Version != 1 {
				t.Fatalf("the page: %+v", now)
			}
			_, _, err := e.pod().Open(bg, ours, p.ID, Choice{})
			refused(t, "without a choice", err, ErrUnreadable)
			_, _, err = e.pod().Open(bg, ours, p.ID, Choice{Version: 7})
			refused(t, "a version that is not there", err, ErrNoVersion)
			if now := e.get(p); now.Data.Version != 2 || now.State != Paused {
				t.Errorf("a refusal has changed something: %+v", now)
			}

			// The same one again, for it may have been the store. It was not.
			m = e.opened(p, base, Choice{Version: 2})
			m.fetch()
			e.pause(p)
			m.done(0, unreadable).must(t, "done", 204, "")
			m.gone()

			m = e.opened(p, base, Choice{Version: 1})
			if got := m.fetch(); got.body != "the version before" {
				t.Errorf("he finds %q", got.body)
			}
			if now := e.get(p); now.Data.Version != 1 || now.Before.Version != 2 {
				t.Errorf("chosen: %+v", now)
			}
			e.pause(p)
			m.gone() // without a save
			e.sweep()
			e.closed(p, base, "going on")
			if now := e.get(p); now.Data.Version != 3 || now.Before.Version != 1 || now.Trouble != "" {
				t.Errorf("after the next save: %+v", now)
			}
		})
	}
}

// The store is away, full, or takes only a part. Nothing of the last state is touched, and the machine hears what to do.
func TestData_TheStoreDoesNotWork(t *testing.T) {
	e := newEnv(t)
	e.most = 4000
	base := e.serve(e.pod())
	p := e.android()
	e.closed(p, base, "the state")
	m := e.opened(p, base, Choice{})

	e.data.FailPuts(errors.New("host store.internal does not answer"))
	if got := m.save(1, "next").must(t, "the store is away", 507, "store_unavailable"); strings.Contains(got.body, "internal") {
		t.Errorf("it says %s", got.body)
	}
	e.data.FailPuts(s3artifact.ErrFull)
	m.save(1, "next").must(t, "its disk is full", 507, "store_full")
	e.data.FailPuts(nil)
	e.stored(p, 1)

	e.data.FailReads(0, errors.New("a cable"))
	m.fetch().must(t, "it cannot be fetched", 507, "store_unavailable")
	e.data.FailReads(0, nil)
	if e.get(p).Trouble != "" || m.fetch().body != "the state" {
		t.Error("a store that was away for a moment is taken for damaged data")
	}

	// Others have the room. A second try of the same machine needs no second place for it.
	row := `INSERT INTO build_gateway_phone_files (place, phone_id, workspace_id, bytes, version, recipe, platform_version, size, sha256, saved_at) VALUES ($1, $2, $3, $4, $5, '', '', 1, '', now())`
	mine := one[int64](e, `SELECT sum(bytes)::bigint FROM build_gateway_phone_files`)
	e.sql(row, "x", "another phone", theirs, 4000-mine-sealedSize(4), 1)
	e.sql(row, "y", p.ID, ours, 3000, nil)
	m.save(1, "12345").must(t, "a byte too much", 507, "store_full")
	m.save(1, "1234").must(t, "the last room", 200, "")
	m.save(2, "1").must(t, "no room", 507, "store_full")

	m.call("PUT", "/data", m.own, asPackage(2, "x"), strings.NewReader(strings.Repeat("x", 1001)), 1001).must(t, "too large", 413, "too_large")
}

// So much is kept for a workspace that it may open no phone before it has deleted one. What is saved is taken all the same.
func TestData_TooMuchKept(t *testing.T) {
	e := newEnv(t)
	e.most, e.places = 4000, 5
	base := e.serve(e.pod())
	p, second := e.android(), e.android()
	m := e.opened(p, base, Choice{})
	m.save(1, strings.Repeat("a", 990)).must(t, "save", 200, "")
	m.save(2, strings.Repeat("b", 990)).must(t, "save above the limit", 200, "")
	_, _, err := e.pod().Open(bg, ours, second.ID, Choice{})
	refused(t, "another phone", err, ErrMuchKept)
	if now := e.get(second); now.State != Paused || now.Last != nil {
		t.Errorf("%+v", now)
	}
	if err := e.pod().Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	e.opened(second, base, Choice{})
}

// A customer who has filled his share opens no phone, although there is much room, and nobody else notices it.
func TestData_AShareForEachCustomer(t *testing.T) {
	e := newEnv(t)
	e.most, e.share, e.places = 8000, 1000, 5
	base := e.serve(e.pod())
	p, second := e.android(), e.android()
	m := e.opened(p, base, Choice{})
	m.save(1, strings.Repeat("a", 501)).must(t, "more than half of a share", 413, "too_large")
	m.save(1, strings.Repeat("a", 500)).must(t, "save", 200, "")
	m.save(2, strings.Repeat("b", 500)).must(t, "save", 200, "")
	_, _, err := e.pod().Open(bg, ours, second.ID, Choice{})
	refused(t, "another phone", err, ErrMuchKept)
	other := e.make(theirs, e.built(builds.PlatformAndroid, theirs), NewPhone{})
	if _, _, err := e.pod().Open(bg, theirs, other.ID, Choice{}); err != nil {
		t.Errorf("another customer: %v", err)
	}
}

// Three phones of a workspace are saved at a time, so that others get a place, too.
func TestData_ManySavesAtATime(t *testing.T) {
	e := newEnv(t)
	s := e.pod()
	base := e.serve(s)
	p := e.android()
	m := e.opened(p, base, Choice{})
	var wait sync.WaitGroup
	var all []*slow
	for i := range savesPerSpace {
		text := slowly("x")
		all = append(all, text)
		wait.Go(func() { _, _ = s.Save(bg, p.ID, 1, m.own, in(int64(i+1), "x"), text) })
		<-text.reached
	}
	if got := m.save(9, "y").must(t, "one more", 503, "busy"); got.header.Get("Retry-After") == "" {
		t.Error("it does not say when to come again")
	}
	for _, text := range all {
		close(text.letGo)
	}
	wait.Wait()
	m.save(9, "y").must(t, "with a place", 200, "")
}

// The sweeper takes what nobody needs, and nothing else.
func TestData_Sweep(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	for i, text := range []string{"one", "two", "three", "four"} {
		m.save(int64(i+1), text).must(t, text, 200, "")
	}
	e.stored(p, 4)
	e.data.FailDeletes(errors.New("not now"))
	if err := e.pod().Sweep(bg); err == nil {
		t.Error("a store that deletes nothing is no fault")
	}
	e.stored(p, 4)
	e.data.FailDeletes(nil)
	e.sweep()
	e.stored(p, 2)
	if now := e.get(p); now.Data.Version != 4 || now.Before.Version != 3 {
		t.Errorf("%+v", now)
	}

	// One that is on its way, and one that a stopped pod has left.
	touchEvery = time.Millisecond
	defer func() { touchEvery = 30 * time.Second }()
	text := slowly("five")
	var wait sync.WaitGroup
	var err error
	s := e.pod()
	wait.Go(func() { _, err = s.Save(bg, p.ID, 1, m.own, in(5, "five"), text) })
	<-text.reached
	e.sql(`UPDATE build_gateway_phone_files SET touched_at = now() - interval '6 minutes' WHERE version IS NULL`)
	e.eventually("it is touched", func() bool {
		return one[bool](e, `SELECT touched_at > now() - interval '1 minute' FROM build_gateway_phone_files WHERE version IS NULL`)
	})
	e.sweep()
	close(text.letGo)
	if wait.Wait(); err != nil {
		t.Errorf("a save during the sweep: %v", err)
	}
	e.sql(`INSERT INTO build_gateway_phone_files (place, phone_id, workspace_id, bytes, recipe, platform_version, size, sha256, touched_at)
VALUES ('phones/'||$1||'/left', $1, $2, 5, '', '', 5, '', now() - interval '4 minutes')`, p.ID, ours)
	if err := e.data.Put(bg, "phones/"+p.ID+"/left", "", strings.NewReader("left")); err != nil {
		t.Fatal(err)
	}
	e.sweep()
	e.stored(p, 3)
	e.sql(`UPDATE build_gateway_phone_files SET touched_at = now() - interval '6 minutes'`)
	e.sweep()
	e.stored(p, 2)
	if got := e.get(p); got.Data.Version != 5 {
		t.Errorf("%+v", got)
	}
}

// Sweeping and saving at the same time, by several pods: the version that counts is always there.
func TestData_SweepWhileItIsSaved(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	stop := make(chan struct{})
	var wait sync.WaitGroup
	for range 3 {
		pod := e.pod()
		wait.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := pod.sweepData(bg); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	const saves = 60
	for i := range int64(saves) {
		m.save(i+1, "state "+string(rune('a'+i%26))).must(t, "save", 200, "")
		if _, size, err := e.data.Open(bg, e.current(p)); err != nil || size != sealedSize(7) {
			t.Fatalf("after save %d the state of the phone is gone: %v", i+1, err)
		}
	}
	close(stop)
	wait.Wait()
	e.sweep()
	e.stored(p, 2)
}

// So long was a package on its way that the sweeper has taken it. It must not count, and must not stay in the store.
func TestData_SweptWhileItWasOnItsWay(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	text := slowly("late")
	var wait sync.WaitGroup
	var err error
	s := e.pod()
	wait.Go(func() { _, err = s.Save(bg, p.ID, 1, m.own, in(1, "late"), text) })
	<-text.reached
	e.sql(`UPDATE build_gateway_phone_files SET touched_at = now() - interval '6 minutes'`)
	e.sweep()
	close(text.letGo)
	wait.Wait()
	refused(t, "a package that was given up", err, ErrBrokeOff)
	e.stored(p, 0)
	if now := e.get(p); now.Data != nil {
		t.Errorf("%+v", now)
	}
	m.save(1, "late").must(t, "again", 200, "")
}

// A deleted phone can be brought back with all that its machine still saved. Afterwards nobody can read anything of it.
func TestData_OfADeletedPhone(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	m.save(1, "before").must(t, "save", 200, "")
	if err := e.pod().Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	if now := e.get(p); now.State != Deleted || now.SavesUntil != nil {
		t.Errorf("%+v", now)
	}
	m.save(2, "the end").must(t, "the last save", 200, "")
	back, err := e.pod().BringBack(bg, ours, p.ID)
	if err != nil || back.State != Saving || back.Data.Version != 2 {
		t.Fatalf("brought back: %+v, %v", back, err)
	}
	m.done(2, "").must(t, "done", 204, "")
	m.gone()

	m = e.opened(p, base, Choice{})
	if err := e.pod().Delete(bg, ours, p.ID); err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE build_gateway_phones SET deleted_at = now() - interval '7 days 1 second'`)
	m.save(1, "much too late").must(t, "after its seven days", 410, "phone_gone")
	m.fetch().must(t, "after its seven days", 410, "phone_gone")
	m.done(0, "").must(t, "after its seven days", 410, "phone_gone")
	e.stored(p, 2)
	e.sweep()
	e.stored(p, 0)
	for _, table := range []string{"build_gateway_phones", "build_gateway_phone_openings", "build_gateway_phone_files"} {
		if n := one[int](e, `SELECT count(*)::int FROM `+table); n != 0 {
			t.Errorf("%s still has %d rows", table, n)
		}
	}
	m.save(1, "much too late").must(t, "gone for good", 401, "bad_key")
	e.stored(p, 0)
}

// The owner of a workspace deletes his account. His phones go with it, whatever they are doing, and nobody can read their data
// from that moment on. Nobody else notices anything.
func TestData_OfAWorkspaceThatIsErased(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	open, closed, deleted, never := e.android(), e.android(), e.android(), e.android()
	e.closed(closed, base, "his")
	e.closed(deleted, base, "his, too")
	if err := e.pod().Delete(bg, ours, deleted.ID); err != nil {
		t.Fatal(err)
	}
	other := e.make(theirs, e.built(builds.PlatformAndroid, theirs), NewPhone{})
	d, _, err := e.pod().Open(bg, theirs, other.ID, Choice{})
	if err != nil {
		t.Fatal(err)
	}
	next := e.machine(base, d)
	next.begin().must(t, "begin", 200, "")
	next.save(1, "somebody else's").must(t, "save", 200, "")
	m := e.opened(open, base, Choice{})
	m.save(1, "his, and open").must(t, "save", 200, "")

	e.data.Fail(errors.New("the store is away")) // the keys do not wait for it
	for range 2 {
		if err := e.pod().EraseWorkspace(bg, ours); err != nil {
			t.Fatal(err)
		}
	}
	e.data.Fail(nil)
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phones WHERE workspace_id = $1`, ours); n != 0 {
		t.Errorf("%d of his phones are left, with their keys", n)
	}
	if all, err := e.pod().List(bg, ours); err != nil || len(all) != 0 {
		t.Errorf("%+v, %v", all, err)
	}
	if _, err := e.pod().BringBack(bg, ours, deleted.ID); !errors.Is(err, ErrNoPhone) {
		t.Errorf("brought back: %v", err)
	}
	if !m.cancelled() {
		t.Error("the machine goes on, and the Mac still has his data")
	}
	m.save(2, "the end").must(t, "a save after that", 401, "bad_key")
	m.fetch().must(t, "a fetch after that", 401, "bad_key")
	e.sweep()
	for _, p := range []*Phone{open, closed, deleted, never} {
		e.stored(p, 0)
	}
	e.stored(other, 1)
	next.save(2, "somebody else's, and more").must(t, "the save of somebody else", 200, "")
}

// The key is sealed with as a file has it, and what is typed from its copy opens the same: the proof of the runbook, 7.6.
func TestData_TheCopyOfTheKey(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	key := e.dataKey
	e.dataKey = key + "\n"
	p := e.android()
	e.closed(p, base, "sealed with the original")
	for _, c := range []struct {
		copied string
		fits   bool
	}{{key, true}, {" " + key + "\r\n", true}, {key[1:], false}, {strings.ToUpper(key), false}} {
		e.dataKey = c.copied
		if err := e.pod().Fits(bg); (err == nil) != c.fits {
			t.Errorf("%q: %v", c.copied, err)
		}
	}
	e.dataKey = key
	base = e.serve(e.pod())
	if got := e.opened(p, base, Choice{}).fetch(); got.body != "sealed with the original" {
		t.Errorf("he finds %q", got.body)
	}
}

// The setting for the keys is missing or another one, or the data of this platform is not kept any more: rather no phone
// than an empty one. A phone without any data opens as ever.
func TestData_NoPhoneStartsWithoutItsData(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p, empty := e.android(), e.android()
	e.closed(p, base, "my notes")
	for what, change := range map[string]func(*env){
		"no key":            func(e *env) { e.dataKey = "" },
		"another key":       func(e *env) { e.dataKey = "somebody has written another text here, by mistake" },
		"not for this kind": func(e *env) { e.kept = []string{builds.PlatformIOS} },
	} {
		other := *e
		change(&other)
		_, _, err := other.pod().Open(bg, ours, p.ID, Choice{})
		refused(t, what, err, ErrDataAway)
		if now := other.get(p); now.State != Paused || now.Data == nil || now.Keeps != (what == "another key") {
			t.Errorf("%s: %+v", what, now)
		}
	}
	if m := e.opened(p, base, Choice{}); m.number != 2 || m.fetch().body != "my notes" {
		t.Errorf("with the right key again: opening %d", m.number)
	}

	e.dataKey, e.places = "", 5
	d := e.open(empty)
	e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	e.round(d)
	if env, secrets := e.job(d); env["PHONE_DATA_URL"] != "" || secrets["PHONE_KEY"] != "" {
		t.Error("its machine is told to save")
	}
	m := &machine{e: e, own: ownKey, address: e.serve(e.pod()) + "/v1/phones/" + p.ID + "/openings/2"}
	m.fetch().must(t, "a machine of before", 503, "phones_unavailable")
}

func (e *env) job(d *demos.Started) (env, secrets map[string]string) {
	e.t.Helper()
	job, err := e.builds.Job(bg, one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID))
	if err != nil {
		e.t.Fatal(err)
	}
	return job.Env, job.Secrets
}

// At its start the service sees whether key and store are those of before.
func TestData_TheSettingsFit(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	fits := func(what string, want bool, change func(*env)) {
		t.Helper()
		other := *e
		change(&other)
		if err := other.pod().Fits(bg); (err == nil) != want {
			t.Errorf("%s: %v", what, err)
		}
	}
	same, key, store := func(*env) {}, func(e *env) { e.dataKey += "." }, func(e *env) { e.data = s3artifact.NewInMemory() }
	fits("nothing was ever saved", true, same)
	fits("another key before the first save", true, key)
	first, second := e.android(), e.android()
	e.closed(first, base, "one")
	e.closed(second, base, "two")
	fits("the same", true, same)
	fits("no data is kept", true, func(e *env) { e.dataKey = "" })
	fits("another key", false, key)
	fits("another store", false, store)
	fits("a store that is away", true, func(e *env) { e.data = s3artifact.NewInMemory(); e.data.Fail(errors.New("away")) })
	if err := e.data.DeletePrefix(bg, e.current(second)); err != nil {
		t.Fatal(err)
	}
	fits("one file is lost", true, same)
}

// A temporary phone, and the demo of a link, have nothing to do with all this.
func TestData_NotOfATemporaryPhone(t *testing.T) {
	for _, sent := range []bool{true, false} {
		t.Run(fmt.Sprintf("its source is there %v", sent), func(t *testing.T) {
			e := newEnv(t)
			p := e.make(ours, e.built(builds.PlatformAndroid, ours), NewPhone{Temporary: true})
			if p.Keeps {
				t.Error("it says that it keeps its data")
			}
			d := e.open(p)
			e.come(d)
			if !sent {
				e.files.FailPuts(errors.New("the store is away"))
			}
			_ = e.demos().Round(bg) // without a store it says so
			e.eventually("the order", func() bool {
				return one[bool](e, `SELECT CASE WHEN $2 THEN ordered_at IS NOT NULL ELSE order_id IS NOT NULL AND claimed_until < now() + interval '11 seconds' END FROM build_gateway_demos WHERE id = $1`, d.ID, sent)
			})
			e.files.FailPuts(nil)
			if env, secrets := e.job(d); env["PHONE_DATA_URL"] != "" || secrets["PHONE_KEY"] != "" || len(secrets) != 1 {
				t.Errorf("%v", env)
			}
			m := &machine{e: e, demo: d, order: one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID)}
			m.over()
			if !m.cancelled() {
				t.Error("its machine goes on")
			}
			b, err := e.builds.Get(bg, ours, m.order)
			if err != nil || (b.Status == builds.StatusCancelled) == sent {
				t.Errorf("%+v, %v", b, err)
			}
		})
	}
}

// What the machine says at its end is what the page tells the owner.
func TestData_Troubles(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	for _, why := range []string{"too_large", "not_sent", "not_packed", "other_system", ""} {
		m := e.opened(p, base, Choice{})
		m.save(1, "until then").must(t, "save", 200, "")
		e.pause(p)
		if now := e.get(p); now.State != Saving || now.Trouble != "" {
			t.Errorf("while it saves: %+v", now)
		}
		m.done(1, why).must(t, why, 204, "")
		m.done(1, why).must(t, why+" again", 204, "")
		m.done(1, "not_sent").must(t, "another word is too late", 204, "")
		m.save(2, "more").must(t, "a save after the end", 401, "bad_key")
		if now := e.get(p); now.State != Paused || now.Trouble != why {
			t.Errorf("%s: %+v", why, now)
		}
		m.gone()
	}
	m := e.opened(p, base, Choice{})
	for _, body := range []string{``, `{}`, `{"last_save":-1}`, `{"last_save":"1"}`, `{"last_save":0,"why":"tired"}`} {
		m.post("/done", m.own, body).must(t, body, 400, "invalid_body")
	}
	m.post("/done", m.own, `{"last_save":0,"a word of later":1}`).must(t, "a newer program", 204, "")
}

// Only a phone that does not start with what was saved last goes back to the version before. Any other would lose what is there.
func TestData_NoWayBackWithoutAReason(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	e.closed(p, base, "yesterday")
	e.closed(p, base, "today")
	now := e.get(p)
	for _, version := range []int64{now.Before.Version, 99, -1} {
		_, _, err := e.pod().Open(bg, ours, p.ID, Choice{Version: version})
		refused(t, itoa(int(version)), err, ErrNoVersion)
	}
	m := e.opened(p, base, Choice{Version: now.Data.Version})
	if got := m.fetch(); got.body != "today" {
		t.Errorf("he finds %q", got.body)
	}
}

// The visit is over before the machine has begun: there is nothing to save, so nobody waits, and it gets nothing.
func TestData_OverBeforeItBegan(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	e.closed(p, base, "the state")
	m := e.machine(base, e.open(p))
	e.mac(m.order, builds.StatusRunning)
	e.pause(p)
	if now := e.get(p); now.State != Paused || now.Trouble != "" {
		t.Errorf("%+v", now)
	}
	if !m.cancelled() {
		t.Error("the machine goes on")
	}
	m.begin().must(t, "begin", 401, "bad_key")
	m.fetch().must(t, "fetch", 401, "bad_key")
}

// Whatever ends the visit, the data is saved: an operator switches all phones off, the credit is used up, billing-svc is away
// for longer than we wait.
func TestData_EveryEndSaves(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	e.off = true
	if m.cancelled() {
		t.Error("switched off, and the machine is taken away before it has saved")
	}
	if now := e.get(p); now.State != Saving || now.Last.Reason != demos.SwitchedOff {
		t.Fatalf("%+v", now)
	}
	m.save(1, "the end").must(t, "save", 200, "")
	m.done(1, "").must(t, "done", 204, "")
	if !m.cancelled() {
		t.Error("the machine goes on")
	}
	m.gone()
	e.off = false

	for i, c := range []struct {
		why  demos.Reason
		away bool
	}{{demos.NoCredit, false}, {demos.Interrupted, true}} {
		m = e.opened(p, base, Choice{})
		// Two days have passed, and since then billing-svc says no, or nothing at all.
		e.sql(`
UPDATE build_gateway_builds SET record = jsonb_set(record, '{started_at}', to_jsonb(now() - interval '2 days')),
       credit = credit || jsonb_build_object('asked_at', now() - interval '2 days', 'no_answer_since', now() - interval '2 days')
 WHERE id = $1`, m.order)
		e.credit.Freeze(ours, !c.away)
		e.credit.Away(c.away)
		if m.cancelled() {
			t.Errorf("%s: the machine is taken away before it has saved", c.why)
		}
		if now := e.get(p); now.State != Saving || now.Last.Reason != c.why {
			t.Fatalf("%s: %+v, last %+v", c.why, now, now.Last)
		}
		// Nobody pays for a save ahead, and none is refused for that.
		m.save(1, "the end "+itoa(i)).must(t, "save", 200, "")
		m.done(1, "").must(t, "done", 204, "")
		if !m.cancelled() {
			t.Errorf("%s: the machine goes on", c.why)
		}
		e.credit.Freeze(ours, false)
		e.credit.Away(false)
		m.gone()
	}
}

// Against a real object store (scripts/with-s3.sh): its client reads on after some errors, and has its own word for the end.
func TestData_InARealStore(t *testing.T) {
	endpoint := os.Getenv("BUILD_GATEWAY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("BUILD_GATEWAY_TEST_S3_ENDPOINT is not set")
	}
	e := newEnv(t)
	store, err := s3artifact.NewS3(s3artifact.Config{
		Endpoint: endpoint, Region: "us-east-1", Bucket: "builds", PathStyle: true, AccessKeyID: "test", SecretAccessKey: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	e.real = store
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	raw := make([]byte, 20<<20+5) // so that it goes there in three parts
	_, _ = rand.Read(raw)
	large := string(raw)
	m.save(1, large).must(t, "save", 200, "")
	first := e.current(p)
	m.cut("/data", m.own, asPackage(2, large), raw, 9<<20)
	m.call("PUT", "/data", m.own, asPackage(2, large+"."), strings.NewReader(large), int64(len(large))).must(t, "another package", 400, "checksum_mismatch")
	m.save(2, "small").must(t, "save", 200, "")
	e.pause(p)
	m.done(2, "").must(t, "done", 204, "")
	m.gone()
	e.closed(p, base, large)
	if got := e.opened(p, base, Choice{}).fetch(); got.err != nil || got.body != large {
		t.Errorf("%d bytes come back, %v", len(got.body), got.err)
	}
	e.sweep()
	if _, _, err := store.Open(bg, first); !errors.Is(err, s3artifact.ErrNotFound) {
		t.Errorf("an old version is still there: %v", err)
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phone_files`); n != 2 {
		t.Errorf("%d versions", n)
	}
	if _, size, err := store.Open(bg, e.current(p)); err != nil || size != sealedSize(int64(len(large))) {
		t.Errorf("%d bytes, %v", size, err)
	}
}

// The key is lost for good. Until an operator does what the runbook says, with its very statements, no phone opens empty
// over what is there.
func TestData_TheKeyIsLost(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p, other := e.android(), e.android()
	e.closed(p, base, "nobody reads this again")
	e.closed(other, base, "nor this")
	e.dataKey = "another text of more than 32 characters"
	if err := e.pod().Fits(bg); err == nil {
		t.Error("the other key fits")
	}
	_, _, err := e.pod().Open(bg, ours, p.ID, Choice{})
	refused(t, "open with another key", err, ErrDataAway)

	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	const begins = "UPDATE build_gateway_phones SET version = 0"
	_, after, found := strings.Cut(string(text), "```sql\n"+begins)
	if !found {
		t.Fatalf("the runbook has no statement that begins with %q", begins)
	}
	block, _, _ := strings.Cut(begins+after, "```")
	for _, one := range strings.SplitAfter(strings.ReplaceAll(block, "<id of the phone>", p.ID), ";") {
		if one = strings.TrimSpace(one); one != "" {
			e.sql(one)
		}
	}
	m := e.opened(p, base, Choice{})
	m.fetch().must(t, "fetch", 404, "no_data")
	m.save(1, "a new beginning").must(t, "save", 200, "")
	e.pause(p)
	m.done(1, "").must(t, "done", 204, "")
	m.gone()
	e.sweep()
	e.stored(p, 1)
	_, _, err = e.pod().Open(bg, ours, other.ID, Choice{})
	refused(t, "the other phone", err, ErrDataAway)
	e.stored(other, 1)
}
