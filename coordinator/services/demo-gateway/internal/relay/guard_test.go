package relay

import (
	"context"
	"net/http"
	"testing"

	"github.com/coder/websocket"
)

// These guard what the other tests about a broken line let through.

// Without this header the program lets the app into the phone before its first key is spent (demo-device/internal/line).
func TestGuard_SaysKept(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"a build-gateway that keeps the hash": "yes", "one of before": ""} {
		e := newBack(t)
		if want == "" {
			e.gate.answer.Returns = false
		}
		conn, res, err := dial(e.pod(), "device", http.Header{"Authorization": {"Bearer " + deviceKey}})
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.CloseNow()
		if got := res.Header.Get(saysKept); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// build-gateway is away for longer than a pod may take to stop. The machine hears "connect again", and not "it is over": that ends it.
func TestGuard_CutOff(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	p := e.pod()
	v, d := e.phone(p, p)
	e.gate.do(func() { e.gate.away = true })
	ctx, cancel := context.WithTimeout(bg, 20*second)
	defer cancel()
	p.Stop(ctx)
	d.closes("the machine", websocket.StatusServiceRestart)
	v.closes("the visitor", websocket.StatusServiceRestart)
}

// Two breaks while he stays on the page: he reads it both times.
func TestGuard_SecondBreak(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	p := e.pod()
	v, d := e.phone(p, p)
	for line := 2; line < 4; line++ {
		_ = d.conn.CloseNow()
		e.eventually("he is told", func() bool { return v.last("state") == isMissing })
		d = e.back(p, line)
		e.eventually("it is back", func() bool { return v.last("state") == isRunning })
	}
}

// After a roll-out the machine is there first. The visitor's key has to be known all the same when build-gateway is away later.
func TestGuard_MachineFirst(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	a := e.pod()
	_, _ = e.phone(a, a)
	b := e.pod()
	e.stops(a, 20*second)
	d := e.back(b, 2)
	e.eventually("the new pod has it", d.has("keyframe"))
	v := e.visitor(b)
	e.shows(v, d, 2)
	e.gate.do(func() { e.gate.away = true })
	_ = v.conn.CloseNow()
	v = e.visitor(b)
	e.shows(v, d, 3)
}
