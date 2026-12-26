package relay

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A router starts anew, and nobody says that the line is dead. After six seconds he reads it, and what he does from then on goes
// nowhere: it would be done all at once when the line lives again.
func TestSilent_HeIsTold(t *testing.T) {
	t.Parallel()
	for name, elsewhere := range map[string]bool{"the machine is in this pod": false, "it comes through another pod": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newBack(t)
			has := e.pod()
			door := has
			if elsewhere {
				door = e.pod()
			}
			v, d := e.phone(has, door)
			time.Sleep(10 * second)
			if v.has(isMissing)() {
				t.Fatal("a line that lives, and he is told that it does not")
			}
			v.send(`{"t":"touch","phase":"down","x":0.11,"y":0.5,"id":0}`)
			e.eventually("his finger", d.has("0.11"))
			if elsewhere {
				d.mute.Store(true) // the other pod still gets its answers
			} else {
				d.deaf.Store(true)
				v.send(`{"t":"keyframe"}`) // the one that it still reads
			}
			from := time.Now()
			e.eventually("he is told", v.has(isMissing))
			if took := time.Since(from); took < 3*second || took > 9*second {
				t.Errorf("after %d seconds", took/second)
			}
			v.send(`{"t":"touch","phase":"move","x":0.12,"y":0.5,"id":0}`)
			v.send(`{"t":"touch","phase":"up","x":0.13,"y":0.5,"id":0}`)
			v.send(`{"t":"touch","phase":"down","x":0.14,"y":0.5,"id":0}`)
			v.send(`{"t":"text","text":"what he types"}`)
			v.send(`{"t":"quality","kbps":777}`)
			time.Sleep(time.Second / 10)
			d.mute.Store(false)
			d.deaf.Store(false)
			e.eventually("the state of the phone again", func() bool { return v.last("state") == isRunning })
			e.eventually("what is not about the app gets there", d.has("777"))
			if !d.has("0.13")() || d.has("0.12")() || d.has("0.14")() || d.has("what he types")() {
				t.Errorf("it gets %v", d.all())
			}
			e.shows(v, d, 2)
			if times := e.nobodyCould(); len(times) != 1 || times[0] < 6 || times[0] > 14 {
				t.Errorf("nobody could use it for %v seconds", times)
			}
			e.notOver("after that")
		})
	}
}

// While he sees the phone directly it does not matter whether this line lives.
func TestSilent_DirectWay(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	e.gate.answer.Direct, e.gate.answer.Stun = true, []string{"stun.example:3478"}
	p := e.pod()
	v, d := e.phone(p, p)
	e.goes(v, d, 1)
	was := len(v.all())
	d.deaf.Store(true)
	v.send(`{"t":"touch","phase":"down","x":0.21,"y":0.5,"id":0,"n":1}`)
	time.Sleep(10 * second)
	v.send(`{"t":"touch","phase":"down","x":0.22,"y":0.5,"id":1,"n":2}`)
	time.Sleep(second)
	d.deaf.Store(false)
	e.eventually("the machine sees itself what is too late", d.has("0.22"))
	if got := v.all()[was:]; len(got) != 0 {
		t.Errorf("he is told %v", got)
	}
	if times := e.nobodyCould(); len(times) != 0 {
		t.Errorf("he could use it all the time: %v", times)
	}
}

// The machine sees when he did something, also when all of it comes at once.
func TestLate_TheNumbers(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	p := e.pod()
	v, d := e.phone(p, p)
	at := func(n int) int {
		d.mu.Lock()
		defer d.mu.Unlock()
		ms, err := strconv.Atoi(stamp.FindStringSubmatch(d.stamps[n])[1])
		if err != nil {
			t.Fatal(err)
		}
		return ms
	}
	numbers := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.stamps)
	}
	if n := numbers(); n < len(d.all()) || at(0) < 1 {
		t.Fatalf("%d numbers", n)
	}
	first := numbers()
	d.deaf.Store(true)
	from := time.Now()
	for n := range 5 {
		v.send(fmt.Sprintf(`{"t":"text","text":"text %d"}`, n))
		time.Sleep(second)
	}
	took := int(time.Since(from) / time.Millisecond)
	d.deaf.Store(false)
	e.eventually("all of it", d.has("text 4"))
	if last := at(numbers() - 1); last-at(first) < took*3/5 || last > int(time.Since(from)/time.Millisecond)+60_000 {
		t.Errorf("from %d to %d ms, and he needed %d", at(first), last, took)
	}
	for n := range numbers() - 1 {
		if at(n) > at(n+1)+20 {
			t.Errorf("%d ms, and then %d", at(n), at(n+1))
		}
	}

	// It counts from when he did it, and not from when it could be written. The clocks go on meanwhile.
	it := p.here(demoID).device
	it.mu.Lock()
	v.send(`{"t":"text","text":"behind something else"}`)
	time.Sleep(5 * second)
	it.mu.Unlock()
	e.eventually("it is written", d.has("behind something else"))
	d.mu.Lock()
	n := slices.IndexFunc(d.stamps, func(m string) bool { return strings.Contains(m, "behind something else") })
	d.mu.Unlock()
	if at(n) >= at(n-1) {
		t.Errorf("%d ms, and the clock before it %d", at(n), at(n-1))
	}

	// A program of before gets none of this.
	e = newBack(t)
	p = e.pod()
	_, d = e.running(p, p)
	time.Sleep(5 * second)
	if numbers() != 0 || d.has("clock")() {
		t.Errorf("a program of before gets %v and %v", d.stamps, d.all())
	}
}

// The line is so bad that not even the hello comes in time. That ends no phone: 4408 would, in a machine of before.
func TestLate_Hello(t *testing.T) {
	t.Parallel()
	e := newBack(t)
	p := e.pod()
	v, d := e.phone(p, p)
	_ = d.conn.CloseNow()
	e.eventually("he is told", v.has(isMissing))
	e.deviceWith(p, secondKey).closes("no hello", websocket.StatusServiceRestart)
	e.shows(v, e.back(p, 2), 2)
}
