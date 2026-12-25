package relay

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

// helloOf is the hello of a program that can come back, in its connection with this number.
func helloOf(line int) string {
	return fmt.Sprintf(`%s,"direct":true,"again":%q,"line":%d}`, strings.TrimSuffix(hello, "}"), control.Hash(secondKey), line)
}

const (
	isRunning = `{"t":"state","state":"running"}`
	isMissing = `{"t":"state","state":"reconnecting"}`
)

// newBack is a build-gateway that gives a device two minutes to come back.
func newBack(t *testing.T) *env {
	e := newEnv(t)
	e.gate.answer.ReturnSeconds, e.gate.answer.State.State = 120, "starting"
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

// The line of the machine breaks: for a second, for 90 seconds, for longer than two minutes. It comes
// through another pod than the visitor.
func TestBack_LineBreaks(t *testing.T) {
	for _, away := range []time.Duration{1, 90, 130} {
		t.Run(fmt.Sprint(int(away), " seconds"), func(t *testing.T) {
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
				v.closes("the phone ends", websocket.StatusNormalClosure)
				if took := time.Since(from); took < 120*second {
					t.Errorf("after %d seconds", took/second)
				}
				e.endsWith(control.DeviceLost)
				return
			}
			time.Sleep(away*second - time.Since(from))
			e.notOver("while it is away")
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

// The machine of a phone that has moved to this pod never comes.
func TestBack_NeverComes(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	a := e.pod()
	_, _ = e.phone(a, a)
	b := e.pod()
	e.stops(a, 20*second)
	v, from := e.visitor(b), time.Now()
	e.eventually("he reads why there is nothing", v.has(isMissing))
	v.closes("the end", websocket.StatusNormalClosure)
	if took := time.Since(from); took < 115*second || took > 140*second {
		t.Errorf("after %d seconds", took/second)
	}
	e.endsWith(control.DeviceLost)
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
	// He is not the visitor of this phone.
	other := e.dial(p, "view", nil)
	go other.read()
	other.send(`{"t":"view","key":"another"}`)
	other.closes("somebody else", websocket.StatusServiceRestart)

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
	e.gate.do(func() { e.gate.away = false })
	d.closes("now another pod can have it", websocket.StatusServiceRestart)
	<-stopped
	b := e.pod()
	d, v = e.back(b, 4), e.visitor(b)
	e.shows(v, d, 6)
	e.notOver("after all that")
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
}

// old is a build-gateway that takes no field that it does not know.
type old struct{ *gateway }

func (g *old) Hold(ctx context.Context, id string, r control.Request) (*control.Answer, error) {
	if r.AgainSHA256 != "" {
		return nil, control.ErrUnknown
	}
	a, err := g.gateway.Hold(ctx, id, r)
	if a != nil {
		a.Had, a.Again, a.Before = false, false, ""
	}
	return a, err
}
