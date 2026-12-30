package vpn

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"
)

const (
	// places is how many connections are open at once through one computer, all devices of its owner together.
	// They have places of their own on its line and take none from the programs of customers (the contract,
	// section 4). Fewer than the line and the computer have for them, so that a question gets through as well
	// (Yes), and a connection that ends there a moment later than here is in nobody's way.
	places = 96
	// waitsFor is how long a connection waits for one of them. A phone that waits goes on loading, and one that
	// is refused at once shows a mistake.
	waitsFor = 10 * time.Second
)

// errGiveWay ends a connection whose place another device needs.
var errGiveWay = errors.New("another device of the same person has fewer connections")

// way is the way out through one computer, for all devices of its owner.
type way struct {
	has   []*claim // the connections with a place, in the order in which they got it
	waits []*claim // whoever has waited longest is the first
}

// claim is one connection that has a place or waits for one. Its fields but used are under the lock of the door.
type claim struct {
	dev   *device
	end   context.CancelCauseFunc // of the connection
	took  chan struct{}           // closed when it has a place
	gives bool                    // it was told to end, and its place is free in a moment
	used  atomic.Int64            // when something went through it last
}

func (c *claim) use() { c.used.Store(time.Now().UnixNano()) }

// place waits for a place on the way through a computer. `end` is called when the connection has to give it to
// another device. Whoever has a place calls free when the connection is over.
func (d *Door) place(ctx context.Context, computer string, dev *device, end context.CancelCauseFunc) (c *claim, free func(), err error) {
	c = &claim{dev: dev, end: end, took: make(chan struct{})}
	d.mu.Lock()
	w := d.ways[computer]
	if w == nil {
		w = &way{}
		if d.ways == nil {
			d.ways = map[string]*way{}
		}
		d.ways[computer] = w
	}
	w.waits = append(w.waits, c)
	w.deal()
	d.mu.Unlock()
	free = func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		w.has = without(w.has, c)
		w.waits = without(w.waits, c)
		w.deal()
		if len(w.has)+len(w.waits) == 0 {
			delete(d.ways, computer)
		}
	}
	late := time.NewTimer(waitsFor)
	defer late.Stop()
	select {
	case <-c.took:
		return c, free, nil
	case <-late.C:
		err = errMany
	case <-ctx.Done():
		err = context.Cause(ctx)
	}
	free()
	return nil, nil, err
}

func without(all []*claim, c *claim) []*claim {
	return slices.DeleteFunc(all, func(x *claim) bool { return x == c })
}

// deal gives the places away. The next one goes to the device that has the fewest, and there to the connection that
// has waited longest. When none is free, the device that has the most gives one up, if it then still has as many as
// the one that waits: the connection through which nothing has gone for the longest time. So one device may have all
// of them as long as it is alone, and whoever comes gets an equal part within a moment.
func (w *way) deal() {
	free, soon := places-len(w.has), 0
	have := map[*device]int{}
	for _, c := range w.has {
		if c.gives {
			soon++
		} else {
			have[c.dev]++
		}
	}
	for waits := slices.Clone(w.waits); len(waits) > 0; {
		next := slices.MinFunc(waits, func(a, b *claim) int { return have[a.dev] - have[b.dev] })
		if free == 0 && soon == 0 {
			from := w.richest(have)
			if have[from.dev] <= have[next.dev]+1 {
				return
			}
			from.gives = true
			from.end(errGiveWay)
			have[from.dev]--
			soon++
		}
		waits = without(waits, next)
		have[next.dev]++
		if free == 0 {
			soon-- // it waits for that one
			continue
		}
		free--
		w.waits = without(w.waits, next)
		w.has = append(w.has, next)
		next.use()
		close(next.took)
	}
}

// richest returns, of the device that has the most places, the connection that has been silent for the longest time.
func (w *way) richest(have map[*device]int) (silent *claim) {
	for _, c := range w.has {
		switch {
		case c.gives:
		case silent == nil, have[c.dev] > have[silent.dev],
			have[c.dev] == have[silent.dev] && c.used.Load() < silent.used.Load():
			silent = c
		}
	}
	return silent
}
