package relay

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// He presses "End" while build-gateway is away, and the line of the machine too. The phone runs on, and is paid for, until one of
// them hears it. So he reads that it is over when one has, and not before.
func TestEnd_NobodyHearsIt(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"the machine", "build-gateway"} {
		t.Run(first+" is back first", func(t *testing.T) {
			t.Parallel()
			e := newBack(t)
			metrics := prometheus.NewRegistry()
			p := e.pod(func(o *Options) { o.Registerer = metrics })
			v, d := e.phone(p, p)
			e.gate.do(func() { e.gate.away = true })
			_ = d.conn.CloseNow()
			e.eventually("he is told that the line is broken", v.has(isMissing))
			v.send(`{"t":"end"}`)
			isOver := func() bool { return is(v.last("demo"), "state") == control.Ended }
			time.Sleep(40 * second) // the lease is 15
			if isOver() {
				t.Error("he reads that it is over, and it runs")
			}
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
			if first == "the machine" {
				d = e.back(p, 2)
				d.closes("it hears that it is over", websocket.StatusNormalClosure)
				v.closes("then he does", websocket.StatusNormalClosure)
				if got := device(); got != http.StatusServiceUnavailable {
					t.Errorf("the machine comes once more, while nobody can say anything: %d", got)
				}
			}
			e.gate.do(func() { e.gate.away = false })
			e.endsWith(control.EndedByVisitor)
			v.closes("he hears it", websocket.StatusNormalClosure)
			if got := v.last("demo"); !isOver() || !strings.Contains(got, control.EndedByVisitor) {
				t.Errorf("he reads %s", got)
			}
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
		})
	}
}

// The machine is there, and only build-gateway is away: it ends at once. When its line is dead and nobody has noticed that yet, it ends
// as soon as it is back.
func TestEnd_WithoutBuildGateway(t *testing.T) {
	t.Parallel()
	for name, dead := range map[string]bool{"its line lives": false, "its line is dead": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newBack(t)
			p := e.pod()
			v, d := e.phone(p, p)
			e.gate.do(func() { e.gate.away = true })
			d.deaf.Store(dead)
			if dead {
				time.Sleep(4 * second) // it still reads one more message
			}
			from := time.Now()
			v.send(`{"t":"end"}`)
			if dead {
				time.Sleep(20 * second)
				if is(v.last("demo"), "state") == control.Ended {
					t.Error("he reads that it is over, and it runs")
				}
				d = e.backToItsEnd(p, 2)
			}
			d.closes("the machine", websocket.StatusNormalClosure)
			v.closes("the visitor", websocket.StatusNormalClosure)
			if took := time.Since(from); !dead && took > 12*second {
				t.Errorf("after %d seconds", took/second)
			}
			e.gate.do(func() { e.gate.away = false })
			e.endsWith(control.EndedByVisitor)
		})
	}
}

// The machine comes through another pod. That one says yes for it before it has heard anything. So he reads that it is over when
// build-gateway has it.
func TestEnd_ThroughAnotherPod(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	has, door := e.pod(), e.pod()
	v, d := e.phone(has, door)
	e.gate.do(func() { e.gate.away = true })
	v.send(`{"t":"end"}`)
	d.closes("the machine", websocket.StatusNormalClosure)
	time.Sleep(20 * second)
	if is(v.last("demo"), "state") == control.Ended {
		t.Error("nobody knows that the machine has heard it")
	}
	e.gate.do(func() { e.gate.away = false })
	v.closes("the visitor", websocket.StatusNormalClosure)
	e.endsWith(control.EndedByVisitor)
}

// untilMoved does not answer the pod with the demo, until that knows that another one has it.
type untilMoved struct {
	*gateway
	pod func() *pod
}

func (g untilMoved) Hold(ctx context.Context, id string, r control.Request) (*control.Answer, error) {
	if s := g.pod().here(id); r.Epoch == 1 && s != nil && !s.hasMoved() && g.wasSpent() {
		return nil, fault.Away("no answer")
	}
	return g.gateway.Hold(ctx, id, r)
}

// He has pressed "End" in a pod that build-gateway does not answer, and the machine has come to another one. His word counts.
func TestEnd_InThePodThatHasLostIt(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	var a *pod
	a = e.pod(func(o *Options) { o.Control = untilMoved{e.gate, func() *pod { return a }} })
	b := e.pod()
	v := e.visitor(a)
	e.eventually("the state", v.has(`"t":"demo"`))
	d := e.device(a)
	d.send(helloOf(1))
	e.eventually("its key is spent", e.gate.wasSpent)
	time.Sleep(20 * second) // the lease
	_ = d.conn.CloseNow()
	e.eventually("he is told that the line is broken", v.has(isMissing))
	v.send(`{"t":"end"}`)
	time.Sleep(3 * second)
	e.notEnded("nobody has heard it")
	d = e.backToItsEnd(b, 2)
	e.endsWith(control.EndedByVisitor)
	d.closes("the machine", websocket.StatusNormalClosure)
}

func (e *env) notEnded(what string) {
	e.t.Helper()
	if st := e.gate.state(); st.State == control.Ended {
		e.t.Fatalf("%s: %s", what, st.Reason)
	}
}
