package direct

import (
	"math/rand/v2"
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
	f := newFilm(usualKbps)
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
	f, now := newFilm(usualKbps), time.Now()
	packets := []*rtp.Packet{{Header: rtp.Header{SequenceNumber: 65535}}, {Header: rtp.Header{SequenceNumber: 0}}}
	later := now.Add(resting + time.Second)
	f.sends(true, packets)
	if f.still(later) {
		t.Error("nothing has arrived")
	}
	f.arrived(rtpfb.Report{PacketReports: []rtpfb.PacketReport{{RTPSequenceNumber: 65535, Arrived: true}, {RTPSequenceNumber: 0}, {RTPSequenceNumber: 65534, Arrived: true}}})
	if f.still(later) {
		t.Error("one is missing")
	}
	f.arrived(rtpfb.Report{PacketReports: []rtpfb.PacketReport{{RTPSequenceNumber: 0, Arrived: true}, {RTPSequenceNumber: 0, Arrived: true}}})
	if !f.still(later) || f.still(now) {
		t.Error("he has all of it, and asks only because nothing moves")
	}
	f.sends(false, packets)
	f.arrived(rtpfb.Report{PacketReports: []rtpfb.PacketReport{{RTPSequenceNumber: 0, Arrived: true}, {RTPSequenceNumber: 65535, Arrived: true}}})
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
	loses float64
	free  time.Time // when the last packet is through
}

func (r *road) packet(departure time.Time, size int) rtpfb.PacketReport {
	start := departure
	if r.free.After(start) {
		start = r.free
	}
	p := rtpfb.PacketReport{Size: size, Departure: departure}
	if start.Sub(departure) > r.holds || rand.Float64() < r.loses {
		return p
	}
	r.free = start.Add(time.Duration(float64(size) * 8 / r.kbps * float64(time.Millisecond)))
	p.Arrived = true
	// The clock of the browser is another one, and it counts from the year 1.
	p.Arrival = time.Time{}.Add(1000*time.Hour + r.free.Add(r.delay).Sub(theBeginning))
	return p
}

var theBeginning = time.Now()

// drive sends at the rate that l says, 30 pictures a second in packets that go one behind the other, and returns the rate and the longest
// queue. He is told ten times a second.
func drive(l *line, r *road, from time.Time, long time.Duration) (kbps int, queue time.Duration) {
	var waits []word
	told := from
	for now := from; now.Before(from.Add(long)); now = now.Add(time.Second / 30) {
		at := now
		for left := l.kbps * 1000 / 8 / 30; left > 0; left -= packet {
			waits = append(waits, word{PacketReport: r.packet(at, min(left, packet))})
			at = at.Add(100 * time.Microsecond)
		}
		if now.Sub(told) >= 100*time.Millisecond {
			l.report(now, waits)
			waits, told = nil, now
		}
		queue = max(queue, r.free.Sub(now))
	}
	return l.kbps, queue
}

func TestLine(t *testing.T) {
	for name, r := range map[string]*road{
		"a thin line":              {kbps: 1500, delay: 30 * time.Millisecond, holds: 2 * time.Second},
		"a thin line, no queue":    {kbps: 1500, delay: 30 * time.Millisecond, holds: 40 * time.Millisecond},
		"a very thin line":         {kbps: 500, delay: 80 * time.Millisecond, holds: time.Second},
		"a wide line":              {kbps: 20000, delay: 20 * time.Millisecond, holds: time.Second},
		"a wide line, 5 % is lost": {kbps: 20000, delay: 20 * time.Millisecond, holds: time.Second, loses: 0.05},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLine(theBeginning, usualKbps)
			drive(l, r, theBeginning, 5*time.Second)
			worst, sum := time.Duration(0), 0
			for s := range 30 {
				kbps, queue := drive(l, r, theBeginning.Add(time.Duration(5+s)*time.Second), time.Second)
				worst, sum = max(worst, queue), sum+kbps
			}
			t.Logf("%d kbit/s of %.0f, the queue is %v at most", sum/30, r.kbps, worst)
			if want := min(r.kbps, mostKbps); float64(sum/30) < want*0.7 || float64(sum/30) > want*1.1 {
				t.Errorf("%d kbit/s", sum/30)
			}
			if worst > 250*time.Millisecond {
				t.Errorf("a queue of %v", worst)
			}
		})
	}
}

// A line that gets thin is noticed at once, the queue of that moment is gone a second later, and one that gets wide again is used.
func TestLine_Changes(t *testing.T) {
	r := &road{kbps: 20000, delay: 20 * time.Millisecond, holds: 3 * time.Second}
	l := newLine(theBeginning, usualKbps)
	at := theBeginning
	goes := func(long time.Duration) (int, time.Duration) {
		at = at.Add(long)
		return drive(l, r, at.Add(-long), long)
	}
	goes(2 * time.Second)
	l.kbps = usualKbps
	r.kbps = 700
	first, _ := goes(400 * time.Millisecond)
	if first > 700 {
		t.Errorf("%d kbit/s, 0.4 s after the line has become one of 700", first)
	}
	goes(1200 * time.Millisecond)
	if kbps, queue := goes(2 * time.Second); queue > 150*time.Millisecond || kbps < 400 {
		t.Errorf("then %d kbit/s and a queue of %v", kbps, queue)
	}
	goes(5 * time.Second)
	r.kbps = 20000
	if kbps, _ := goes(2500 * time.Millisecond); kbps < usualKbps {
		t.Errorf("%d kbit/s, 2.5 s after the line is wide again", kbps)
	}
}

// One packet of ten is lost by the air and not by us, and then half of them because we send twice what goes through.
func TestLine_Losses(t *testing.T) {
	l := newLine(theBeginning, usualKbps)
	r := &road{kbps: 20000, delay: 20 * time.Millisecond, holds: time.Second, loses: 0.3}
	if kbps, _ := drive(l, r, theBeginning, 2*time.Second); kbps > usualKbps*2/3 {
		t.Errorf("%d kbit/s, and a third of it is lost", kbps)
	}
}

func TestFilm_Copies(t *testing.T) {
	f, now := newFilm(usualKbps), time.Now()
	at := func(ms int) time.Time { return now.Add(time.Duration(ms) * time.Millisecond) }
	for n := range uint16(5) {
		f.went(&rtp.Packet{Header: rtp.Header{SequenceNumber: n}}, 100)
	}
	report := func(n uint16, came bool) rtpfb.Report {
		return rtpfb.Report{RTT: 40 * time.Millisecond, PacketReports: []rtpfb.PacketReport{{RTPSequenceNumber: n, Arrived: came}}}
	}
	due := func(n uint16, ms int, asked bool) bool {
		x, _ := f.due(n, at(ms), asked)
		return x != nil
	}
	if first, missing := f.arrived(report(1, true)); len(first) != 1 || len(missing) != 0 || due(1, 0, true) {
		t.Error("he has it")
	}
	if first, missing := f.arrived(report(2, false)); len(first) != 1 || len(missing) != 1 {
		t.Error("it is missing")
	}
	if !due(2, 0, true) || due(2, 20, true) || due(2, 100, false) || !due(2, 40, true) || !due(2, 300, false) {
		t.Error("each word counts once, until he can have the answer")
	}
	if all, _ := f.arrived(report(2, false)); len(all) != 0 {
		t.Error("that is a copy, and says nothing about the line")
	}
	if all, _ := f.arrived(report(2, true)); len(all) != 1 || !all[0].again {
		t.Error("one that arrives says how much goes through, and nothing about losses")
	}
	if _, missing := f.arrived(report(2, false)); len(missing) != 0 {
		t.Error("a browser throws the second one away, and has the first")
	}

	goes := func(ms int) int {
		all, _ := f.ripe(at(ms))
		return len(all)
	}
	f.later = []copied{{n: 3, at: at(0)}, {n: 4, at: at(10), tail: 1}, {n: 2, at: at(0)}, {n: 3, at: at(10), tail: 1}}
	if goes(5) != 1 || goes(10) != 1 {
		t.Error("what is asked for, and the last packet of all")
	}
	if goes(90) != 0 || goes(96) != 1 || goes(200) != 0 || goes(300) != 1 || goes(3000) != 0 {
		t.Error("the last one goes three times, and later each time")
	}
	f.later = []copied{{n: 4, at: at(0), tail: 1}}
	f.arrived(report(4, true))
	if goes(10) != 0 {
		t.Error("he has it")
	}
	f.anew(500)
	if due(3, 9000, true) || f.kbps() != 500 {
		t.Error("nothing of the way before goes out again")
	}
}

// When more is missing than the line can bring again in a moment, or something for too long, a key frame is there sooner.
func TestFilm_Anew(t *testing.T) {
	report := func(from, to uint16) (r rtpfb.Report) {
		for n := from; n < to; n++ {
			r.PacketReports = append(r.PacketReports, rtpfb.PacketReport{RTPSequenceNumber: n})
		}
		return r
	}
	begun := func(packets uint16) *film {
		f := newFilm(500) // 12 KB in 0.2 s
		f.put(Picture{Key: true})
		f.put(Picture{Data: make([]byte, 7)})
		_, _ = f.next(t.Context())
		for n := range packets {
			f.went(&rtp.Packet{Header: rtp.Header{SequenceNumber: n}}, packet)
		}
		return f
	}
	f := begun(20)
	f.fills(100 * time.Millisecond)
	if _, missing := f.arrived(report(0, 10)); len(missing) != 10 || !f.of() || len(f.wants) > 0 {
		t.Errorf("%d go again", len(missing))
	}
	if _, missing := f.arrived(report(10, 12)); len(missing) > 0 || f.of() || len(f.sizes()) > 0 || !f.needKey {
		t.Errorf("%d go again, %v wait", len(missing), f.sizes())
	}
	if f.put(Picture{}); len(f.wants) > 0 {
		t.Error("the line is full of what nobody needs any more")
	}
	time.Sleep(120 * time.Millisecond)
	if len(f.wants) != 1 {
		t.Error("nobody asks for a key frame")
	}
	if x, _ := f.due(3, time.Now(), true); x != nil {
		t.Error("he asks for something that nobody needs any more")
	}
	if all, missing := f.arrived(report(12, 20)); len(all) != 8 || len(missing) > 0 || len(f.wants) != 1 {
		t.Error("once is enough")
	}

	f = begun(1)
	f.kept[0].sent = time.Now().Add(-stuck - time.Millisecond)
	f.kept[0].again = time.Now().Add(-time.Second)
	if f.arrived(report(0, 1)); !f.of() {
		t.Error("it went out again, and he does not ask for it any more")
	}
	f.due(0, time.Now(), true)
	f.put(Picture{Key: true, Data: make([]byte, 9)})
	if f.arrived(report(0, 1)); f.of() || len(f.wants) > 0 || f.needKey || len(f.sizes()) != 1 {
		t.Error("the key frame is there already")
	}
}
