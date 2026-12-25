package direct

import (
	"testing"
	"time"

	"github.com/pion/interceptor/pkg/rtpfb"
	"github.com/pion/rtp"
)

func (f *film) sizes() (all []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.waiting {
		all = append(all, len(p.Data))
	}
	return all
}

// Pictures that wait too long are dropped, up to the next key frame.
func TestFilm_TooLate(t *testing.T) {
	f := newFilm()
	f.put(Picture{Data: make([]byte, 1)}) // nothing to build on
	if got := f.sizes(); len(got) > 0 || len(f.wants) != 1 {
		t.Fatalf("%v waits, %d wishes", got, len(f.wants))
	}
	<-f.wants
	f.put(Picture{Key: true, Data: make([]byte, 2)})
	f.put(Picture{Data: make([]byte, 3)})
	old := func() {
		for i := range f.waiting {
			f.waiting[i].since = time.Now().Add(-2 * tooLate)
		}
	}
	old()
	f.put(Picture{Data: make([]byte, 4)})
	f.put(Picture{Data: make([]byte, 5)})
	if got := f.sizes(); len(got) != 1 || got[0] != 2 || len(f.wants) != 1 {
		t.Errorf("%v waits, want only the key frame; %d wishes", got, len(f.wants))
	}
	if p, _ := f.next(t.Context()); !p.Key {
		t.Error("the key frame is gone")
	}
	f.put(Picture{Data: make([]byte, 6)})
	f.put(Picture{Key: true, Data: make([]byte, 7)})
	f.put(Picture{Data: make([]byte, 8)})
	if p, _ := f.next(t.Context()); len(p.Data) != 7 {
		t.Errorf("%d comes first, want the new key frame", len(p.Data))
	}
	old()
	f.put(Picture{Data: make([]byte, 9)})
	if got := f.sizes(); len(got) > 0 || !f.needKey {
		t.Errorf("%v waits without what it builds on", got)
	}
}

func TestFilm_Still(t *testing.T) {
	f, now := newFilm(), time.Now()
	packets := []*rtp.Packet{{Header: rtp.Header{SequenceNumber: 65535}}, {Header: rtp.Header{SequenceNumber: 0}}}
	later := now.Add(resting + time.Second)
	f.sends(true, packets)
	if f.still(later) {
		t.Error("nothing has arrived")
	}
	f.arrived([]rtpfb.PacketReport{{RTPSequenceNumber: 65535, Arrived: true}, {RTPSequenceNumber: 0}, {RTPSequenceNumber: 65534, Arrived: true}})
	if f.still(later) {
		t.Error("one is missing")
	}
	f.arrived([]rtpfb.PacketReport{{RTPSequenceNumber: 0, Arrived: true}, {RTPSequenceNumber: 0, Arrived: true}})
	if !f.still(later) || f.still(now) {
		t.Error("he has all of it, and asks only because nothing moves")
	}
	f.sends(false, packets)
	f.arrived([]rtpfb.PacketReport{{RTPSequenceNumber: 0, Arrived: true}, {RTPSequenceNumber: 65535, Arrived: true}})
	if f.still(later) {
		t.Error("that was no key frame")
	}
}

func TestWishes(t *testing.T) {
	var w wishes
	now := time.Now()
	at := func(ms int) time.Time { return now.Add(time.Duration(ms) * time.Millisecond) }
	if w.due(at(0), time.Time{}) {
		t.Error("nobody has asked")
	}
	for _, s := range []struct {
		wants bool
		at    int
		key   int
		due   bool
	}{
		{true, 0, -100, true},
		{true, 200, -100, false}, // a second has not passed
		{false, 900, -100, false},
		{false, 1000, 100, true},   // that key frame was older than the wish
		{true, 1500, 1200, false},  // too early
		{false, 2100, 1600, false}, // one has come since
		{false, 9000, 1600, false}, // and the wish is gone with it
		{true, 9100, 1600, true},
	} {
		if s.wants {
			w.wants(at(s.at))
		}
		if got := w.due(at(s.at), at(s.key)); got != s.due {
			t.Errorf("after %d ms: %t", s.at, got)
		}
	}
}

// road is a line with a queue in front of it, as a home's router has one.
type road struct {
	kbps  float64
	delay time.Duration
	holds time.Duration // what is late by more than this is lost
	free  time.Time     // when the last packet is through
}

func (r *road) packet(departure time.Time, size int) rtpfb.PacketReport {
	start := departure
	if r.free.After(start) {
		start = r.free
	}
	p := rtpfb.PacketReport{Size: size, Departure: departure}
	if start.Sub(departure) > r.holds {
		return p
	}
	r.free = start.Add(time.Duration(float64(size) * 8 / r.kbps * float64(time.Millisecond)))
	p.Arrived = true
	// The clock of the browser is another one, and it counts from the year 1.
	p.Arrival = time.Time{}.Add(1000*time.Hour + r.free.Add(r.delay).Sub(theBeginning))
	return p
}

var theBeginning = time.Now()

// drive sends at the rate that l says, 30 pictures a second, and returns the rate and the queue at the end.
func drive(l *line, r *road, from time.Time, long time.Duration) (kbps int, queue time.Duration) {
	var waits []rtpfb.PacketReport
	for now := from; now.Before(from.Add(long)); now = now.Add(time.Second / 30) {
		for left := l.kbps * 1000 / 8 / 30; left > 0; left -= packet {
			waits = append(waits, r.packet(now, min(left, packet)))
		}
		if len(waits) >= 10 {
			l.report(now, waits)
			waits = nil
		}
		queue = max(0, r.free.Sub(now))
	}
	return l.kbps, queue
}

func TestLine(t *testing.T) {
	for name, r := range map[string]*road{
		"a thin line":           {kbps: 1500, delay: 30 * time.Millisecond, holds: 2 * time.Second},
		"a thin line, no queue": {kbps: 1500, delay: 30 * time.Millisecond, holds: 40 * time.Millisecond},
		"a very thin line":      {kbps: 500, delay: 80 * time.Millisecond, holds: time.Second},
		"a wide line":           {kbps: 20000, delay: 20 * time.Millisecond, holds: time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLine(theBeginning)
			kbps, _ := drive(l, r, theBeginning, 15*time.Second)
			worst := time.Duration(0)
			for s := 15; s < 40; s++ {
				var queue time.Duration
				kbps, queue = drive(l, r, theBeginning.Add(time.Duration(s)*time.Second), time.Second)
				worst = max(worst, queue)
			}
			t.Logf("%d kbit/s of %.0f, the queue is %v at most", kbps, r.kbps, worst)
			if want := min(r.kbps, mostKbps); float64(kbps) < want/2 || float64(kbps) > want*1.3 {
				t.Errorf("%d kbit/s", kbps)
			}
			if worst > 500*time.Millisecond {
				t.Errorf("a queue of %v", worst)
			}
		})
	}
}

// A line that gets thin is noticed within two seconds, and one that gets wide again is used.
func TestLine_Changes(t *testing.T) {
	r := &road{kbps: 8000, delay: 20 * time.Millisecond, holds: 3 * time.Second}
	l := newLine(theBeginning)
	drive(l, r, theBeginning, 20*time.Second)
	before := l.kbps
	r.kbps = 1000
	drive(l, r, theBeginning.Add(20*time.Second), 3*time.Second)
	if l.kbps > 1600 {
		t.Errorf("%d kbit/s on a line of 1000, 3 s after it had %d", l.kbps, before)
	}
	drive(l, r, theBeginning.Add(23*time.Second), 10*time.Second)
	thin := l.kbps
	r.kbps = 8000
	drive(l, r, theBeginning.Add(33*time.Second), 20*time.Second)
	if l.kbps < 2*thin || thin > 1300 {
		t.Errorf("%d, then %d, then %d kbit/s", before, thin, l.kbps)
	}
}
