package relay

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

// The direct way between the visitor and the device (docs/contracts/demo-v1). This service lets the two find each other, and
// counts. It keeps all that decides how long a demo lasts: what the visitor does still comes here, and when his socket or the
// one of the device ends, the direct way ends.

// try is the last one of a visitor in this connection.
type try struct {
	number   int
	count    int  // of all in this connection
	on       bool // it is not over
	offered  bool
	answered bool
	named    [2]int // candidates: his, and those of the device
	direct   bool   // he sees the pictures that go directly
}

// These need the lock of the session, as all in this file but hand and gone.

// may takes down whether the direct way is switched on, and with which servers.
func (s *session) may(a *control.Answer) {
	s.direct, s.stun = a.Direct, append([]string{}, a.Stun...)
}

// sayWays tells the visitor when he may try, or may not any more.
func (s *session) sayWays() {
	v := s.viewer
	if v == nil || s.device == nil && v.try.direct {
		return // what he sees comes directly, also while the line of the device to here is away
	}
	may := s.direct && s.device != nil && s.device.direct.Load()
	if may == v.may {
		return
	}
	v.may = may
	s.toViewer(wire.MayTry(may, s.stun), false)
	if d := s.device; !may && v.try.on {
		s.over(v)
		if d != nil {
			end := &wire.Short{Kind: wire.Way, Out: wire.ByRelay(v.try.number)}
			go s.hand(context.Background(), d, v, end) // not here: a device may take its time
		}
	}
}

// fromHim returns what the device gets of a message about a try, nil for nothing.
func (s *session) fromHim(v *viewer, m *wire.Short) []byte {
	t := &v.try
	if m.Kind == wire.Direct {
		if !v.may || m.Try <= t.number || t.count == wire.Tries {
			return nil
		}
		if t.on {
			s.over(v)
		}
		*t = try{number: m.Try, count: t.count + 1, on: true}
		s.hub.count.tries.WithLabelValues("begun").Inc()
		return wire.Try(m.Try, m.GoesOn, s.stun)
	}
	if !t.on || m.Try != t.number {
		return nil
	}
	switch m.Kind {
	case wire.Answer:
		if !t.offered || t.answered {
			return nil
		}
		t.answered = true
	case wire.Candidate:
		if t.named[0]++; t.named[0] > wire.Candidates {
			return nil
		}
	case wire.Way:
		if !m.Direct {
			s.over(v)
			break
		}
		// The app counts as started from the first picture that went to him from here. Before that he cannot go over: his
		// own page could have the direct way while the app still starts, and nobody here would learn that it has.
		if !t.answered || t.direct || s.picture.IsZero() {
			return nil
		}
		t.direct = true
		v.line.rest()
		if v.flow.now() > 0 {
			s.rates(v.flow.asked()) // what the line to here carries is no limit for the direct way: that has its own
		}
		s.hub.count.tries.WithLabelValues("direct").Inc()
	}
	return m.Out
}

// fromIt passes on what the device says about a try, when it is the one that goes on.
func (s *session) fromIt(m *wire.Short) {
	if m.Kind == wire.Sent { // also after the end: these are the last ones
		s.hub.count.directPictures.Add(float64(m.Pictures))
		s.hub.count.directBytes.Add(float64(m.Bytes))
		return
	}
	v := s.viewer
	if v == nil || !v.try.on || v.try.number != m.Try {
		return
	}
	switch t := &v.try; m.Kind {
	case wire.Offer:
		if t.offered {
			return
		}
		t.offered = true
	case wire.Candidate:
		if t.named[1]++; !t.offered || t.named[1] > wire.Candidates {
			return
		}
	case wire.Way:
		if m.Direct { // only he can say what he sees
			return
		}
		s.over(v)
	}
	s.toViewer(m.Out, false)
}

// over is the end of a try while the visitor is still there: the pictures come through here.
func (s *session) over(v *viewer) {
	result := "failed"
	if v.try.direct {
		result = "lost"
	}
	s.hub.count.tries.WithLabelValues(result).Inc()
	if kbps := v.flow.now(); v.try.direct && kbps > 0 {
		s.rates(kbps)
	}
	v.try.on, v.try.direct = false, false
}

// rates tells the device how much the pictures may have. Only the last word counts.
func (s *session) rates(kbps int) {
	s.kbps = kbps
	if d := s.device; d != nil {
		d.kbps.Store(int32(kbps))
		select {
		case d.rate <- struct{}{}:
		default:
		}
	}
}

// ratesDevice is what tells it. No lock is held while it does: a device may take its time.
func (s *session) ratesDevice(ctx context.Context, d *device) {
	for {
		select {
		case <-d.rate:
			s.toDevice(ctx, d, wire.Kbps(int(d.kbps.Load())))
		case <-ctx.Done():
			return
		}
	}
}

// listener is who the device hears. It hears one visitor after the other: once it has something of the next one, or knows that
// one has gone, nothing of him comes any more. So a finger or a try of his never gets mixed up with those of the next.
type listener struct {
	direct atomic.Bool // the device said so in its hello

	mu      sync.Mutex // as long as something is written for him
	hears   *viewer
	left    bool                // he has gone
	fingers map[int]*wire.Short // of his that are down, as far as this connection has them
	part    bool                // it came back, and its line broke in the middle of what he did
}

// hand gives the device something of the visitor. It returns when it is written.
func (s *session) hand(ctx context.Context, d *device, v *viewer, m *wire.Short) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.hears == v && d.left, d.hears != nil && d.hears.number > v.number:
		return
	case d.hears != v:
		s.lets(ctx, d)
		d.hears, d.left, d.fingers = v, false, map[int]*wire.Short{}
	}
	if m.Kind == wire.Touch {
		switch {
		case m.Phase == "up":
			if d.part && d.fingers[m.Finger] == nil {
				return
			}
			delete(d.fingers, m.Finger)
		case m.Phase == "move" && d.part && d.fingers[m.Finger] == nil:
			return // the device has lifted this finger when its line broke, and it does not come down in the middle of its way
		default:
			d.fingers[m.Finger] = m
		}
	}
	s.written(ctx, d, m.Out, m.At)
}

// gone tells the device that the connection of this visitor has ended.
func (s *session) gone(ctx context.Context, d *device, v *viewer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hears == v {
		s.lets(ctx, d)
	}
}

// lets needs the lock of the device. One that knows the direct way ends that, and lifts the fingers itself: it may have more of
// them than came through here. An older one is told each finger.
func (s *session) lets(ctx context.Context, d *device) {
	if d.hears == nil || d.left {
		return
	}
	d.left = true
	if d.direct.Load() {
		s.toDevice(ctx, d, wire.Simple(wire.Gone).Out)
		return
	}
	for _, m := range d.fingers {
		x, y := wire.Place(m)
		s.toDevice(ctx, d, wire.Up(m.Finger, x, y))
	}
}

// aside says that this is about the ways, and not from or for the phone.
func aside(k wire.Kind) bool {
	return slices.Contains([]wire.Kind{wire.Direct, wire.Offer, wire.Answer, wire.Candidate, wire.Way, wire.Sent}, k)
}
