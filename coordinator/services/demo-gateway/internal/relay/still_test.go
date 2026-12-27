package relay

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
)

// What a program asks of the phone of its owner (ADR 0013).

var helloStill = strings.TrimSuffix(hello, "}") + `,"still":["picture"]}`

// tells is an answer with a picture of this size.
func (c *end) tells(id uint32, size int) {
	c.t.Helper()
	if err := c.conn.Write(bg, websocket.MessageBinary, picture(3, id, false, size)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *end) seen() []uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.pictures)
}

// The answer comes once, to the question that it is for, in its order between the messages, also through another pod. The film goes on beside
// it: each picture arrives (end.read looks for one that lacks the one before), the numbers of both follow each other here.
func TestStill_OneAnswerForEachQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	v, d := e.running(e.pod(), e.pod())
	d.send(helloStill)
	e.eventually("the page hears what the phone can", v.has(`"still":["picture"]`))
	if err := d.show(2, true, 1000); err != nil {
		t.Fatal(err)
	}
	d.tells(3, 100) // nobody has asked
	v.send(`{"t":"still","id":3,"of":["picture","sound"]}`)
	e.eventually("the question", d.has(`{"t":"still","id":3,"of":["picture"]}`))
	d.tells(9, 100) // to another one
	d.tells(3, 300_000)
	d.tells(3, 100) // once more
	for n := range uint32(20) {
		if err := d.show(4+n, false, 3000); err != nil {
			t.Fatal(err)
		}
	}
	e.eventually("the film goes on", v.saw(23))
	want := []uint32{1, 2, 3}
	for n := range uint32(20) {
		want = append(want, 4+n)
	}
	if got := v.seen(); !slices.Equal(got, want) || v.wrong != "" {
		t.Errorf("he got %v, want %v; %s", got, want, v.wrong)
	}
	v.send(`{"t":"start","id":1,"app":"org.example.shop"}`)
	e.eventually("an app by its name", d.has(`{"t":"start","id":1,"app":"org.example.shop"}`))
	d.send(`{"t":"start","id":1,"is":"opened"}`)
	e.eventually("what became of it", v.has(`{"t":"start","id":1,"is":"opened"}`))
	if strings.Contains(e.logs.String(), "org.example.shop") {
		t.Error("the app stands in the log")
	}
}

// Whoever comes next does not get the answer to a question of the one before.
func TestStill_NotForTheNextOne(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := e.pod()
	v, d := e.running(p, p)
	d.send(helloStill)
	e.eventually("the page hears what the phone can", v.has(`"still"`))
	v.send(`{"t":"still","id":5}`)
	e.eventually("the question", d.has(`{"t":"still","id":5,"of":[]}`))
	next := e.visitor(p)
	v.closes("the one before", 4409)
	e.eventually("the next one sees the phone", next.has(`"still"`))
	d.tells(5, 100)
	if err := d.show(6, true, 100); err != nil {
		t.Fatal(err)
	}
	e.eventually("the film", next.saw(6))
	if got := next.seen(); slices.Contains(got, 5) {
		t.Errorf("he got %v", got)
	}
}

// A device of before, and a phone that is locked to one app, never hear of it.
func TestStill_NotForADeviceThatDoesNotKnowIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := e.pod()
	v, d := e.running(p, p)
	v.send(`{"t":"still","id":1,"of":["picture"]}`)
	v.send(`{"t":"start","id":1,"app":"org.example.shop"}`)
	v.send(`{"t":"key","key":"enter"}`)
	e.eventually("what he does next", d.has(`"enter"`))
	if d.has("still")() || d.has("start")() {
		t.Errorf("the device hears %v", d.all())
	}
}

// Whoever only looks uses the phone, too: a program that reads a page for a while keeps it open.
func TestStill_IsATouch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.gate.answer.IdleSeconds = 31
	p := e.pod()
	v, d := e.running(p, p)
	d.send(helloStill)
	e.eventually("the page hears what the phone can", v.has(`"still"`))
	for end := time.Now().Add(45 * second); time.Now().Before(end); time.Sleep(5 * second) {
		v.send(`{"t":"still","id":1}`)
	}
	if is := e.gate.state(); is.State == control.Ended {
		t.Fatalf("it ended with %q", is.Reason)
	}
	e.endsWith(control.Idle)
}

// The owner looks at the phone of a program on the website and goes: the program gets its whole time from there on. A visitor of a link gets
// none by going, and neither does a line that breaks.
func TestIdle_BeginsWhenTheOwnerHasGone(t *testing.T) {
	for _, c := range []struct {
		name, hello string
		closes      bool
		stays       bool
	}{
		{"the owner closes the page", helloStill, true, true},
		{"the line of the owner breaks", helloStill, false, false},
		{"a visitor of a link closes the page", hello, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.gate.answer.IdleSeconds = 40
			p := e.pod()
			v, d := e.running(p, p)
			d.send(c.hello)
			v.send(`{"t":"key","key":"enter"}`)
			e.eventually("his last touch", d.has(`"enter"`))
			last := time.Now()
			time.Sleep(25 * second)
			if c.closes {
				_ = v.conn.Close(websocket.StatusGoingAway, "")
			} else {
				_ = v.conn.CloseNow()
			}
			e.endsWith(control.Idle)
			if after := time.Since(last); (after > 60*second) != c.stays {
				t.Errorf("it ended %.0f s after his last touch", after.Seconds()/second.Seconds())
			}
		})
	}
}
