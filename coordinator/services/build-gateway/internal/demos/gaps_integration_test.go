//go:build integration

package demos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// gaps says for each gap of a phone how many seconds ago it began and ended.
func (e *env) gaps(d *Started) string {
	e.t.Helper()
	return one[string](e, `SELECT COALESCE(string_agg(round(EXTRACT(EPOCH FROM now() - lost_at)) || '..' || COALESCE(round(EXTRACT(EPOCH FROM now() - back_at))::text, ''), ' ' ORDER BY lost_at), '')
  FROM build_gateway_demo_gaps WHERE demo_id = $1`, d.ID)
}

func (e *env) hasGaps(d *Started, what string, want ...string) {
	e.t.Helper()
	got := strings.Fields(e.gaps(d))
	same := len(got) == len(want)
	for i := 0; same && i < len(got); i++ {
		var a, b, x, y int
		n, _ := fmt.Sscanf(got[i], "%d..%d", &a, &b)
		m, _ := fmt.Sscanf(want[i], "%d..%d", &x, &y)
		same = n == m && a >= x && a <= x+3 && b >= y && b <= y+3 // a slow machine needs a moment
	}
	if !same {
		e.t.Errorf("%s: gaps %v, want %v", what, got, want)
	}
}

func before(d time.Duration) time.Time { return time.Now().Add(-d) }
func until(d time.Duration) *time.Time { t := before(d); return &t }

// When nobody could use a phone is written down, so that nobody has to pay for it: as the pod says it, which may say it twice
// and late.
func TestGaps_AsThePodSaysThem(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	epoch, _ := e.phone(d)
	say := func(gaps ...Gap) *HoldAnswer {
		return e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true, Gaps: gaps})
	}
	if a := say(); !a.Returns || a.AwaySince != nil {
		t.Fatalf("%+v", a)
	}
	e.hasGaps(d, "a line that never broke")
	short, long := Gap{before(300 * time.Second), until(299 * time.Second)}, Gap{From: before(200 * time.Second)}
	for range 2 {
		say(short, long)
	}
	e.hasGaps(d, "it is away", "300..299", "200..")
	long.Until = until(50 * time.Second)
	for range 2 {
		say(long)
	}
	say(Gap{From: long.From}) // an old one, late
	e.hasGaps(d, "it is back", "300..299", "200..50")
	backwards := Gap{before(20 * time.Second), until(30 * time.Second)} // the clock has jumped
	say(backwards)
	e.hasGaps(d, "never less than nothing", "300..299", "200..50", "20..20")
	same := before(15 * time.Second)
	for range 2 {
		say(Gap{same, until(14 * time.Second)}, Gap{From: same}) // over the direct way it went on for a moment
	}
	e.hasGaps(d, "twice the same beginning in one call", "300..299", "200..50", "20..20", "15..")
	say(Gap{same, until(12 * time.Second)})
	e.hasGaps(d, "and its end", "300..299", "200..50", "20..20", "15..12")

	// Its end is the end of the last one.
	say(Gap{From: before(10 * time.Second)})
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	e.hasGaps(d, "after the end", "300..299", "200..50", "20..20", "15..12", "10..0")
	say(Gap{From: before(5 * time.Second)})
	e.hasGaps(d, "nothing comes after the end", "300..299", "200..50", "20..20", "15..12", "10..0")

	// They go with the demo.
	e.sql(`DELETE FROM build_gateway_demos WHERE id = $1`, d.ID)
	e.hasGaps(d, "after it was deleted")
}

// A pod that stops or falls over cannot say from when on the machine is on its way to another one.
func TestGaps_BetweenTwoPods(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	epoch, again := e.phone(d)
	lost := func() time.Time {
		return one[time.Time](e, `SELECT lost_at FROM build_gateway_demo_gaps WHERE demo_id = $1 AND back_at IS NULL`, d.ID)
	}

	stops := HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true, Release: true}
	e.hold(d.ID, stops)
	e.hold(d.ID, stops) // no answer came
	e.hasGaps(d, "a pod stops", "0..")
	e.sql(`UPDATE build_gateway_demo_gaps SET lost_at = lost_at - interval '40 seconds'`)
	a := e.hold(d.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)})
	if a.AwaySince == nil || !a.AwaySince.Equal(lost()) {
		t.Fatalf("%+v", a)
	}
	now := time.Now()
	e.hold(d.ID, HoldRequest{Relay: "b:1", Epoch: a.Epoch, Device: true, Picture: true, Gaps: []Gap{{*a.AwaySince, &now}}})
	e.hasGaps(d, "the machine is in the next pod", "40..0")

	// That one falls over. Its last sign was when it renewed the lease.
	e.ago(d.ID, 70*time.Second)
	if a = e.hold(d.ID, HoldRequest{Relay: "c:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)}); !a.Mine || a.AwaySince == nil || !a.AwaySince.Equal(lost()) {
		t.Fatalf("%+v", a)
	}
	e.hasGaps(d, "a pod falls over", "70..", "40..0")
	if b := e.hold(d.ID, HoldRequest{Relay: "c:1", As: AsDevice, KeySHA256: hexHash(again)}); b.AwaySince != nil {
		t.Errorf("not for the pod that has it already: %+v", b)
	}

	// And nobody ever comes to another one: its end takes it down.
	_, reference = e.link(other)
	d = e.start(reference)
	e.limits.Orders = 2
	e.phone(d)
	e.ago(d.ID, 100*time.Second)
	if err := e.pod().EndPhone(bg, other, d.ID); err != nil {
		t.Fatal(err)
	}
	e.hasGaps(d, "ended while no pod has it", "100..0")

	// A program of before cannot come back. Its line breaks with its demo.
	_, reference = e.link(maker)
	old := e.start(reference)
	e.limits.Orders, e.limits.OpenPerSpace = 9, 9
	e.running(old)
	e.ago(old.ID, 100*time.Second)
	e.round()
	e.ended(old, Interrupted)
	e.hasGaps(old, "a program of before")
}

// The link of a phone may say that it ends when nobody touches it. That goes on while no pod has it, and nothing else does.
func TestExpire_WhileNoPodHasIt(t *testing.T) {
	e := newEnv(t)
	e.limits.OpenPerSpace, e.limits.Orders = 9, 9
	own, reference := e.link(maker)
	_, unlimited := e.link(maker)
	e.sql(`UPDATE build_gateway_demo_links SET idle_seconds = 600 WHERE id = $1`, own.ID)
	idle, stays := e.start(reference), e.start(unlimited)
	e.phone(idle)
	_, again := e.phone(stays)
	for _, d := range []*Started{idle, stays} {
		e.ago(d.ID, 9*time.Minute)
	}
	e.round()
	if st := e.state(idle); st.State != Running {
		t.Fatalf("%+v", st)
	}
	for _, d := range []*Started{idle, stays} {
		e.ago(d.ID, 90*time.Second)
	}
	e.round()
	e.ended(idle, Idle)
	e.ago(stays.ID, 30*24*time.Hour)
	e.round()
	if a := e.hold(stays.ID, HoldRequest{Relay: "b:1", As: AsDevice, KeySHA256: hexHash(again)}); !a.Mine || a.State.State != Running {
		t.Fatalf("%+v", a)
	}
}

// workloads-svc has not heard of a Mac for 15 minutes, or the Mac says that it lost the machine: the order goes back
// into the queue. A build begins anew on another Mac. A phone was in its machine: it is over, at once, and no other
// Mac gets it. When its machine was never there, the visitor still waits for the first one, and may have the next.
func TestFollow_TheMacIsGone(t *testing.T) {
	for _, c := range []struct {
		name      string
		was, seen bool
	}{{"a phone", true, true}, {"a phone that began a moment ago", true, false}, {"its machine was never there", false, true}} {
		was := c.was
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			_, reference := e.link(maker)
			d := e.start(reference)
			if was && c.seen {
				e.phone(d)
			} else if was { // no round has seen that its Mac had begun
				e.round()
				a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))})
				again, _ := newKey()
				e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true, Picture: true, AgainSHA256: hexHash(again)})
				e.mac(e.order(d.ID), builds.StatusRunning)
			} else {
				e.round()
				e.mac(e.order(d.ID), builds.StatusRunning)
				e.round()
			}
			order := e.order(d.ID)
			gone := func() {
				t.Helper()
				e.macs.SetState(order, workloadclient.State{Status: string(builds.StatusQueued), GivenBack: 1, BuildsBefore: new(int)})
				if !c.seen {
					return // the next round comes before the next look at the state of all builds
				}
				if _, err := e.builds.ReapStale(bg, builds.DefaultStaleTTL); err != nil {
					t.Fatal(err)
				}
			}
			if c.seen {
				e.round()
				e.macs.FailLookups(errors.New("away")) // no reason to end it
				e.round()
				e.macs.FailLookups(nil)
			}
			if st := e.state(d); st.State == Ended {
				t.Fatalf("%+v", st)
			}
			e.builds.NotAnew(e.pod().Used)
			gone()
			if _, err := e.builds.Job(bg, order); was != errors.Is(err, builds.ErrInvalidTransition) || !was && err != nil {
				t.Errorf("a Mac asks for it: %v", err)
			}
			e.round()
			if was {
				e.ended(d, DeviceLost)
				e.round()
				if c := e.macs.Cancels(); len(c) != 1 || c[0] != order {
					t.Errorf("cancelled: %v", c)
				}
				if h := e.stops(order); h.ChargedMinutes != 1 || h.Changes != 2 {
					t.Errorf("what it ran is paid, once: %+v", h)
				}
				return
			}
			if st := e.state(d); st.State == Ended || len(e.macs.Cancels()) != 0 {
				t.Fatalf("%+v, cancelled: %v", st, e.macs.Cancels())
			}
			// The next Mac makes the machine, which comes before we know that this one has begun.
			e.macs.SetState(order, workloadclient.State{Status: string(builds.StatusDispatched), GivenBack: 1, BuildsBefore: new(int)})
			a := e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsDevice, KeySHA256: hexHash(e.deviceKey(d.ID))})
			again, _ := newKey()
			e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: a.Epoch, Device: true, Picture: true, AgainSHA256: hexHash(again)})
			e.round()
			e.mac(order, builds.StatusRunning)
			e.round()
			if st := e.state(d); st.State != Running {
				t.Fatalf("%+v", st)
			}
			if h := e.credit.Hold(order); !h.Open || h.Changes != 1 {
				t.Errorf("one hold for both Macs: %+v", h)
			}
		})
	}
}

// slowMacs is a workloads-svc that takes its time.
type slowMacs struct {
	workloadclient.Dispatcher
	takes time.Duration
}

func (s slowMacs) Lookup(ctx context.Context, id string) (workloadclient.State, error) {
	select {
	case <-time.After(s.takes):
		return s.Dispatcher.Lookup(ctx, id)
	case <-ctx.Done():
		return workloadclient.State{}, ctx.Err()
	}
}

// Two phones run, and workloads-svc needs long for each question. That is no outage of the database: who has left the line loses his place
// all the same.
func TestExpire_SlowRounds(t *testing.T) {
	e := newEnv(t)
	e.limits.OpenPerSpace, e.limits.Orders = 9, 9
	start := func() *Started { _, reference := e.link(maker); return e.start(reference) }
	for range 2 {
		e.phone(start())
	}
	left := start()
	e.ago(left.ID, 20*time.Minute)

	e.limits.Lease, e.limits.settle, e.limits.Orders = 4*time.Second, 3*time.Second, 1 // a gap is what is longer than 2 s
	sealer, err := builds.NewSealer("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	e.builds = builds.NewService(builds.Options{Android: true, Store: store.NewPostgres(e.pool, nil), Dispatcher: slowMacs{e.macs, 1200 * time.Millisecond},
		Storage: e.files, Sealer: sealer, Credit: e.credit, Logger: slog.New(slog.DiscardHandler)})
	ctx, stop := context.WithTimeout(bg, 30*time.Second)
	defer stop()
	go e.pod().Run(ctx)
	for ctx.Err() == nil && e.state(left).State != Ended {
		time.Sleep(100 * time.Millisecond)
	}
	e.ended(left, Left)
}
