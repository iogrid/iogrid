//go:build integration

package phones

import (
	"errors"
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
)

// The database is an older one than the store: every file that it names was swept since, and the store has newer ones that
// it does not know. This is still the right store: its owners are asked, as the runbook says, and all others go on.
func TestData_TheDatabaseIsSetBack(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	e.closed(p, base, "yesterday, the first")
	e.closed(p, base, "yesterday, the last")
	if err := e.pod().Fits(bg); err != nil { // as at every start
		t.Fatal(err)
	}
	for _, table := range []string{"phones", "phone_openings", "phone_files"} {
		e.sql(`DROP TABLE IF EXISTS before_` + table)
		e.sql(`CREATE TABLE before_` + table + ` AS SELECT * FROM build_gateway_` + table)
		defer e.sql(`DROP TABLE IF EXISTS before_` + table)
	}
	for _, text := range []string{"today, the first", "today, the last"} {
		e.closed(p, base, text)
	}
	e.sweep()
	newest := e.current(p)
	for _, table := range []string{"phone_files", "phone_openings"} {
		e.sql(`DELETE FROM build_gateway_` + table)
		e.sql(`INSERT INTO build_gateway_` + table + ` SELECT * FROM before_` + table)
	}
	e.sql(`UPDATE build_gateway_phones p SET version = r.version, version_before = r.version_before, versions = r.versions, opening = r.opening, demo_id = r.demo_id FROM before_phones r WHERE r.id = p.id`)

	if err := e.pod().Fits(bg); err != nil {
		t.Errorf("a database that was set back is taken for another store, so no data is kept for anybody: %v", err)
	}
	other := *e
	other.data = s3artifact.NewInMemory()
	if err := other.pod().Fits(bg); err == nil {
		t.Error("another store fits")
	}
	m := e.opened(p, base, Choice{})
	m.fetch().must(t, "what was swept", 404, "no_data")
	e.pause(p)
	m.done(0, "").must(t, "done", 204, "")
	m.gone()
	_, _, err := e.pod().Open(bg, ours, p.ID, Choice{})
	refused(t, "its owner is asked", err, ErrUnreadable)

	// What the runbook says: no row names what he saved last, nothing deletes it, and the key in the row of the phone opens it.
	e.sweep()
	key, err := e.pod().wrap.open(p.ID, one[[]byte](e, `SELECT data_key FROM build_gateway_phones WHERE id = $1`, p.ID))
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := e.data.Open(bg, newest)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := opened(key, newest, f)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(plain); err != nil || string(got) != "today, the last" {
		t.Errorf("the store has %q, %v", got, err)
	}
}

// The data could not be read. The contract: nothing is overwritten until its owner has chosen, whatever the program says.
func TestData_NothingIsSavedOverWhatCannotBeRead(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	e.closed(p, base, "the good one")
	e.closed(p, base, "the damaged one")
	e.change(e.current(p), headBytes+3)
	m := e.opened(p, base, Choice{})
	m.fetch().must(t, "fetch", 404, "no_data")
	if got := m.save(1, "an empty phone"); got.status == 200 {
		t.Errorf("a machine that never got the data has saved over it: %s", got.body)
	}
	e.pause(p)
	m.done(0, "").must(t, "done", 204, "")
	m.gone()
	e.sweep()
	d, _, err := e.pod().Open(bg, ours, p.ID, Choice{Version: 1})
	if err != nil {
		t.Fatalf("the version before is gone for good: %v", err)
	}
	m = e.machine(base, d)
	m.begin().must(t, "begin", 200, "")
	if got := m.fetch(); got.body != "the good one" {
		t.Errorf("he finds %q", got.body)
	}
}

// The old machine says "done" in the moment in which its owner opens the phone without waiting for it.
func TestData_DoneWhileTheNextOneOpens(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	p := e.android()
	old := e.opened(p, base, Choice{})
	e.pause(p)
	s := e.pod()
	var opens, says error
	var wait sync.WaitGroup
	has := make(chan struct{})
	wait.Go(func() {
		says = e.demos().WithMachine(bg, old.demo.ID, func(tx pgx.Tx, m *demos.Machine) error {
			close(has)
			time.Sleep(500 * time.Millisecond) // so long the other one has to come as far as it can
			_, err := lookLocked(bg, tx, p.ID, old.number)
			return err
		})
	})
	<-has
	wait.Go(func() { _, _, opens = s.Open(bg, ours, p.ID, Choice{Now: true}) })
	wait.Wait()
	if err := errors.Join(opens, says); err != nil {
		t.Errorf("open: %v; done: %v", opens, says)
	}
}

// When the key is lost the runbook has every phone emptied before the restart: one with the old key among those that were saved
// last, and nothing is kept for anybody.
func TestData_TheKeyIsLostForAll(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p, other := e.android(), e.android()
	e.closed(p, base, "nobody reads this again")
	e.closed(other, base, "nor this")
	e.dataKey = "another text of more than 32 characters"
	const empty = `UPDATE build_gateway_phones SET version = 0, version_before = 0, data_key = NULL`
	e.sql(empty+` WHERE id = $1`, p.ID)
	if err := e.pod().Fits(bg); err == nil {
		t.Error("the runbook asks for more than is needed")
	}
	e.sql(empty)
	if err := e.pod().Fits(bg); err != nil {
		t.Errorf("all are empty: %v", err)
	}
}

// A Mac has to go, and the last save of its phone is cut at each step: by the Mac, or by the pod that takes it. The next Mac
// finds all of what was saved before or all of what was saved last, and nothing of the try is left in the store. When only the
// connection or the pod was gone, the Mac tries again, and nothing is lost.
func TestData_CutAtEachStepOfTheLastSave(t *testing.T) {
	before, last := strings.Repeat("five minutes ago ", 12_000), strings.Repeat("the last thing that he did ", 9_000)
	breaksOff := func(after int) func(*env, *machine) {
		return func(_ *env, m *machine) { m.cut("/data", m.own, asPackage(2, last), []byte(last), after) }
	}
	// The pod goes in the moment in which it writes this.
	stops := func(table, column string) func(*env, *machine) {
		return func(e *env, m *machine) {
			e.sql(`CREATE FUNCTION stops() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the pod is gone'; END $$`)
			defer e.sql(`DROP FUNCTION stops() CASCADE`)
			e.sql(`CREATE TRIGGER stops BEFORE UPDATE OF ` + column + ` ON build_gateway_` + table + ` FOR EACH ROW EXECUTE FUNCTION stops()`)
			if got := m.save(2, last); got.status < 500 {
				e.t.Fatalf("%d %s", got.status, got.body)
			}
			if e.onTheirWay() != 1 {
				e.t.Error("the file is not in the store, so this is an earlier step")
			}
		}
	}
	for _, step := range []struct {
		name   string
		cut    func(*env, *machine)
		counts bool
	}{
		{"before its first byte", func(*env, *machine) {}, false},
		{"in the middle", breaksOff(len(last) / 2), false},
		{"before its last byte", breaksOff(len(last) - 1), false},
		{"in the store, and no row says so", stops("phone_files", "version"), false},
		{"the phone does not know it", stops("phones", "version"), false},
		{"the opening does not know it", stops("phone_openings", "last_save"), false},
		{"it counts, and the answer is lost", func(e *env, m *machine) { m.save(2, last).must(e.t, "save", 200, "") }, true},
	} {
		for _, again := range []bool{false, true} {
			name := step.name + ", and the Mac is gone"
			if again {
				name = step.name + ", and the Mac tries again"
			}
			t.Run(name, func(t *testing.T) {
				e := newEnv(t)
				base := e.serve(e.pod())
				p := e.android()
				m := e.opened(p, base, Choice{})
				m.save(1, before).must(t, "save", 200, "")
				e.sql(`UPDATE build_gateway_demos SET status = 'ended', reason = 'moving', ended_at = now() WHERE id = $1`, m.demo.ID)
				step.cut(e, m)
				if now := e.get(p); now.State != Saving || m.cancelled() {
					t.Errorf("the Mac cannot try again: %+v", now)
				}
				want, trouble, files := before, cutOff, 1
				if step.counts || again {
					want, files = last, 2
				}
				if again {
					trouble = ""
					m.save(2, last).must(t, "again", 200, "")
					m.done(2, "").must(t, "done", 204, "")
				}
				m.gone()
				if now := e.get(p); now.State != Paused || now.Trouble != trouble {
					t.Errorf("%+v, want the trouble %q", now, trouble)
				}
				e.sql(`UPDATE build_gateway_phone_files SET touched_at = now() - interval '6 minutes'`)
				e.sweep()
				e.stored(p, files)
				if got := e.opened(p, base, Choice{}).fetch().must(t, "fetch", 200, ""); got.body != want {
					t.Errorf("he finds %d bytes that begin with %.20q, want %d with %.20q", len(got.body), got.body, len(want), want)
				}
			})
		}
	}
}

// One workspace has filled the store. Nobody else opens a phone in which all that he does would be lost.
func TestData_NoRoomForTheNextSave(t *testing.T) {
	e := newEnv(t)
	e.most, e.places = 4000, 5
	base := e.serve(e.pod())
	first, second := e.android(), e.android()
	other := e.make(theirs, e.built(builds.PlatformAndroid, theirs), NewPhone{})
	for _, p := range []*Phone{first, second} {
		m := e.opened(p, base, Choice{})
		m.save(1, strings.Repeat("a", 900)).must(t, "save", 200, "")
		m.save(2, strings.Repeat("b", 900)).must(t, "save", 200, "")
		e.pause(p)
		m.done(2, "").must(t, "done", 204, "")
		m.gone()
	}
	e.sql(`UPDATE build_gateway_phone_files SET bytes = 1000`)
	_, _, err := e.pod().Open(bg, theirs, other.ID, Choice{})
	refused(t, "no room for a single save", err, ErrStoreFull)
	if now, err := e.pod().Get(bg, theirs, other.ID); err != nil || now.State != Paused || now.Last != nil {
		t.Errorf("%+v, %v", now, err)
	}
	if err := e.pod().Delete(bg, ours, second.ID); err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE build_gateway_phones SET deleted_at = now() - interval '8 days' WHERE deleted_at IS NOT NULL`)
	e.sweep()
	if _, _, err := e.pod().Open(bg, theirs, other.ID, Choice{}); err != nil {
		t.Errorf("with room again: %v", err)
	}
}

// The way back in the runbook, with its very statements: what is open is saved before nothing is kept any more.
func TestData_TheWayBack(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	m := e.opened(p, base, Choice{})
	m.save(1, "five minutes ago").must(t, "save", 200, "")

	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	const begins = "UPDATE build_gateway_demos SET status = 'ended', reason = 'moving', ended_at = now() WHERE status"
	_, after, found := strings.Cut(string(text), "```sql\n"+begins)
	if !found {
		t.Fatalf("the runbook has no statement that begins with %q", begins)
	}
	block, _, _ := strings.Cut(begins+after, "```")
	ends, left, _ := strings.Cut(block, "\n")
	e.sql(ends)
	if now := e.get(p); now.State != Saving || now.Last.Reason != demos.Moving || m.cancelled() {
		t.Errorf("%+v", now)
	}
	if n := one[int64](e, left); n != 1 {
		t.Errorf("%d are left while it is saved", n)
	}
	m.save(2, "the end").must(t, "the last save", 200, "")
	m.done(2, "").must(t, "done", 204, "")
	if !m.cancelled() {
		t.Error("the machine goes on")
	}
	m.gone()
	if n := one[int64](e, left); n != 0 {
		t.Errorf("%d are left", n)
	}
	if now := e.get(p); now.Trouble != "" || now.Data.Version != 2 {
		t.Errorf("%+v", now)
	}
}
