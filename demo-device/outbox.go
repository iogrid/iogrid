package main

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// A picture that is older than this when its turn comes shows the visitor the past.
const tooOld = 500 * time.Millisecond

type parcel struct {
	data    []byte
	picture bool // of the film
	still   bool // an answer with a picture in it
	at      time.Time
}

// outbox is what waits for the connection. A message waits as long as it takes; a picture does not.
// When the connection is slower than the pictures, those that wait are dropped, and because each of
// them builds on the one before, all others too until the next key frame.
type outbox struct {
	mu      sync.Mutex
	waiting []parcel
	more    chan struct{}
	needKey bool
	asked   bool // for that key frame
	alone   bool // there is no connection
	now     func() time.Time
	// late is called when the connection is slower than the pictures.
	late func()
	// key asks for a key frame: when the connection has taken all that waited, not before, or the
	// key frame would be the next one that comes too late.
	key func()

	sent, dropped int
	bytes         int64
}

func newOutbox(late, key func()) *outbox {
	return &outbox{more: make(chan struct{}, 1), now: time.Now, late: late, key: key}
}

func (o *outbox) message(data []byte) {
	o.mu.Lock()
	o.waiting = append(o.waiting, parcel{data: data})
	o.mu.Unlock()
	o.wake()
}

// still is the answer to a question. It waits like a message, and takes the place of one before it that still waits.
func (o *outbox) still(data []byte) {
	o.mu.Lock()
	o.waiting = append(slices.DeleteFunc(o.waiting, func(p parcel) bool { return p.still }), parcel{data: data, still: true})
	o.mu.Unlock()
	o.wake()
}

func (o *outbox) picture(data []byte, key bool) {
	o.mu.Lock()
	if o.alone { // that is not a slow line
		o.dropped++
		o.mu.Unlock()
		return
	}
	now := o.now()
	behind := false
	for _, p := range o.waiting {
		if p.picture {
			behind = now.Sub(p.at) > tooOld
			break
		}
	}
	tooLarge := len(data) > wire.MaxPicture
	switch {
	case key && !tooLarge:
		// Nobody needs the ones before it any more.
		o.drop()
		o.needKey, o.asked = false, false
	case behind || tooLarge:
		o.drop()
		o.needKey, o.asked = true, false
	}
	if o.needKey {
		o.dropped++
	} else {
		o.waiting = append(o.waiting, parcel{data: data, picture: true, at: now})
	}
	o.mu.Unlock()
	if behind || tooLarge {
		o.late()
	}
	o.wake()
}

// drop takes the pictures out. The messages stay, in their order.
func (o *outbox) drop() {
	kept := o.waiting[:0]
	for _, p := range o.waiting {
		if p.picture {
			o.dropped++
		} else {
			kept = append(kept, p)
		}
	}
	clear(o.waiting[len(kept):])
	o.waiting = kept
}

// restart is for a new connection: it begins with these messages, and then with a key frame.
func (o *outbox) restart(first ...[]byte) {
	o.mu.Lock()
	o.waiting = nil
	for _, m := range first {
		o.waiting = append(o.waiting, parcel{data: m})
	}
	o.needKey, o.asked, o.alone = true, false, false
	o.mu.Unlock()
	o.wake()
}

// lost is for the time without a connection: nothing waits for the next one.
func (o *outbox) lost() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.drop()
	o.alone = true
}

// rest is for the time in which the pictures go directly: none waits here, and nobody asks for one.
func (o *outbox) rest() { o.pictures(true) }

// again begins with the next key frame.
func (o *outbox) again() { o.pictures(false) }

func (o *outbox) pictures(rest bool) {
	o.mu.Lock()
	o.drop()
	o.needKey, o.asked = true, rest
	o.mu.Unlock()
	o.wake()
}

func (o *outbox) wake() {
	select {
	case o.more <- struct{}{}:
	default:
	}
}

// take waits for the next parcel.
func (o *outbox) take(ctx context.Context) (parcel, error) {
	for {
		o.mu.Lock()
		if len(o.waiting) > 0 && o.waiting[0].picture && o.now().Sub(o.waiting[0].at) > tooOld {
			// The connection stood still. The visitor does not see the past after that, but what is now.
			o.drop()
			o.needKey, o.asked = true, false
		}
		if len(o.waiting) > 0 {
			p := o.waiting[0]
			o.waiting[0] = parcel{}
			o.waiting = o.waiting[1:]
			if p.picture {
				o.sent++
				o.bytes += int64(len(p.data))
			}
			o.mu.Unlock()
			return p, nil
		}
		ask := o.needKey && !o.asked
		o.asked = o.asked || ask
		o.mu.Unlock()
		if ask {
			o.key()
		}
		select {
		case <-o.more:
		case <-ctx.Done():
			return parcel{}, ctx.Err()
		}
	}
}

func (o *outbox) counts() (sent, dropped int, bytes int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.sent, o.dropped, o.bytes
}

// The limits of the message quality, and what is right for most connections. 800 x 1744 with text
// in it is sharp from about 2000 kbit/s on.
const (
	leastKbps = 200
	usualKbps = 2500
	mostKbps  = 6000
)

// pace says how many bits the pictures may have: what the visitor asks for, less while the
// connection does not carry that, and then slowly up again.
type pace struct {
	mu      sync.Mutex
	asked   int
	now     int
	changed time.Time
}

func newPace() *pace { return &pace{asked: usualKbps, now: usualKbps} }

// ask is what the visitor or his line can take. While the line from here to the relay carries less, that goes on.
func (p *pace) ask(kbps int, at time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = min(mostKbps, max(leastKbps, kbps))
	if p.now > p.asked || at.Sub(p.changed) > 5*time.Second {
		p.now = p.asked
	}
	return p.now
}

// less is after pictures were dropped. What was in the way of one drop may cause a second one, so
// it goes down once a second at most.
func (p *pace) less(at time.Time) (kbps int, changed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at.Sub(p.changed) < time.Second {
		return p.now, false
	}
	p.changed = at
	before := p.now
	p.now = max(leastKbps, p.now*7/10)
	return p.now, p.now != before
}

// again is asked now and then: after five seconds without a drop a little more is tried.
func (p *pace) again(at time.Time) (kbps int, changed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.now == p.asked || at.Sub(p.changed) < 5*time.Second {
		return p.now, false
	}
	p.changed = at
	p.now = min(p.asked, p.now*12/10)
	return p.now, true
}

// wish is what the visitor has asked for, whatever the connection to the relay carries.
func (p *pace) wish() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked
}

func (p *pace) kbps() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now
}
