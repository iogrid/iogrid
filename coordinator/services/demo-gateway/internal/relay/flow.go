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
	steady   = 2 * time.Second        // then it goes up faster and faster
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
	past    []answer // of the last half second, and one before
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
	if a.open {
		f.late(a)
	} else {
		f.past = append(f.past, a)
		for len(f.past) > 2 && a.at.Sub(f.past[1].at) > 500*time.Millisecond {
			f.past = f.past[1:]
		}
		f.look(a.at)
	}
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

// late is for an answer that does not come. How much gets through nobody can say then, but it is less.
func (f *flow) late(a answer) {
	if a.queue < moment+a.round {
		return
	}
	f.trouble, f.grown = a.at, a.at
	if a.at.Sub(f.eased) >= calm/2 {
		f.kbps, f.eased = max(leastKbps, f.kbps*7/10), a.at
	}
}

// stands says whether a queue stands, and since which answer. One lost packet makes a few of them late, and they come all at once, after one
// that was not. Two that are later than that explains, one after the other, are enough.
func (f *flow) stands(now time.Time) (yes bool, queue time.Duration, from answer) {
	last := len(f.past) - 1
	queue = f.past[last].queue
	count, first := 1, last
	for i := last - 1; i >= 0; i-- {
		if a := f.past[i]; now.Sub(a.at) <= moment {
			queue, count = min(queue, a.queue), count+1
		}
		if first == i+1 && f.past[i].queue > standing/2 {
			first = i
		}
	}
	if first == last && last > 0 {
		first--
	}
	from = f.past[first]
	if a := f.past[last]; last > 0 && min(a.queue, f.past[last-1].queue) > 2*standing+a.round {
		return true, min(a.queue, f.past[last-1].queue), from
	}
	return count >= 3 && queue > standing, queue, from
}

func (f *flow) look(now time.Time) {
	yes, queue, from := f.stands(now)
	switch {
	case yes:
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
