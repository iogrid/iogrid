package direct

import "time"

// The limits are those of the message quality.
const (
	leastKbps = 200
	usualKbps = 2500
	mostKbps  = 6000
	usedKbps  = 3000 // what a page asks for at the most by itself
)

const (
	// A queue that even the quickest packet of a moment had to wait in stands: a key frame alone makes one that is gone again.
	standing = 50 * time.Millisecond
	moment   = 150 * time.Millisecond
	memory   = 5 * time.Second        // of the shortest time that a packet has needed; the last two of them count
	looksAt  = time.Second            // so much of the past says how many are lost
	calm     = 300 * time.Millisecond // after trouble, before more is tried
	ofLoss   = 500 * time.Millisecond // between two steps down for losses
	remember = 15 * time.Second       // what the line carried when it was full
	enough   = 30                     // packets, to say something about losses
)

// line finds out how much the direct way carries, from what the browser says about each packet, about ten times a second: when it came, or
// that it did not come.
//
// The way of a packet is measured with two clocks that know nothing of each other, so only its change says something. The shortest one is
// the way without a queue. When even the quickest packet of a moment is later than that, a queue stands somewhere, and each picture is late
// by as much (the idea of CoDel, RFC 8289). What arrives then is what the line carries, so one look is enough to go down to that, and to
// a little less until the queue is gone. Upwards the packets of one picture say how far it goes: they are sent in one go, and when they
// arrive as quickly one after the other the line has room.
//
// Losses alone, up to one in ten, are how radio is, and no reason to send less.
type line struct {
	kbps  int
	begun time.Time

	shortest [2]time.Duration // of this memory and of the one before
	since    time.Time        // this memory

	past    []gone // of the last second, by the time at which they went out
	trouble time.Time
	lost    time.Time // the last step down for losses
	full    float64   // kbit/s that arrived when a queue stood
	fullAt  time.Time
	queue   time.Duration
	losses  float64 // the part that is lost, of the last second
	grown   time.Time
	eased   time.Time
	lower   time.Duration // when it went down, by the clock of the packets: those from before say nothing about the losses since then
}

// gone is one packet on its way, seen from here.
type gone struct {
	left, came time.Duration // by two clocks
	size       int
	arrived    bool
	again      bool // for the second time at least
}

const never = time.Duration(1<<63 - 1)

func newLine(now time.Time, kbps int) *line {
	return &line{kbps: kbps, begun: now, since: now, grown: now, shortest: [2]time.Duration{never, never}}
}

// report takes what the browser said. changed: from now on it is kbps.
func (l *line) report(now time.Time, all []word) (kbps int, changed bool) {
	if now.Sub(l.since) > memory {
		l.since, l.shortest[1], l.shortest[0] = now, l.shortest[0], never
	}
	for _, p := range all {
		g := gone{left: p.Departure.Sub(l.begun), size: p.Size, arrived: p.Arrived && !p.Arrival.IsZero(), again: p.again}
		if g.arrived {
			g.came = p.Arrival.Sub(time.Time{})
			l.shortest[0] = min(l.shortest[0], g.came-g.left)
		}
		l.past = append(l.past, g)
	}
	if len(l.past) == 0 {
		return l.kbps, false
	}
	first, newest := 0, l.past[len(l.past)-1].left
	for l.past[first].left < newest-looksAt {
		first++
	}
	l.past = append(l.past[:0], l.past[first:]...)
	before := l.kbps
	l.look(now)
	return l.kbps, l.kbps != before
}

func (l *line) look(now time.Time) {
	base := min(l.shortest[0], l.shortest[1])
	missing, first := 0, 0
	for _, g := range l.past {
		if g.again || g.left < l.lower {
			continue
		}
		if first++; !g.arrived {
			missing++
		}
	}
	l.losses = float64(missing) / float64(max(1, first))
	carries, wide := 0.0, 0.0
	l.queue, carries, wide = l.arrivals(base)
	switch {
	case l.queue > standing:
		l.trouble = now
		if carries == 0 { // too few of them to measure anything
			if now.Sub(l.grown) > calm {
				l.to(now, float64(l.kbps)*0.85)
			}
			return
		}
		l.full, l.fullAt = carries, now
		// The queue is to be gone in about a second. It gets no smaller than two fifths of what goes through: the picture has to go on.
		most := carries * max(0.4, 0.95-l.queue.Seconds())
		if l.sends() < float64(l.kbps)/2 {
			// Little moves on the glass, and so little has come. That says nothing about how much would.
			if most = max(most, float64(l.kbps)*0.7); now.Sub(l.eased) < calm {
				return
			}
		}
		if most < float64(l.kbps) {
			l.eased = now
			l.to(now, most)
		}
	case first >= enough && l.losses > 0.1:
		l.trouble = now
		if now.Sub(l.lost) > ofLoss {
			l.lost = now
			l.to(now, max(0.5, min(0.85, 1-l.losses))*float64(l.kbps))
		}
	case now.Sub(l.trouble) > calm && l.kbps < mostKbps:
		// By the time that has passed, whatever the browser's rhythm is: four times as much in a second while there is clearly room, and
		// a fifth more where the end may be near.
		long, step := min(now.Sub(l.grown), calm).Seconds(), 0.2
		if l.queue < standing/2 && l.sends() > 1.2*l.full {
			l.fullAt = time.Time{} // more than that goes through, and nothing waits: another one had shared the line, or it is a new one
		}
		full := l.known(now)
		if float64(l.kbps) < 0.85*full || wide > 1.6*float64(l.kbps) && (full == 0 || float64(l.kbps) > 1.2*full) {
			step = 3
		}
		// Much more than what is used would only be a guess.
		most := max(usedKbps, 1.5*l.sends())
		l.to(now, max(float64(l.kbps), min(most, float64(l.kbps)*(1+step*long)+1)))
	default:
		l.grown = now
	}
}

func (l *line) to(now time.Time, kbps float64) {
	l.grown = now
	if int(kbps) < l.kbps {
		l.lower = l.past[len(l.past)-1].left
	}
	l.kbps = min(mostKbps, max(leastKbps, int(kbps)))
}

// known is what the line carried when it was full, or 0 when that is long ago.
func (l *line) known(now time.Time) float64 {
	if now.Sub(l.fullAt) >= remember {
		return 0
	}
	return l.full
}

// sends is what went out in the last half second, in kbit/s.
func (l *line) sends() float64 {
	bytes, from, till := 0, l.past[len(l.past)-1].left-looksAt/2, l.past[len(l.past)-1].left
	for _, g := range l.past {
		if g.left >= from {
			bytes += g.size
		}
	}
	return float64(bytes) * 8 / float64((till-max(from, l.past[0].left)).Milliseconds()+33)
}

// arrivals looks at the packets that came last. queue is what the quickest one of the last moment has waited, carries what came through
// while all of them had to wait, and wide what the packets of one picture say about the line, both in kbit/s and 0 when nobody knows.
func (l *line) arrivals(base time.Duration) (queue time.Duration, carries, wide float64) {
	last := -never
	for _, g := range l.past {
		if g.arrived {
			last = max(last, g.came)
		}
	}
	if last == -never {
		return 0, 0, 0
	}
	queue = never
	n := 0
	for _, g := range l.past {
		if g.arrived && g.came > last-moment {
			queue = min(queue, g.came-g.left-base)
			n++
		}
	}
	if n < 3 { // one late packet is no queue
		queue = 0
	}

	// Backwards, as long as each has waited: what came after the first of them.
	bytes, count, from := 0, 0, last
	for i := len(l.past) - 1; i >= 0; i-- {
		g := l.past[i]
		if !g.arrived {
			continue
		}
		if g.came-g.left-base < standing/2 || g.came < last-looksAt/2 {
			break
		}
		if g.came < from {
			from = g.came
		}
		bytes, count = bytes+g.size, count+1
	}
	if long := last - from; count >= 5 && long >= 40*time.Millisecond {
		carries = float64(bytes-bytes/count) * 8 / float64(long.Milliseconds())
	}

	// Trains: packets that left within a few milliseconds of each other.
	train, took := 0, time.Duration(0)
	for i := 1; i < len(l.past); i++ {
		a, b := l.past[i-1], l.past[i]
		if a.arrived && b.arrived && b.left-a.left < 3*time.Millisecond && b.came >= a.came && b.came > last-3*moment {
			train, took = train+b.size, took+b.came-a.came
		}
	}
	if train >= 4*packet {
		wide = float64(train) * 8 / 1000 / max(took.Seconds(), 0.0001)
	}
	return queue, carries, wide
}
