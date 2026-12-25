package relay

import (
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
)

// A phone has no time limit. The clock of this test goes far past each figure that ever ended one:
// the minute of a closed page, two minutes without a touch, ten minutes, the two hours of an order,
// the ten hours of build-gateway's own round, and the days after that. An old build-gateway still
// says how long a phone may run; nobody here listens to that.
func TestNoTimeLimit(t *testing.T) {
	const twoYears = 2 * 365 * 24 * 60 * 60 // builds.NoTimeLimit, which build-gateway says for "none"
	day := 24 * time.Hour
	for name, idle := range map[string]int{"none is said": 0, "the number for none": twoYears} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			h := e.pod(func(o *Options) { o.Second = time.Second }).Hub
			now := time.Now()
			s := newSession(h, demoID, &control.Answer{Epoch: 1, IdleSeconds: idle, LeaseSeconds: 30, State: control.State{State: "running"}}, now)
			s.picture, s.bye = now, true // and nobody has been on the page since
			for _, later := range []time.Duration{31 * time.Second, 61 * time.Second, 121 * time.Second, 11 * time.Minute, 46 * time.Minute,
				2*time.Hour + time.Second, 10*time.Hour + time.Second, 25 * time.Hour, 3*day + 1, 8 * day, 366 * day, 700 * day} {
				s.look(now.Add(later))
				if s.reason != "" || s.warned != "" {
					t.Fatalf("after %v: the end is %q, the warning %q", later, s.reason, s.warned)
				}
			}
		})
	}
	t.Run("the maker of the link wants one", func(t *testing.T) {
		e := newEnv(t)
		h := e.pod(func(o *Options) { o.Second = time.Second }).Hub
		now := time.Now()
		s := newSession(h, demoID, &control.Answer{Epoch: 1, IdleSeconds: 3600, LeaseSeconds: 30, State: control.State{State: "running"}}, now)
		s.picture = now
		if s.look(now.Add(59 * time.Minute)); s.reason != "" {
			t.Fatalf("before that: %q", s.reason)
		}
		if s.look(now.Add(time.Hour)); s.reason != control.Idle {
			t.Errorf("%q", s.reason)
		}
	})
}

// The maker of the link says while the phone runs that it ends without a touch. Nobody is on the
// page: a forgotten phone ends so. It counts from then on, however long the phone has run.
func TestIdle_SetWhileItRuns(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	v, d := e.running(p, p)
	time.Sleep(6 * second)
	e.gate.do(func() { e.gate.answer.IdleSeconds = 60 })
	e.eventually("the warning", v.has(`"t":"warning","reason":"idle"`))
	if v.has(`"reason":"none"`)() {
		t.Error("a warning is taken back")
	}
	e.gate.do(func() { e.gate.answer.IdleSeconds = 0 })
	e.eventually("no warning any more", v.has(`"t":"warning","reason":"none"`))
	if err := d.show(2, false, 100); err != nil {
		t.Fatal(err)
	}
	_ = v.conn.Close(websocket.StatusGoingAway, "")
	set := time.Now()
	e.gate.do(func() { e.gate.answer.IdleSeconds = 5 })
	e.endsWith(control.Idle)
	if d := time.Since(set); d < 4*second {
		t.Errorf("it ended after %v, want five seconds from then on", d)
	}
}

// He closes the page of an app that runs, and comes again. All the time the device goes on, and he
// has the picture again.
func TestClosedPage(t *testing.T) {
	e := newEnv(t)
	a, b := e.pod(), e.pod()
	v, d := e.running(a, b)
	_ = v.conn.Close(websocket.StatusGoingAway, "")
	time.Sleep(4 * afterBye * second)
	if err := d.show(2, false, 100); err != nil {
		t.Fatalf("the device was sent away: %v", err)
	}
	if st := e.gate.state(); st.State != "running" {
		t.Fatalf("it is %s: %s", st.State, st.Reason)
	}
	v = e.visitor(b)
	e.eventually("what the device has said at the start", v.has(`"t":"hello"`))
	e.eventually("the state", v.has(`"state":"running"`))
	if err := d.show(3, true, 100); err != nil {
		t.Fatal(err)
	}
	e.eventually("a new picture", v.saw(3))
}

// He closes the page while the app still starts. build-gateway has to learn that it has started all
// the same: a start without a picture counts as failed.
func TestClosedPage_BeforeTheFirstPicture(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	v := e.visitor(p)
	e.eventually("the state", v.has(`"t":"demo"`))
	d := e.device(p)
	d.send(hello)
	e.eventually("the device", e.gate.wasSpent)
	_ = v.conn.Close(websocket.StatusGoingAway, "")
	e.eventually("he is gone", func() (gone bool) { e.gate.do(func() { gone = !e.gate.viewer }); return })
	if err := d.show(1, true, 100); err != nil {
		t.Fatal(err)
	}
	e.eventually("build-gateway knows", func() bool { return e.gate.state().State == "running" })
}
