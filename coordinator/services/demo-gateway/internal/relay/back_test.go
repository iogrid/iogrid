package relay

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

// helloOf is the hello of a program that can come back, in its connection with this number.
func helloOf(line int) string {
	return fmt.Sprintf(`%s,"direct":true,"again":%q,"line":%d}`, strings.TrimSuffix(hello, "}"), control.Hash(secondKey), line)
}

const (
	isRunning = `{"t":"state","state":"running"}`
	isMissing = wire.Reconnecting
	isAway    = wire.Away
)

// newBack is a build-gateway that lets a device come back.
func newBack(t *testing.T) *env {
	e := newEnv(t)
	e.gate.answer.Returns, e.gate.answer.State.State = true, "starting"
	return e
}

// phone is a phone that runs, whose program can come back. build-gateway knows its second key.
func (e *env) phone(forVisitor, forDevice *pod) (v, d *end) {
	e.t.Helper()
	v = e.visitor(forVisitor)
	e.eventually("the visitor reads the state", v.has(`"t":"demo"`))
	d = e.device(forDevice)
	d.send(helloOf(1))
	d.send(isRunning)
	e.eventually("the relay says that the second key counts", d.has(`{"t":"kept"}`))
	if err := d.show(1, true, 100); err != nil {
		e.t.Fatal(err)
	}
	e.eventually("the first picture", v.saw(1))
	return v, d
}

// back is the device with its next connection.
func (e *env) back(p *pod, line int) *end {
	e.t.Helper()
	d := e.deviceWith(p, secondKey)
	d.send(helloOf(line))
	d.send(isRunning)
	return d
}

// shows proves that both ways work: a picture gets to the visitor, and a tap to the device.
func (e *env) shows(v, d *end, n uint32) {
	e.t.Helper()
	e.eventually("he knows the phone", v.has(`"t":"hello"`))
	e.eventually("a key frame is asked for", d.has(`{"t":"keyframe"}`))
	if err := d.show(n, true, 100); err != nil {
		e.t.Fatal(err)
	}
	e.eventually(fmt.Sprintf("picture %d", n), v.saw(n))
	x := fmt.Sprintf(`"x":0.%d5`, n)
	v.send(`{"t":"touch","phase":"down",` + x + `,"y":0.5,"id":0}`)
	v.send(`{"t":"touch","phase":"up",` + x + `,"y":0.5,"id":0}`)
	e.eventually("a tap", func() bool { return strings.Count(strings.Join(d.all(), ""), x) == 2 })
}

func (c *end) last(kind string) (text string) {
	for _, m := range c.all() {
		if is(m, "t") == kind {
			text = m
		}
	}
	return text
}

// notOver looks at the phone from the side of build-gateway.
func (e *env) notOver(what string) {
	e.t.Helper()
	if st := e.gate.state(); st.State != "running" {
		e.t.Fatalf("%s: %s %s", what, st.State, st.Reason)
	}
}

// nobodyCould reads for how many seconds nobody could use the phone, as build-gateway has it. All of it is over.
func (e *env) nobodyCould() (times []int) {
	e.t.Helper()
	e.eventually("the machine is there, as build-gateway knows it", func() (yes bool) {
		e.gate.do(func() { yes = e.gate.open() == nil })
		return yes
	})
	e.gate.do(func() {
		for _, g := range e.gate.gaps {
			times = append(times, int(g.Until.Sub(g.From)/second))
		}
	})
	return times
}

// near compares seconds. A slow machine needs a few more.
func near(got []int, want ...int) bool {
	return slices.EqualFunc(got, want, func(g, w int) bool { return g >= w && g <= w+6 })
}

// The line of the machine breaks: for a second, for 90 seconds, for longer than two minutes, for ten. It comes
// through another pod than the visitor.
func TestBack_LineBreaks(t *testing.T) {
	for _, away := range []time.Duration{1, 90, 130, 600} {
		t.Run(fmt.Sprint(int(away), " seconds"), func(t *testing.T) {
			t.Parallel()
			e := newBack(t)
			a, b := e.pod(), e.pod()
			v, d := e.phone(a, b)
			v.send(`{"t":"touch","phase":"down","x":0.11,"y":0.5,"id":0}`)
			e.eventually("his finger", d.has("0.11"))
			from := time.Now()
			_ = d.conn.CloseNow()
			e.eventually("he is told", v.has(isMissing))
			v.send(`{"t":"touch","phase":"move","x":0.12,"y":0.5,"id":0}`)
			if away > 120 {
				time.Sleep(110*second - time.Since(from))
				if v.has(isAway)() {
					t.Error("he is told too early that it takes long")
				}
				e.eventually("he is told that it takes long", v.has(isAway))
			}
			time.Sleep(away*second - time.Since(from))
			e.notOver("while it is away")
			if v.count(isMissing) != 1 || v.count(isAway) > 1 || v.has(isAway)() != (away > 120) {
				t.Errorf("he reads %v", v.all())
			}
			d = e.back(b, 2)
			e.eventually("the state of the phone again", func() bool { return v.last("state") == isRunning })
			// The device has lifted his finger. What is left of its way must not begin a new one.
			v.send(`{"t":"touch","phase":"move","x":0.13,"y":0.5,"id":0}`)
			v.send(`{"t":"touch","phase":"up","x":0.14,"y":0.5,"id":0}`)
			e.shows(v, d, 2)
			for _, x := range []string{"0.12", "0.13", "0.14"} {
				if d.has(x)() {
					t.Errorf("half of a touch: %s", x)
				}
			}
			if times := e.nobodyCould(); !near(times, int(away)) {
				t.Errorf("nobody could use it for %v seconds, want %d", times, away)
			}
			if first := d.all()[0]; first != `{"t":"gone"}` && first != `{"t":"keyframe"}` || d.count(`{"t":"gone"}`) != 1 {
				t.Errorf("it begins with %v", d.all())
			}
			v.send(`{"t":"end"}`)
			d.closes("the end", websocket.StatusNormalClosure)
			e.endsWith(control.EndedByVisitor)
		})
	}
}

// Nobody has noticed yet that the old connection is dead. The new one takes its place at once, and
// whatever is left of the old one changes nothing any more.
func TestBack_NewerLineCounts(t *testing.T) {
	e := newBack(t)
	a, b := e.pod(), e.pod()
	v, d := e.phone(a, a)
	third := e.back(b, 3)
	d.closes("the first connection", wire.CloseReplaced)
	e.shows(v, third, 2)
	for _, line := range []int{2, 3} { // it was on its way for long, or somebody says it again
		e.back(b, line).closes("an older one", wire.CloseReplaced)
	}
	// And somebody who has only seen the first key.
	e.gate.do(func() { e.gate.spent = false })
	thief := e.device(b)
	thief.send(helloOf(9))
	thief.closes("the first key", websocket.StatusServiceRestart)
	e.gate.do(func() { e.gate.spent = true })
	for name, want := range map[string]int{deviceKey: 409, "another-key": 401} {
		_, res, _ := dial(b, "device", http.Header{"Authorization": {"Bearer " + name}})
		if res == nil || res.StatusCode != want {
			t.Errorf("%s: %v, want %d", name, res, want)
		}
	}
	e.shows(v, third, 3)
	e.notOver("after all that")
	for _, secret := range []string{deviceKey, secondKey, control.Hash(secondKey), control.Hash(deviceKey), viewerKey} {
		if strings.Contains(e.logs.String(), secret) {
			t.Error("the log has a key, or the hash of one")
		}
	}
	for _, m := range v.all() {
		if strings.Contains(m, "again") || strings.Contains(m, `"line"`) {
			t.Errorf("the visitor gets what is for the relay: %s", m)
		}
	}
}

// The program ends, and says so: nobody waits for it.
func TestBack_ItSaysGoodBye(t *testing.T) {
	e := newBack(t)
	a, b := e.pod(), e.pod()
	v, d := e.phone(a, b)
	from := time.Now()
	_ = d.conn.Close(websocket.StatusNormalClosure, "")
	v.closes("the end", websocket.StatusNormalClosure)
	if took := time.Since(from); took > 20*second || v.has(isMissing)() {
		t.Errorf("after %d seconds", took/second)
	}
	e.endsWith(control.DeviceLost)
}

func (e *env) stops(p *pod, within time.Duration) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(bg, 200*second)
	defer cancel()
	from := time.Now()
	p.Stop(ctx)
	if took := time.Since(from); took > within {
		e.t.Errorf("the pod needed %d seconds to stop", took/second)
	}
}

// A new image of demo-gateway while a phone runs. Nobody looks at it: the machine alone brings the
// phone to the new pod. Then the visitor comes, and is on the page when the next one is rolled out.
func TestBack_RollOut(t *testing.T) {
	e := newBack(t)
	a := e.pod()
	v, d := e.phone(a, a)
	_ = v.conn.Close(websocket.StatusGoingAway, "")
	b := e.pod()
	e.stops(a, 20*second)
	d.closes("the machine is sent to another pod", websocket.StatusServiceRestart)
	d = e.back(b, 2)
	e.eventually("the new pod has it", d.has("keyframe"))
	time.Sleep(20 * second)
	e.notOver("in the new pod")
	v = e.visitor(b)
	e.shows(v, d, 2)

	// Now he touches it, and he is the first in the third pod. The machine takes a while.
	v.send(`{"t":"touch","phase":"down","x":0.11,"y":0.5,"id":0}`)
	e.eventually("his finger", d.has("0.11"))
	c := e.pod()
	e.stops(b, 20*second)
	v.closes("the visitor", websocket.StatusServiceRestart)
	d.closes("the machine", websocket.StatusServiceRestart)
	v = e.visitor(c)
	e.eventually("he reads why there is nothing", v.has(isMissing))
	time.Sleep(10 * second)
	d = e.back(c, 3)
	e.shows(v, d, 3)
	if v.last("state") != isRunning {
		t.Errorf("he still reads %s", v.last("state"))
	}
	e.notOver("after two roll-outs")
}

// The machine of a phone that has moved to this pod does not come. No time ends the phone. Its owner does, or build-gateway,
// when workloads-svc has not heard of the Mac for its 15 minutes, or the visitor.
func TestBack_NeverComes(t *testing.T) {
	for _, end := range []string{control.DeviceLost, control.EndedByVisitor, control.Idle} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			e := newBack(t)
			a := e.pod()
			_, _ = e.phone(a, a)
			b, from := e.pod(), time.Now()
			e.stops(a, 20*second)
			v := e.visitor(b)
			e.eventually("he reads why there is nothing", v.has(isMissing))
			if end == control.Idle { // the maker of its link wants that, whether the line is there or not
				e.gate.do(func() { e.gate.answer.IdleSeconds = 60 })
				e.eventually("the warning", v.has(`"t":"warning","reason":"idle"`))
				v.send(`{"t":"stay"}`)
				e.eventually("he is there", v.has(`"t":"warning","reason":"none"`))
				v.closes("nobody touches it", websocket.StatusNormalClosure)
				if took := time.Since(from); took < 85*second {
					t.Errorf("after %d seconds", took/second)
				}
				e.endsWith(end)
				return
			}
			time.Sleep(200*second - time.Since(from))
			e.notOver("its machine is away")
			// He opens the page again, and reads at once how it stands.
			_ = v.conn.Close(websocket.StatusGoingAway, "")
			v = e.visitor(b)
			e.eventually("he is told that it takes long", v.has(isAway))
			if v.has(isMissing)() {
				t.Errorf("he reads %v", v.all())
			}
			if end == control.DeviceLost {
				e.gate.do(func() { e.gate.answer.State.State, e.gate.answer.State.Reason = control.Ended, end })
			} else {
				v.send(`{"t":"end"}`)
			}
			v.closes("the end", websocket.StatusNormalClosure)
			e.endsWith(end)
			// And when the machine comes after all, it hears that. Then it ends itself.
			_, res, err := dial(b, "device", http.Header{"Authorization": {"Bearer " + secondKey}})
			if err == nil || res == nil || res.StatusCode != http.StatusGone {
				t.Errorf("the machine: %v %v", res, err)
			}
		})
	}
}

// What build-gateway gets of a phone whose line breaks again and again while build-gateway is away, and which moves to
// another pod in the end.
func TestBack_Gaps(t *testing.T) {
	e := newBack(t)
	p := e.pod()
	v, d := e.phone(p, p)
	breaks := func(line int, away time.Duration) {
		t.Helper()
		if line == 2 { // an entry on the way starts anew, and says so
			_ = d.conn.Close(websocket.StatusGoingAway, "")
		} else {
			_ = d.conn.CloseNow()
		}
		time.Sleep(away * second)
		d = e.back(p, line)
		e.eventually("it is back", d.has("keyframe"))
		time.Sleep(10 * second)
	}
	breaks(2, 10)
	e.gate.do(func() { e.gate.away = true })
	breaks(3, 20)
	breaks(4, 30)
	if n := v.count(isMissing); n != 3 {
		t.Errorf("he is told %d times that it is away", n)
	}
	if times := e.nobodyCould(); !near(times, 10) {
		t.Errorf("before build-gateway is back: %v", times)
	}
	e.gate.do(func() { e.gate.away = false })
	e.eventually("build-gateway has them all", func() (yes bool) {
		e.gate.do(func() { yes = len(e.gate.gaps) == 3 })
		return yes
	})
	if times := e.nobodyCould(); !near(times, 10, 20, 30) {
		t.Errorf("three times: %v", times)
	}
	// The next one takes its machine 15 seconds later, and nobody has forgotten when it began.
	next := e.pod()
	e.stops(p, 20*second)
	time.Sleep(15 * second)
	d = e.back(next, 5)
	if times := e.nobodyCould(); !near(times, 10, 20, 30, 15) {
		t.Errorf("after a roll-out: %v", times)
	}
	// The old connection seems to be there. It was not, since its last sign.
	time.Sleep(20 * second)
	d = e.back(next, 6)
	e.eventually("it takes its place", d.has("keyframe"))
	e.eventually("build-gateway has that too", func() (yes bool) {
		e.gate.do(func() { yes = len(e.gate.gaps) == 5 })
		return yes
	})
	if times := e.nobodyCould(); times[4] > 20 {
		t.Errorf("a new connection in the place of the old one: %v", times)
	}
}

// A line that dies without a word is noticed late. The time without the phone begins with the last sign of its machine.
func TestGaps_FromTheLastSign(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	p := e.pod()
	v := e.visitor(p)
	e.eventually("the state", v.has(`"t":"demo"`))
	d := e.dial(p, "device", http.Header{"Authorization": {"Bearer " + deviceKey}}) // it reads nothing, so it answers no ping
	d.send(helloOf(1))
	d.send(isRunning)
	if err := d.show(1, true, 100); err != nil {
		t.Fatal(err)
	}
	e.eventually("the first picture", v.saw(1))
	last := time.Now()
	e.eventually("nobody hears of it any more", v.has(isMissing))
	noticed := time.Now()
	// 15 seconds until it is asked for the first time, then 15 without an answer. One that cannot come back has 55 in all.
	if took := noticed.Sub(last); took > 40*second {
		t.Errorf("he touches a dead picture for %d seconds", took/second)
	}
	e.back(p, 2)
	if times := e.nobodyCould(); len(times) != 1 {
		t.Fatalf("%v", times)
	}
	e.gate.do(func() {
		if late := noticed.Sub(e.gate.gaps[0].From); late < 10*second {
			t.Errorf("it begins %d seconds before somebody noticed", late/second)
		}
	})
}

// A line that breaks without an end, while nobody takes that down.
func TestGaps_NotWithoutEnd(t *testing.T) {
	s := &session{kick: make(chan struct{}, 1), comeback: comeback{returns: true}}
	at := time.Now()
	for range 3 * mostGaps {
		s.missing = at
		s.counts(at)
		at = at.Add(time.Second)
		s.missing = time.Time{}
		s.counts(at)
		at = at.Add(time.Second)
	}
	said := s.untold()
	if len(said) != mostGaps || said[1].Until.Sub(said[1].From) != time.Second || !said[mostGaps-1].Until.Equal(at.Add(-time.Second).Truncate(time.Microsecond)) {
		t.Fatalf("%d gaps, the last is %+v", len(said), said[len(said)-1])
	}
	s.missing = at
	s.counts(at)
	s.told(said) // this answer was on its way when it broke once more
	if left := s.untold(); len(left) != 1 || left[0].Until != nil || !left[0].From.Equal(said[mostGaps-1].From) {
		t.Fatalf("%+v", left)
	}
}

// The machine and the visitor came in through a pod that stops, and another one has the phone.
func TestBack_TheDoorStops(t *testing.T) {
	e := newBack(t)
	door, has := e.pod(), e.pod()
	first := e.visitor(has)
	e.eventually("the pod that has it", first.has("demo"))
	v, d := e.phone(door, door)
	e.stops(door, 20*second)
	v.closes("the visitor", websocket.StatusServiceRestart)
	d.closes("the machine", websocket.StatusServiceRestart)
	d = e.back(has, 2)
	v = e.visitor(has)
	e.shows(v, d, 2)
	e.notOver("after that")
}

// build-gateway is away, for 20 times as long as its lease. The phone goes on; both may even lose
// their line and come back to the pod that knows them. A pod that stops keeps what it has.
func TestBack_WithoutBuildGateway(t *testing.T) {
	e := newBack(t)
	e.gate.answer.LeaseSeconds = 6
	p := e.pod()
	v, d := e.phone(p, p)
	e.gate.do(func() { e.gate.away = true })
	time.Sleep(40 * second)
	e.shows(v, d, 2)
	_ = d.conn.CloseNow()
	_ = v.conn.CloseNow()
	time.Sleep(5 * second)
	v = e.visitor(p)
	d = e.back(p, 2)
	e.shows(v, d, 3)
	for name, key := range map[string]string{"the first key": deviceKey, "another key": "another"} {
		if _, res, _ := dial(p, "device", http.Header{"Authorization": {"Bearer " + key}}); res == nil || res.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s: %v", name, res)
		}
	}
	// He is not the visitor of this phone, and neither is whoever has a key of the machine.
	for _, key := range []string{"another", deviceKey, secondKey} {
		other := e.dial(p, "view", nil)
		go other.read()
		other.send(`{"t":"view","key":"` + key + `"}`)
		other.closes("somebody else", websocket.StatusServiceRestart)
	}

	// The line of the machine is broken for longer than two minutes, and nobody can let it in elsewhere.
	_ = d.conn.CloseNow()
	time.Sleep(130 * second)
	e.gate.do(func() { e.gate.away = false })
	time.Sleep(20 * second)
	e.notOver("the time without build-gateway does not count")
	d = e.back(e.pod(), 3)
	e.shows(v, d, 4)

	e.gate.do(func() { e.gate.away = true })
	stopped := make(chan struct{})
	go func() { defer close(stopped); e.stops(p, 100*second) }()
	time.Sleep(30 * second)
	e.shows(v, d, 5)
	_ = d.conn.CloseNow()
	d = e.back(p, 4) // nobody else could have it
	e.eventually("it is let in", d.has("keyframe"))
	e.gate.do(func() { e.gate.away = false })
	d.closes("now another pod can have it", websocket.StatusServiceRestart)
	<-stopped
	b := e.pod()
	d, v = e.back(b, 5), e.visitor(b)
	e.shows(v, d, 6)

	// The machine has brought the phone to this pod, and the visitor came later. He gets in again too.
	e.gate.do(func() { e.gate.away = true })
	_ = v.conn.CloseNow()
	v = e.visitor(b)
	e.shows(v, d, 7)

	// It stops, and build-gateway is away for longer than it may wait. Both hear that they shall come again, and not that it is over.
	ctx, cancel := context.WithTimeout(bg, 30*second)
	defer cancel()
	b.Stop(ctx)
	v.closes("the visitor", websocket.StatusServiceRestart)
	d.closes("the machine", websocket.StatusServiceRestart)
	e.gate.do(func() { e.gate.away = false })
	time.Sleep(10 * second) // the lease
	c := e.pod()
	d, v = e.back(c, 6), e.visitor(c)
	e.shows(v, d, 8)
	e.notOver("after all that")
}

// He presses "End" while build-gateway is away, and the line of the machine too. He reads that it is over. The machine
// knows nothing of that yet, and must not find its phone alive when it is back.
func TestBack_EndThatNobodyHears(t *testing.T) {
	e := newBack(t)
	metrics := prometheus.NewRegistry()
	p := e.pod(func(o *Options) { o.Registerer = metrics })
	v, d := e.phone(p, p)
	e.gate.do(func() { e.gate.away = true })
	_ = d.conn.CloseNow()
	e.eventually("he is told", v.has(isMissing))
	v.send(`{"t":"end"}`)
	v.closes("the end", websocket.StatusNormalClosure)
	if got := v.last("demo"); !strings.Contains(got, control.EndedByVisitor) {
		t.Errorf("he reads %s", got)
	}
	time.Sleep(30 * second)
	device := func() int {
		c, res, err := dial(p, "device", http.Header{"Authorization": {"Bearer " + secondKey}})
		if err == nil {
			_ = c.CloseNow()
		}
		if res == nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if got := device(); got != http.StatusServiceUnavailable {
		t.Errorf("the machine, while nobody can say anything: %d", got)
	}
	e.gate.do(func() { e.gate.away = false })
	e.endsWith(control.EndedByVisitor)
	if got := device(); got != http.StatusGone {
		t.Errorf("the machine, after that: %d", got)
	}
	want := `
# HELP demo_gateway_demos_ended_total Demos that ended in this pod, by reason.
# TYPE demo_gateway_demos_ended_total counter
demo_gateway_demos_ended_total{reason="ended_by_visitor"} 1
`
	if err := testutil.GatherAndCompare(metrics, strings.NewReader(want), "demo_gateway_demos_ended_total"); err != nil {
		t.Error(err)
	}
}

// More than ten minutes without build-gateway, or without its database: a phone notices nothing, neither then nor when
// they are back.
func TestBack_TenMinutesWithoutBuildGateway(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	a, b := e.pod(), e.pod()
	v, d := e.phone(a, b)
	from := time.Now()
	e.gate.do(func() { e.gate.away = true })
	for n, at := range []time.Duration{45, 330, 630} {
		time.Sleep(at*second - time.Since(from))
		e.shows(v, d, uint32(n+2))
	}
	e.gate.do(func() { e.gate.away = false })
	time.Sleep(30 * second)
	e.shows(v, d, 5)
	e.notOver("after ten minutes")
	if v.has(isMissing)() {
		t.Error("he was told of a line that is well")
	}
}

// build-gateway does not answer one pod, and gives its phone to another one. The machine must not
// stay with the first.
func TestBack_OnePodAlone(t *testing.T) {
	e := newBack(t)
	g := &silentGate{gateway: e.gate}
	a, b := e.pod(func(o *Options) { o.Control = g }), e.pod()
	_, d := e.phone(a, a)
	g.mu.Lock()
	g.silent = true
	g.mu.Unlock()
	time.Sleep(20 * second) // the lease is 15
	v := e.visitor(b)
	d.closes("the machine is sent away", websocket.StatusServiceRestart)
	d = e.back(b, 2)
	e.shows(v, d, 2)
	e.notOver("in the other pod")
}

// The same, and the word to the first pod gets lost. It is said again until the machine has come: else it would stay there for as long
// as it runs, and its visitor would wait here.
func TestBack_MovedIsSaidAgain(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	g := &silentGate{gateway: e.gate}
	var lost atomic.Int64
	var there string
	between := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lost.Add(1) <= 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: there}).ServeHTTP(w, r)
	}))
	defer between.Close()
	a := e.pod(func(o *Options) { there, o.Self, o.Control = o.Self, between.Listener.Addr().String(), g })
	b := e.pod()
	_, d := e.phone(a, a)
	g.mu.Lock()
	g.silent = true
	g.mu.Unlock()
	time.Sleep(20 * second)
	v := e.visitor(b)
	e.eventually("he reads that the line is away", v.has(isMissing))
	d.closes("the machine is sent away", websocket.StatusServiceRestart)
	said := lost.Load()
	time.Sleep(20 * second) // the machine takes its time. The first pod has heard it, and that is enough
	if now := lost.Load(); said != 4 || now != said {
		t.Errorf("said %d times, and %d times after it was heard", said, now-said)
	}
	d = e.back(b, 2)
	e.shows(v, d, 2)
}

// build-gateway is rolled back while a phone runs whose line has just broken. It takes neither the hash of a key nor a gap. The pod still
// has to get its answers: without them the lease would be over, and that one ends such a phone.
func TestBack_BuildGatewayIsRolledBack(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	g := &old{gateway: e.gate, field: control.ErrField}
	g.isNew.Store(true)
	p := e.pod(func(o *Options) { o.Control = g })
	v, d := e.phone(p, p)
	g.isNew.Store(false)
	_ = d.conn.CloseNow()
	e.eventually("he is told", v.has(isMissing))
	time.Sleep(40 * second)
	e.gate.do(func() {
		if time.Now().After(e.gate.till) {
			t.Error("no renewal gets through")
		}
	})
	g.isNew.Store(true)
	time.Sleep(15 * second)
	d = e.back(p, 2)
	e.shows(v, d, 2)
	if times := e.nobodyCould(); !near(times, 55) {
		t.Errorf("nobody could use it for %v seconds", times)
	}
}

// Without this header the program lets the app into the phone before its first key is spent.
func TestBack_SaysKept(t *testing.T) {
	for returns, want := range map[bool]string{true: "yes", false: ""} {
		e := newBack(t)
		e.gate.answer.Returns = returns
		conn, res, err := dial(e.pod(), "device", http.Header{"Authorization": {"Bearer " + deviceKey}})
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.CloseNow()
		if got := res.Header.Get(saysKept); got != want {
			t.Errorf("a build-gateway that takes the key %t: %q", returns, got)
		}
	}
}

// He sees the phone directly while the line of the machine is away, and lifts his finger. The direct channel may lose that.
func TestBack_FingerGoesUpMeanwhile(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	e.gate.answer.Direct, e.gate.answer.Stun = true, []string{"stun.example:3478"}
	p := e.pod()
	v, d := e.phone(p, p)
	e.goes(v, d, 1)
	for id := range 2 {
		v.send(fmt.Sprintf(`{"t":"touch","phase":"down","x":0.5%d,"y":0.5,"id":%d,"n":%d}`, id, id, id+1))
	}
	e.eventually("two fingers", d.has(`"n":2`))
	_ = d.conn.CloseNow()
	time.Sleep(3 * second)
	v.send(`{"t":"touch","phase":"up","x":0.61,"y":0.5,"id":0,"n":3}`)
	v.send(`{"t":"touch","phase":"up","x":0.62,"y":0.5,"id":1,"n":4}`)
	v.send(`{"t":"touch","phase":"down","x":0.63,"y":0.5,"id":1,"n":5}`)
	time.Sleep(3 * second)
	d = e.back(p, 2)
	e.eventually("the finger that is up", d.has(`{"t":"touch","phase":"up","x":0.61,"y":0.5,"id":0}`))
	if d.has(`"id":1`)() || d.has("gone")() {
		t.Errorf("the other one is down: %v", d.all())
	}
}

// The visitor sees the phone directly. The line of the machine to here breaks, and he notices nothing.
func TestBack_DirectWayGoesOn(t *testing.T) {
	e := newBack(t)
	e.gate.answer.Direct, e.gate.answer.Stun = true, []string{"stun.example:3478"}
	p := e.pod()
	v, d := e.phone(p, p)
	e.goes(v, d, 1)
	was := len(v.all())
	_ = d.conn.CloseNow()
	time.Sleep(20 * second)
	if got := v.all()[was:]; len(got) != 0 {
		t.Errorf("he is told %v", got)
	}
	d = e.back(p, 2)
	e.eventually("the state", func() bool { return len(v.all()) >= was+2 })
	v.send(`{"t":"touch","phase":"move","x":0.44,"y":0.5,"id":0,"n":7}`) // his finger is down since then
	e.eventually("what he does", d.has("0.44"))
	if d.has("gone")() {
		t.Error("the device ends the direct way")
	}
	if got := v.about("ways"); len(got) != 1 {
		t.Errorf("ways: %v", got)
	}

	// While it is away he goes back to the relay. Now he has to know.
	if times := e.nobodyCould(); len(times) != 0 {
		t.Errorf("he could use it all the time: %v", times)
	}
	_ = d.conn.CloseNow()
	time.Sleep(3 * second)
	v.send(wayOf(1, "relay"))
	e.eventually("he is told", v.has(isMissing))
	d = e.back(p, 3)
	e.eventually("the device ends what is left of it", d.has(`{"t":"gone"}`))
	e.shows(v, d, 2)
	v.send(`{"t":"direct","try":2}`)
	e.eventually("he may try again", d.has(`"t":"direct","try":2`))
}

// A program of today, which makes no second key, against this relay: as before. And this program with a
// build-gateway of before, which knows nothing of the key: it must not get the field.
func TestBack_OlderOnes(t *testing.T) {
	e := newBack(t)
	p := e.pod()
	v, d := e.running(p, p)
	_ = d.conn.CloseNow()
	v.closes("a program of today", websocket.StatusNormalClosure)
	e.endsWith(control.DeviceLost)

	e = newEnv(t)
	g := &old{gateway: e.gate}
	p = e.pod(func(o *Options) { o.Control = g })
	v = e.visitor(p)
	e.eventually("the state", v.has("demo"))
	d = e.device(p)
	d.send(helloOf(1))
	e.eventually("it is there", d.has("keyframe"))
	_ = d.show(1, true, 10)
	e.eventually("the picture", v.saw(1))
	time.Sleep(12 * second)
	_ = d.conn.CloseNow()
	v.closes("a build-gateway of before", websocket.StatusNormalClosure)
	e.endsWith(control.DeviceLost)
	if v.has(isMissing)() || d.has("kept")() {
		t.Errorf("%v %v", v.all(), d.all())
	}

	// The new build-gateway comes while the phone runs. The first key was spent without the hash of the second one, so
	// this machine cannot come back. Nobody waits for it.
	e = newEnv(t)
	p = e.pod()
	v = e.visitor(p)
	e.eventually("the state", v.has("demo"))
	d = e.device(p)
	d.send(helloOf(1))
	e.eventually("it is there", d.has("keyframe"))
	_ = d.show(1, true, 10)
	e.eventually("the picture", v.saw(1))
	e.eventually("the key is spent", e.gate.wasSpent)
	e.gate.do(func() { e.gate.answer.Returns = true })
	time.Sleep(12 * second)
	_ = d.conn.CloseNow()
	v.closes("a build-gateway that is new since", websocket.StatusNormalClosure)
	e.endsWith(control.DeviceLost)
	if v.has(isMissing)() || d.has("kept")() {
		t.Errorf("%v %v", v.all(), d.all())
	}
}

// old is a build-gateway that takes no field that it does not know.
type old struct {
	*gateway
	field error // what it says to one
	isNew atomic.Bool
}

func (g *old) Hold(ctx context.Context, id string, r control.Request) (*control.Answer, error) {
	if g.isNew.Load() {
		return g.gateway.Hold(ctx, id, r)
	}
	if r.AgainSHA256 != "" || r.Gaps != nil {
		return nil, cmp.Or(g.field, control.ErrUnknown)
	}
	a, err := g.gateway.Hold(ctx, id, r)
	if a != nil {
		a.Returns, a.Had, a.Again, a.Before, a.AwaySince = false, false, false, "", nil
	}
	return a, err
}
