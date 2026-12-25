package relay

import (
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
)

// build-gateway says that the credit of the maker runs out: the page is told once, and not at each
// renewal of the lease. It is told again when the end has moved, and when it is off.
func TestEnds_IsAnnounced(t *testing.T) {
	e := newEnv(t)
	p := e.pod()
	v, _ := e.running(p, p)
	say := func(why string, seconds int) {
		e.gate.do(func() {
			e.gate.answer.EndsInSeconds, e.gate.answer.EndsWhy = &seconds, why
			if why == "" {
				e.gate.answer.EndsInSeconds = nil
			}
		})
	}
	if v.has(`"t":"warning"`)() {
		t.Fatal("a warning while there is credit")
	}
	say("no_credit", 1000)
	e.eventually("the warning", v.has(`"t":"warning","reason":"no_credit"`))
	say("", 0)
	e.eventually("no warning any more", v.has(`"t":"warning","reason":"none"`))
	say("time_over", 500)
	e.eventually("the limit of the maker", v.has(`"t":"warning","reason":"time_over"`))
	if st := e.gate.state(); st.State != "running" {
		t.Errorf("a warning has ended the phone: %+v", st)
	}
}

// The relay itself never ends a phone for the credit: build-gateway does, which knows of a payment
// in the last second. And of two ends the page hears the first.
func TestEnds_TheFirstOfTwo(t *testing.T) {
	e := newEnv(t)
	h := e.pod(func(o *Options) { o.Second = time.Second }).Hub
	now := time.Now()
	in := 200
	s := newSession(h, demoID, &control.Answer{
		Epoch: 1, IdleSeconds: 100, LeaseSeconds: 30, EndsInSeconds: &in, EndsWhy: "no_credit", State: control.State{State: "running"},
	}, now)
	s.picture = now
	for _, c := range []struct {
		after time.Duration
		want  string
	}{{time.Second, "no_credit"}, {75 * time.Second, "idle"}} {
		s.look(now.Add(c.after))
		if s.warned != c.want || s.reason != "" {
			t.Errorf("after %v: the warning %q, want %q (ended: %q)", c.after, s.warned, c.want, s.reason)
		}
	}
	s = newSession(h, demoID, &control.Answer{Epoch: 1, LeaseSeconds: 30, EndsInSeconds: &in, EndsWhy: "no_credit", State: control.State{State: "running"}}, now)
	s.picture = now
	if s.look(now.Add(210 * time.Second)); s.reason != "" {
		t.Errorf("the relay has ended it: %q", s.reason)
	}
}
