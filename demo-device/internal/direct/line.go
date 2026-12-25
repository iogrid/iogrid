package direct

import (
	"time"

	"github.com/pion/interceptor/pkg/rtpfb"
)

// The limits are those of the message quality.
const (
	leastKbps = 200
	usualKbps = 2500
	mostKbps  = 6000
)

const (
	round     = 500 * time.Millisecond // is looked at as a whole
	longRound = 2 * time.Second        // when little is sent
	enough    = 20                     // packets, to say something about a round
	// A queue that is not empty once in a round stands: a key frame alone makes one that is gone again.
	standing = 60 * time.Millisecond
	memory   = 5 * time.Second // of the shortest time that a packet has needed; the last two of them count
	patience = 3 * time.Second // after trouble, before more is tried
)

// line finds out how much the direct way carries, from what the browser says about each packet: when it came, or that it
// did not come.
//
// The way of a packet is measured with two clocks that know nothing of each other, so only its change says something. The
// shortest one is the way without a queue. When even the quickest packet of a round is later than that, a queue stands
// somewhere, and each picture is late by as much (the idea of CoDel, RFC 8289). What arrives then is what the line carries.
type line struct {
	kbps    int
	begun   time.Time
	changed time.Time

	shortest [2]time.Duration // of this memory and of the one before
	since    time.Time        // this memory

	from         time.Time // this round
	packets, got int
	bytes        int
	quickest     time.Duration
	first, last  time.Duration // when they came, by the clock of the browser
}

const never = time.Duration(1<<63 - 1)

func newLine(now time.Time) *line {
	l := &line{kbps: usualKbps, begun: now, changed: now, since: now, shortest: [2]time.Duration{never, never}}
	l.next(now)
	return l
}

func (l *line) next(now time.Time) {
	l.from, l.packets, l.got, l.bytes, l.quickest, l.first, l.last = now, 0, 0, 0, never, never, -never
}

// report takes what the browser said. changed: from now on it is kbps.
func (l *line) report(now time.Time, all []rtpfb.PacketReport) (kbps int, changed bool) {
	for _, p := range all {
		l.packets++
		if !p.Arrived || p.Arrival.IsZero() {
			continue
		}
		came := p.Arrival.Sub(time.Time{})
		l.got++
		l.bytes += p.Size
		l.quickest = min(l.quickest, came-p.Departure.Sub(l.begun))
		l.first, l.last = min(l.first, came), max(l.last, came)
	}
	if long := now.Sub(l.from); long < round || l.packets < enough && long < longRound {
		return l.kbps, false
	}
	defer l.next(now)
	return l.look(now)
}

func (l *line) look(now time.Time) (kbps int, changed bool) {
	if l.got > 0 {
		if now.Sub(l.since) > memory {
			l.since, l.shortest[1], l.shortest[0] = now, l.shortest[0], never
		}
		l.shortest[0] = min(l.shortest[0], l.quickest)
	}
	queue := l.got >= enough/4 && l.quickest-min(l.shortest[0], l.shortest[1]) > standing
	lost := l.packets >= enough && (l.packets-l.got)*10 > l.packets
	before := l.kbps
	switch {
	case queue || lost:
		// Never below the half in one step: what arrived can be little because little was sent.
		carries := l.kbps / 2
		if long := l.last - l.first; long > round/5 {
			carries = int(float64(l.bytes) * 8 / 1000 / long.Seconds() * 0.85)
		}
		l.kbps = max(leastKbps, l.kbps/2, min(carries, l.kbps*85/100))
		l.changed = now
	case l.kbps < mostKbps && now.Sub(l.changed) >= patience:
		l.kbps = min(mostKbps, l.kbps*11/10)
		l.changed = now.Add(time.Second - patience) // and the next step after a second
	}
	return l.kbps, l.kbps != before
}
