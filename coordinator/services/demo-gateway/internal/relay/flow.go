package relay

import (
	"sync"
	"time"
)

// The limits of the message quality, and what a device sends when nobody has asked for something else.
const (
	leastKbps = 200
	usualKbps = 2500
)

const (
	standing = 60 * time.Millisecond  // a queue that even the quickest answer of a moment had to wait in
	moment   = 200 * time.Millisecond // a packet that is lost holds all behind it up, for a round trip
	calm     = 500 * time.Millisecond // after trouble, before more is tried
	steady   = 3 * time.Second        // then it goes up faster and faster
	forgets  = 30 * time.Second       // a line that had no trouble for so long is a new one
	apartly  = 100 * time.Millisecond // between two words to the device
)

// flow finds out how much the line to one visitor carries, and lets the device make smaller pictures before they pile up. The direct way has
// the same thing in the device (demo-device, internal/direct, line.go), which hears of each packet. Here TCP is in between, and only the
// answers to pings say something: how long they take, and how many bytes he has by then.
type flow struct {
	tell func(kbps int) // the device

	mu      sync.Mutex
	most    int // what the page asks for
	kbps    int // what the line carries, as far as anybody knows; never more than most
	told    int
	toldAt  time.Time
	past    []answer // of the last half second
	trouble time.Time
	grown   time.Time
	eased   time.Time
	full    float64 // kbit/s that he has taken when a queue stood
}

// newFlow begins with what the device was told last: 0 is nothing.
func newFlow(told int, tell func(kbps int)) *flow {
	f := &flow{tell: tell, most: usualKbps, kbps: usualKbps, told: told}
	if told > 0 && told < f.kbps {
		f.kbps, f.trouble = told, time.Now()
	}
	return f
}

// asks is the word of the page: its decoder does not take more, or an older page has seen that pictures are missing. It gives what the device
// has to hear for it.
func (f *flow) asks(kbps int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kbps >= f.most || f.kbps > kbps {
		f.kbps = kbps
	}
	f.most, f.told, f.toldAt = kbps, f.kbps, time.Now()
	return f.kbps
}

// now is what the line carries, and 0 when nothing is known against it.
func (f *flow) now() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kbps >= f.most {
		return 0
	}
	return f.kbps
}

func (f *flow) asked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.most
}

// heard takes the answer to one ping.
func (f *flow) heard(a answer) {
	f.mu.Lock()
	f.past = append(f.past, a)
	for a.at.Sub(f.past[0].at) > 500*time.Millisecond {
		f.past = f.past[1:]
	}
	f.look(a.at)
	say := 0
	// A little up or down is nothing: with each word the encoder begins to count anew.
	if f.kbps != f.told && (f.told != 0 || f.kbps < f.most) && a.at.Sub(f.toldAt) >= apartly &&
		(f.told == 0 || f.kbps < f.told*9/10 || f.kbps > f.told*11/10 || f.kbps == f.most) {
		f.told, f.toldAt, say = f.kbps, a.at, f.kbps
	}
	f.mu.Unlock()
	if say > 0 {
		f.tell(say)
	}
}

// sends is how much went out between two pings, in kbit/s.
func (a answer) sends(b answer) float64 {
	long := b.at.Add(-b.took).Sub(a.at.Add(-a.took))
	return float64(b.taken-a.taken) * 8 / float64(max(1, long.Milliseconds()))
}

func (f *flow) look(now time.Time) {
	queue, count := time.Hour, 0
	var from answer
	for i := len(f.past) - 1; i >= 0; i-- {
		if a := f.past[i]; now.Sub(a.at) <= moment {
			queue, count = min(queue, a.queue), count+1
		}
	}
	for i := len(f.past) - 1; i >= 0 && f.past[i].queue > standing/2; i-- {
		from = f.past[i]
	}
	switch {
	case count >= 3 && queue > standing:
		f.trouble, f.grown = now, now
		long := now.Sub(from.at)
		if long < 40*time.Millisecond {
			return
		}
		f.full = float64(f.past[len(f.past)-1].taken-from.taken) * 8 / float64(long.Milliseconds())
		to := f.full * max(0.4, 0.95-queue.Seconds())
		if sends := from.sends(f.past[len(f.past)-1]); sends < float64(f.kbps)/2 {
			// Little moves on the glass, and so little has come. That says nothing about how much would.
			if to = max(to, float64(f.kbps)*0.7); now.Sub(f.eased) < calm {
				return
			}
		}
		if int(to) < f.kbps {
			f.kbps, f.eased = max(leastKbps, int(to)), now
		}
	case f.kbps < f.most && now.Sub(f.trouble) > forgets:
		f.kbps = f.most
	case f.kbps < f.most && now.Sub(f.trouble) > calm:
		// By the time that has passed. Below what the line has carried it goes quickly, then slowly, and faster and faster when that is no matter.
		step := 0.2
		if float64(f.kbps) < 0.8*f.full {
			step = 3
		} else if free := now.Sub(f.trouble) - steady; free > 0 {
			step = min(3, 0.2*float64(int64(1)<<min(4, int64(free/time.Second)+1)))
		}
		f.kbps = min(f.most, int(float64(f.kbps)*(1+step*min(now.Sub(f.grown), calm).Seconds()))+1)
		f.grown = now
	default:
		f.grown = now
	}
}
