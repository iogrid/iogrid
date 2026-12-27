package relay

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
)

const (
	muscat = `{"t":"zone","name":"Asia/Muscat"}`
	tokyo  = `{"t":"zone","name":"Asia/Tokyo"}`
)

// The visitor waits for his phone in one pod, and the device comes to another one: it hears his time zone all the same, first of all.
func TestZone_BeforeTheDevice(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := e.pod(), e.pod()
	v := e.visitor(a)
	v.send(`{"t":"zone","name":"../../etc/passwd"}`)
	v.send(tokyo)
	v.send(muscat)
	v.send(`{"t":"zone","name":"UTC;id"}`)
	v.send(`{"t":"line"}`)
	e.eventually("the relay has read all of it", v.has(`{"t":"line","paces":true}`))
	d := e.device(b)
	d.send(hello)
	e.eventually("the last one", d.has(muscat))
	e.eventually("the relay asks for a key frame", d.has(`{"t":"keyframe"}`))
	if d.has("Tokyo")() || d.has("etc")() || d.has(";id")() || d.count(muscat) != 1 {
		t.Errorf("the device hears %v", d.all())
	}
	if e.logs.String() == "" || strings.Contains(e.logs.String(), "Muscat") {
		t.Error("where he is stands in the log")
	}
}

// One who has travelled, or who comes from another place, while the phone runs. And a device that comes back hears it again: what he has
// said meanwhile did not get to it.
func TestZone_WhileThePhoneRuns(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	p := e.pod()
	v, d := e.phone(p, p)
	if d.has("zone")() {
		t.Errorf("nobody has said a time zone, and the device hears %v", d.all())
	}
	v.send(muscat)
	e.eventually("his time zone", d.has(muscat))
	_ = d.conn.CloseNow()
	e.eventually("he is told", v.has(isMissing))
	v.send(tokyo)
	v.send(`{"t":"line"}`)
	e.eventually("the relay has read it", v.has(`{"t":"line","paces":true}`))
	d = e.back(p, 2)
	e.eventually("the new one", d.has(tokyo))
	if all := d.all(); slices.Index(all, `{"t":"gone"}`) > slices.Index(all, tokyo) || d.count(`{"t":"gone"}`) != 1 || d.has(muscat)() {
		t.Errorf("the device hears %v", all)
	}
	e.shows(v, d, 2)
}

// It is no touch: a page that is only open keeps no phone from its end.
func TestZone_IsNoTouch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.gate.answer.IdleSeconds = 31
	v, _ := e.running(e.pod(), e.pod())
	go func() {
		for v.conn.Write(bg, websocket.MessageText, []byte(muscat)) == nil {
			time.Sleep(second)
		}
	}()
	e.endsWith(control.Idle)
}
