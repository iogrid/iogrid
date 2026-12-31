//go:build integration

package demos

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

const tahoe = "a Mac with macOS 26 or newer"

// opening is what package phones says, with a key like its own.
var opening = Opening{
	Key:  func(demo string) string { return base64.RawURLEncoding.EncodeToString(hashOf(demo)) },
	Also: func(pgx.Tx, string) (string, error) { return "", nil },
}

// queued is what workloads-svc says of the order: it waits, and a connected Mac can run it or none can.
func (e *env) queued(d *Started, none bool) {
	e.t.Helper()
	st := workloadclient.State{Status: "queued", BuildsBefore: new(int), BuildsBeforeNext: new(int), NoneCan: none}
	if none {
		st.CouldRun = tahoe
	}
	e.macs.SetState(e.order(d.ID), st)
	e.round()
}

// opened is the phone of somebody, at whose page he is.
func (e *env) opened(person, workspace string) *Started {
	e.t.Helper()
	d, _, err := e.pod().StartOwned(bg, e.ownPhone(person, workspace), opening)
	if err != nil {
		e.t.Fatal(err)
	}
	e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
	return d
}

// The Mac that can run a phone sleeps for the night. Its order waits for it, and has the whole time of the line once it is there.
func TestNoneCan_TheOrderStays(t *testing.T) {
	e := newEnv(t)
	d := e.opened("ann", maker)
	e.round()
	order := e.order(d.ID)
	e.queued(d, true)
	if st := e.state(d); st.State != Waiting || !st.NoneCan || st.CouldRun != tahoe || st.Away != 0 {
		t.Fatalf("%+v", st)
	}
	e.ago(d.ID, 10*time.Hour)
	e.round()
	e.queued(d, false)
	e.ago(d.ID, 29*time.Minute)
	e.round()
	if st := e.state(d); st.State != Waiting || st.NoneCan || st.CouldRun != "" || e.order(d.ID) != order {
		t.Fatalf("its Mac is there, and it is in the line: %+v", st)
	}
	e.ago(d.ID, 2*time.Minute)
	e.round()
	e.ended(d, NoMachine)
}

// What is known stays while workloads-svc does not answer.
func TestNoneCan_WhileNobodyAnswers(t *testing.T) {
	e := newEnv(t)
	d := e.opened("ann", maker)
	e.round()
	e.queued(d, true)
	e.macs.SetState(e.order(d.ID), workloadclient.State{Status: "queued"})
	e.round()
	if st := e.state(d); !st.NoneCan || st.CouldRun != tahoe {
		t.Errorf("%+v", st)
	}
}

// A phone that waits for a Mac that sleeps is before nobody: the Macs that are there open the phones of the others.
func TestNoneCan_IsBeforeNobody(t *testing.T) {
	e := newEnv(t)
	e.limits.Orders, e.limits.OwnedPerSpace = 1, 2
	first := e.opened("ann", maker)
	e.round()
	second := e.opened("ben", other)
	e.queued(first, false)
	if st := e.state(second); st.Place != 2 || e.order(second.ID) != "" {
		t.Fatalf("the first one is before him: %+v", st)
	}
	e.queued(first, true)
	e.round()
	if st := e.state(second); st.Place != 1 || e.order(second.ID) == "" {
		t.Errorf("%+v", st)
	}
	if third := e.opened("cem", maker); e.state(third).Place != 2 {
		t.Errorf("only the second one is before the third: %+v", e.state(third))
	}
}

// Whoever closes the page of his own phone finds it as he left it. A link opens one phone at a time, so its visitor has to stay.
func TestNoneCan_WhoeverLeaves(t *testing.T) {
	e := newEnv(t)
	own := e.opened("ann", maker)
	e.round()
	e.queued(own, true)
	_, reference := e.link(other)
	visits := e.start(reference)
	e.hold(visits.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(visits.ViewerKey)})
	e.round()
	e.queued(visits, true)
	if st := e.state(visits); st.Away != 300 || !st.NoneCan {
		t.Errorf("nothing says that he has to stay: %+v", st)
	}
	for _, d := range []*Started{own, visits} {
		e.ago(d.ID, 6*time.Minute)
	}
	e.round()
	e.ended(visits, Left)
	if got := e.row(own); got != "waiting " {
		t.Errorf("his own phone: %s", got)
	}
}

// It costs from its first picture on. So a phone that has opened in the night, for somebody who has closed its page, does not run until he is back.
func TestNoneCan_ItOpensAndNobodyIsThere(t *testing.T) {
	for name, c := range map[string]struct {
		none, comes bool
		want        string
	}{
		"nobody comes":        {none: true, want: "ended idle"},
		"he comes":            {none: true, comes: true, want: "running "},
		"he waited in a line": {want: "running "},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			d := e.opened("ann", maker)
			e.round()
			e.queued(d, c.none)
			e.ago(d.ID, 20*time.Minute)
			e.mac(e.order(d.ID), builds.StatusRunning)
			e.round()
			e.shows(d)
			if c.comes {
				e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)})
			}
			for _, step := range []struct {
				after time.Duration
				want  string
			}{{14 * time.Minute, "running "}, {2 * time.Minute, c.want}} {
				e.ago(d.ID, step.after)
				e.sql(`UPDATE build_gateway_demos SET lease_until = now() + interval '15 seconds' WHERE id = $1`, d.ID) // its pod is there
				e.round()
				if got := e.row(d); got != step.want {
					t.Fatalf("%s later: %s, want %s", step.after, got, step.want)
				}
			}
		})
	}
}

// Whether a Mac can run it is known a moment after "Open", and not some rounds later.
func TestRun_DoesNotWaitForItsTime(t *testing.T) {
	e := newEnv(t)
	s := e.pod()
	link := e.ownPhone("ann", maker)
	asks := func(when string) {
		t.Helper()
		select {
		case <-s.next:
		case <-time.After(10 * time.Second):
			t.Fatalf("no round begins %s", when)
		}
	}
	if _, _, err := s.StartOwned(bg, link, opening); err != nil {
		t.Fatal(err)
	}
	asks("when somebody opens his phone")
	if err := s.Round(bg); err != nil {
		t.Fatal(err)
	}
	asks("when the order is there")
	_, reference := e.link(other)
	if _, err := s.Start(bg, reference); err != nil {
		t.Fatal(err)
	}
	asks("when a visitor starts")
}
