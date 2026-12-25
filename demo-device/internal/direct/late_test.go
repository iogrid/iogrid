package direct

import (
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

func TestDelay(t *testing.T) {
	var d delay
	start := time.Now()
	ago := time.Hour // this clock began much earlier than that of the relay
	const second = time.Second
	is := func(what string, relay, here, want time.Duration) {
		t.Helper()
		if got := d.of(int64(relay/time.Millisecond), start.Add(ago+here)); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	is("the first one", 1*second, 1200*time.Millisecond, 0)
	is("a faster one", 2*second, 2100*time.Millisecond, 0)
	is("one that was held up", 3*second, 6100*time.Millisecond, 3*second)
	is("after that", 7*second, 7200*time.Millisecond, 100*time.Millisecond)
	// Nothing comes for 40 seconds, and then all at once.
	for _, at := range []time.Duration{8, 20, 47} {
		is("after a line that stood still", at*second, 48100*time.Millisecond, (48-at)*second)
	}
	for at := 50 * second; at < 100*second; at += 2 * second {
		is("later", at, at+100*time.Millisecond, 0)
	}
	// This clock jumps by an hour.
	ago += time.Hour
	is("a clock that jumps", 100*second, 100*second, time.Hour-100*time.Millisecond)
	for at := 102 * second; at < 165*second; at += 2 * second {
		_ = d.of(int64(at/time.Millisecond), start.Add(ago+at))
	}
	is("a minute later", 165*second, 165*second, 0)
	is("one that is held up then", 166*second, 169*second, 3*second)
}

// A line stood still, and all that he did in that time comes at once. What is older than two seconds is not done any more, but a finger
// always goes up.
func TestRelayed_TooLate(t *testing.T) {
	p := &madeUp{}
	w := New(p, p.logf)
	defer w.Close()
	take := func(m wire.Message) { w.Relayed(m) }
	key := func(name string, at int64, n uint32) wire.Message {
		return wire.Message{T: "key", Key: name, At: at, N: n}
	}
	touch := func(phase string, id int, at int64) wire.Message {
		return wire.Message{T: "touch", Phase: phase, ID: id, At: at}
	}
	take(touch("down", 0, 20_000)) // this one was fast
	take(key("tab", 17_900, 0))
	take(touch("down", 1, 17_900))
	take(touch("up", 1, 17_950))
	take(touch("up", 0, 17_950))
	take(wire.Message{T: "text", Text: "x", At: 17_950})
	take(key("enter", 18_500, 0))
	want := []string{"touchdown", "touchup", "keyenter"}
	if !slices.Equal(p.did, want) {
		t.Errorf("%q, want %q", p.did, want)
	}
	if len(p.log) != 1 || p.log[0] != "what the visitor does comes 2.1 s late, and is not done" {
		t.Errorf("the log: %q", p.log)
	}
	// With numbers: one that was too late is not done when its copy comes the other way.
	w.order.Begin()
	take(key("escape", 17_000, 1))
	take(key("tab", 19_900, 2))
	w.do(w.order.Direct(key("escape", 0, 1)))
	if want = append(want, "keytab"); !slices.Equal(p.did, want) {
		t.Errorf("%q, want %q", p.did, want)
	}
	// A relay of before says nothing about the time.
	take(key("delete", 0, 0))
	if want = append(want, "keydelete"); !slices.Equal(p.did, want) {
		t.Errorf("%q, want %q", p.did, want)
	}
	// The numbers begin anew with each connection.
	w.Lost()
	w.Back()
	take(key("tab", 1, 0))
	if want = append(want, "keytab"); !slices.Equal(p.did, want) {
		t.Errorf("%q, want %q", p.did, want)
	}
}
