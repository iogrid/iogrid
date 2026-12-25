package wire

import (
	"maps"
	"slices"
	"time"
)

// Order puts what the visitor does into one row. While a direct way is tried or in use, the page numbers
// each thing and sends it over both ways: directly, where it is there sooner and may be lost, and through
// the relay, where all of it comes, in its order. So nothing is done twice, nothing is lost when the direct
// way dies, and nobody has to notice that first. What is ahead of its turn waits for the relay.
//
// The visitor has a second way in here, so it also counts the fingers: when he is gone all go up, also
// one that the relay has never heard of.
type Order struct {
	last  uint32
	early map[uint32]Message
	gap   uint32     // the one that was missing at the last Skip
	down  [2]Message // the last touch of a finger; without a T it is up
}

// most is how far the direct way may be ahead: 2 s of all that a visitor may do.
const most = 2 * HandsASecond

// Begin is with each `direct` of the relay: from here on the numbers begin with 1.
func (o *Order) Begin() { o.last, o.early = 0, nil }

// Relay takes a message that came through the relay and gives what is to be done now. One without a
// number is done at once: the page tries no direct way, or the relay itself lifts a finger.
func (o *Order) Relay(m Message) (now []Message) {
	if m.N == 0 {
		return o.does(now, m)
	}
	if m.N <= o.last {
		return nil
	}
	// The relay keeps the order. What it leaves out before this one will not come any more.
	for len(o.early) > 0 && o.last+1 < m.N {
		o.last++
		if e, ok := o.early[o.last]; ok {
			delete(o.early, o.last)
			now = o.does(now, e)
		}
	}
	o.last = m.N
	delete(o.early, m.N)
	return o.waiting(o.does(now, m))
}

// Direct takes a message that came over the direct way.
func (o *Order) Direct(m Message) []Message {
	switch {
	case m.N <= o.last || m.N-o.last > most:
		return nil
	case m.N > o.last+1:
		if o.early == nil {
			o.early = map[uint32]Message{}
		}
		o.early[m.N] = m
		return nil
	}
	o.last = m.N
	return o.waiting(o.does(nil, m))
}

// Skip is for a time without the relay, which else brings what the direct way has lost. It is called again and
// again. What is still missing at the next call is given up, and what came after it is done.
func (o *Order) Skip() []Message {
	if len(o.early) == 0 || o.gap != o.last+1 {
		o.gap = o.last + 1
		return nil
	}
	o.last = slices.Min(slices.Collect(maps.Keys(o.early))) - 1
	return o.waiting(nil)
}

// Gone lifts the fingers of a visitor who is not there any more.
func (o *Order) Gone() (now []Message) {
	now = o.Lift()
	o.early = nil // but not the numbers: a copy of what is done already may still be on its way
	return now
}

// Lift is for a time in which nobody knows whether he has lifted them himself.
func (o *Order) Lift() (now []Message) {
	for _, m := range o.down {
		if m.T != "" {
			m.Phase, m.N = "up", 0
			now = o.does(now, m)
		}
	}
	return now
}

// waiting adds those that came early and whose turn it is.
func (o *Order) waiting(now []Message) []Message {
	for {
		m, ok := o.early[o.last+1]
		if !ok {
			return now
		}
		o.last++
		delete(o.early, o.last)
		now = o.does(now, m)
	}
}

// does leaves out what comes too late: he does not want it any more, and what is under his finger may be something else by now.
// Only a finger always goes up.
func (o *Order) does(now []Message, m Message) []Message {
	if m.Phase != "up" && !m.Till.IsZero() && time.Now().After(m.Till) {
		return now
	}
	if m.T == "touch" && m.ID >= 0 && m.ID < len(o.down) {
		if m.Phase != "down" && o.down[m.ID].T == "" {
			return now // it is up. The relay did not know that yet, or its `down` was lost
		}
		if o.down[m.ID] = m; m.Phase == "up" {
			o.down[m.ID] = Message{}
		}
	}
	return append(now, m)
}
