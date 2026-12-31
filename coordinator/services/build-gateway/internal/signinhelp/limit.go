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
	// mostOfASeat is for the questions that bring one seat. An honest iPhone asks at most six times in a minute.
	mostOfASeat = 30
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

// seatLimiter counts the questions of a minute that bring the same seat, before they count together with those of others.
// Only seats of good passes get in here, so nobody can fill it with made-up ones.
type seatLimiter struct {
	mu    sync.Mutex
	seats map[Hash]*seatMinute
}

type seatMinute struct {
	came int
	no   string // why the list has no room for its iPhones, "" as long as nobody has said that
}

// allow counts one more question. It returns good, or why the seat is worth nothing for the rest of this minute.
func (l *seatLimiter) allow(seat Hash) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seats == nil {
		l.seats = map[Hash]*seatMinute{}
		time.AfterFunc(time.Minute, l.forget)
	}
	its := l.seats[seat]
	if its == nil {
		its = &seatMinute{}
		l.seats[seat] = its
	}
	its.came++
	switch {
	case its.no != "":
		return its.no
	case its.came > mostOfASeat:
		return seatOften
	}
	return good
}

// refuse keeps the refusal of a seat, so that nobody looks it up again in this minute.
func (l *seatLimiter) refuse(seat Hash, why string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if its := l.seats[seat]; its != nil {
		its.no = why
	}
}

func (l *seatLimiter) forget() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seats = nil
}
