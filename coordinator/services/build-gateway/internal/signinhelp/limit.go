package signinhelp

import (
	"sync"
	"time"
)

// How many questions may come in a minute: from one address, from all whose address we do not know together, and in
// all. An iPhone asks its Mac at most 40 in half an hour, and many iPhones have one address in the net of a carrier.
// A line has a limit of its own for each place.
const (
	mostOfOne     = 120
	mostOfUnknown = 600
	mostInAll     = 6000
)

// limiter counts the questions of a minute. After it the addresses are forgotten.
type limiter struct {
	mu      sync.Mutex
	count   map[string]int // by the address; "" for all that we do not know
	all     int
	refused bool
}

// allow says whether one more question of this caller may come, and whether it is the first one that may not in
// this minute.
func (l *limiter) allow(who string) (ok, first bool) {
	most := mostOfOne
	if who == "" {
		most = mostOfUnknown
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.count == nil {
		l.count = map[string]int{}
		time.AfterFunc(time.Minute, l.forget)
	}
	if l.all >= mostInAll || l.count[who] >= most {
		first, l.refused = !l.refused, true
		return false, first
	}
	l.all++
	l.count[who]++
	return true, false
}

func (l *limiter) forget() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.count, l.all, l.refused = nil, 0, false
}
