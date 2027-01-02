package way

import (
	"math/rand/v2"
	"net/netip"
	"slices"
	"time"
)

// Which way the packets go, and when there is none. The home's end has the same rules
// (daemon/crates/home-vpn/src/paths.rs); docs/contracts/vpn-way-v1.md, section 5, tells them. No socket and no clock is
// in here; a moment is the time since the program started.

const (
	// beat is how often the way in use is asked while packets go, rest how often while none go, so that the routers
	// keep it open: many forget it after 30 s.
	beat = 500 * time.Millisecond
	rest = 20 * time.Second
	// Without an answer for doubt, the way is asked often, and another one that answers takes its place; after gone it is
	// left.
	doubt = 1200 * time.Millisecond
	gone  = 3 * time.Second
	// busy: packets have gone lately.
	busy = 3 * time.Second
	// again is the time between two rounds without a direct way while packets go; it grows to againAtMost.
	again       = 5 * time.Second
	againAtMost = time.Minute
	mostPaths   = 64
	// guesses is how many random ports are asked when the other end's router gives each other end a new one and it has many
	// sockets open; guessesAtOnce every guessEvery. Those sockets stay for a while, and for guessWaits this end waits for its
	// turn.
	guesses       = 1200
	guessesAtOnce = 30
	guessEvery    = 50 * time.Millisecond
	guessWaits    = 10 * time.Second
	// atMost: a place from which only a question seems to come gets at most so many times the bytes that came from there,
	// as in RFC 9000, section 8.1. Whoever sends a question of the other end from a false address wins nothing by it.
	atMost = 3
)

// tries are the moments at which an address is asked in a round. The first question often only opens the router on the
// own side, so the next ones follow quickly.
var tries = []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond, 350 * time.Millisecond, 750 * time.Millisecond, 1550 * time.Millisecond, 3150 * time.Millisecond}

// place is where the other end is, and through which socket of ours: 0 is the one for everything, the others only help
// behind a router that gives each other end a new port.
type place struct {
	socket int
	at     netip.AddrPort
}

type asked struct {
	question question
	at       time.Duration
	long     bool
}

type path struct {
	place place
	asked []asked
	// sure: the other end has named this place, or answered from it. Of a stranger only the answer counts. room is how many
	// bytes may still go there while that is not so, for what came from there.
	sure bool
	room int
	// named: a stranger has named it, and what goes there is taken from the budget.
	named bool
	// tries is how often it has been asked in this round, which began at roundAt.
	tries      int
	roundAt    time.Duration
	askedAt    time.Duration
	answered   bool
	answeredAt time.Duration
	// wide: packets of the full size come through.
	wide bool
	rtt  time.Duration
}

// isOpen: packets of every size have come through and an answer back.
func (p *path) isOpen() bool { return p.answered && p.wide }

// todo is something for the caller to seal and send: a question to a place, or, without one, our addresses.
type todo struct {
	ask      bool
	guess    bool // nobody may be there
	to       place
	question question
	long     bool
}

// route is where a packet goes now. doubt: nobody knows whether this way is still open.
type route struct {
	direct bool
	to     place
	doubt  bool
}

type paths struct {
	// stranger: the computer at the other end is somebody else's. speaksFrom is from where our server hears it; many
	// packets go to no other address that it names.
	stranger   bool
	speaksFrom netip.Addr
	budget     *budget

	all         []*path
	used        *path
	theirNumber int64
	theirHard   bool
	nextRound   time.Duration // 0: none
	nextWait    time.Duration
	busySince   time.Duration
	busyUntil   time.Duration
	// guesses are left, or wait until guessWaits for their turn; 0: they do not.
	guesses    int
	guessWaits time.Duration
	guessAt    time.Duration
}

// newPaths are those to a computer of one's own.
func newPaths(now time.Duration) *paths {
	return &paths{theirNumber: -1, busySince: now, busyUntil: now + busy, budget: newBudget()}
}

// strangerPaths are those to somebody else's, for whom the budget is there longer than one introduction.
func strangerPaths(now time.Duration, speaksFrom netip.Addr, b *budget) *paths {
	p := newPaths(now)
	p.stranger, p.speaksFrom, p.budget = true, speaksFrom, b
	return p
}

func (p *paths) find(at place) *path {
	for _, one := range p.all {
		if one.place == at {
			return one
		}
	}
	return nil
}

func (p *paths) known(now time.Duration, at place) *path {
	if one := p.find(at); one != nil {
		return one
	}
	if len(p.all) >= mostPaths {
		// First one that nobody has named.
		i := slices.IndexFunc(p.all, func(o *path) bool { return o != p.used && !o.answered && !o.sure })
		if i < 0 {
			i = slices.IndexFunc(p.all, func(o *path) bool { return o != p.used && !o.answered })
		}
		if i >= 0 {
			p.all = slices.Delete(p.all, i, i+1)
		}
	}
	one := &path{place: at, roundAt: now}
	p.all = append(p.all, one)
	return one
}

// round asks everybody again from the beginning.
func (p *paths) round(now time.Duration) {
	for _, one := range p.all {
		one.tries, one.roundAt = 0, now
	}
}

// lookAgain: we have one more address, or another router in front of us. Perhaps there is a way now.
func (p *paths) lookAgain(now time.Duration) {
	if p.used == nil {
		p.round(now)
	}
}

func (p *paths) later(now, wait time.Duration) {
	p.nextRound, p.nextWait = max(now, 1), wait
}

// theyAreAt: the other end has said where it is. The numbers begin again with a new introduction.
func (p *paths) theyAreAt(now time.Duration, number uint32, hard, many bool, addresses []netip.AddrPort) {
	if int64(number) <= p.theirNumber {
		return
	}
	p.theirNumber = int64(number)
	p.all = slices.DeleteFunc(p.all, func(o *path) bool {
		isTried := !o.sure && o.tries < len(tries)
		return o != p.used && !o.answered && !isTried && !slices.Contains(addresses, o.place.at)
	})
	news := false
	for _, at := range addresses {
		one := p.known(now, place{at: at})
		news = news || !one.sure && !one.named
		one.sure, one.named = one.sure || !p.stranger, p.stranger
	}
	p.theirHard = hard
	if many && p.used == nil && p.guesses == 0 && len(p.outside()) > 0 {
		p.guessWaits, p.guessAt = now+guessWaits, now
	}
	if news || p.used == nil {
		p.round(now)
	}
	p.later(now+again, 2*again)
}

// outside is where the other end may be in the internet, IPv4 only, and many packets may go.
func (p *paths) outside() (all []netip.AddrPort) {
	for _, one := range p.all {
		ip := one.place.at.Addr()
		if one.place.socket == 0 && ip.Is4() && isOutside(ip) && (!p.stranger || ip == p.speaksFrom) && len(all) < 2 {
			all = append(all, one.place.at)
		}
	}
	return all
}

// weHaveMoved: our own network has changed, and what was open may be gone. All known places are asked at once.
func (p *paths) weHaveMoved(now time.Duration) {
	p.all = slices.DeleteFunc(p.all, func(o *path) bool { return o.place.socket != 0 })
	p.theyHaveMoved(now)
	p.round(now)
}

// theyHaveMoved: the other end is in another network, so nothing that was open to it is.
func (p *paths) theyHaveMoved(now time.Duration) {
	for _, one := range p.all {
		one.answered, one.asked, one.wide = false, nil, false
	}
	p.used = nil
	p.later(now+again, 2*again)
}

// take: the other end has moved and asks from there. It is taken at its word, since only it can have sealed that, and the
// next packet already goes there.
func (p *paths) take(now time.Duration, from place) {
	one := p.known(now, from)
	one.answered, one.answeredAt, one.wide, one.askedAt, one.rtt, one.sure = true, now, true, 0, 0, true
	p.used, p.nextRound = one, 0
}

// failed: the system cannot send there.
func (p *paths) failed(now time.Duration, at place) {
	if p.used != nil && p.used.place == at {
		p.lose(now)
	}
}

func (p *paths) lose(now time.Duration) {
	p.used.answered, p.used = false, nil
	p.choose(now)
	if p.used == nil {
		p.later(now, again)
	}
}

// closed: of the sockets that help only this one is left; 0: none.
func (p *paths) closed(but int) {
	p.all = slices.DeleteFunc(p.all, func(o *path) bool { return o != p.used && o.place.socket != 0 && o.place.socket != but })
}

// wasAsked: a question of the other end has come from there, size bytes long, and is answered.
func (p *paths) wasAsked(now time.Duration, from place, size int) {
	one := p.known(now, from)
	one.room = max(one.room+atMost*size-yesSize, 0)
	if one.answered || one.askedAt+20*time.Millisecond > now && one.askedAt > 0 {
		return
	}
	// Its router is open for us now: this is the best moment.
	one.tries, one.roundAt = 0, now
}

// wasAnswered counts only when the question went to that place.
func (p *paths) wasAnswered(now time.Duration, from place, q question) {
	one := p.find(from)
	if one == nil {
		return
	}
	i := slices.IndexFunc(one.asked, func(a asked) bool { return a.question == q })
	if i < 0 {
		return
	}
	a := one.asked[i]
	one.asked = slices.Delete(one.asked, 0, i+1)
	took := max(now-a.at, time.Microsecond)
	if one.answered && one.rtt > 0 {
		took = (3*one.rtt + took) / 4
	}
	if !one.answered && !a.long {
		// The other end is there. Now the question whether large packets come through as well.
		one.tries, one.roundAt = 0, now
	}
	one.rtt, one.answered, one.answeredAt, one.sure = took, true, now, true
	one.wide = one.wide || a.long
	p.guesses, p.guessWaits = 0, 0
	p.choose(now)
}

func (p *paths) choose(now time.Duration) {
	var best *path
	for _, one := range p.all {
		if one.wide && one.answered && now-one.answeredAt < 2*rest && (best == nil || one.rtt < best.rtt) {
			best = one
		}
	}
	if best == nil || best == p.used {
		return
	}
	if p.used == nil || p.inUse(now) && now-p.used.answeredAt > doubt || best.rtt*5+10*time.Millisecond < p.used.rtt*4 {
		p.used = best
		p.nextRound = 0
	}
}

func (p *paths) inUse(now time.Duration) bool { return now < p.busyUntil }

// busy: a packet with something in it goes or has come. True after a rest: then tick asks at once.
func (p *paths) busy(now time.Duration) bool {
	begins := !p.inUse(now)
	if begins {
		p.busySince = now
		if p.used == nil && len(p.all) > 0 {
			p.later(now, again)
		}
	}
	p.busyUntil = now + busy
	return begins
}

func (p *paths) way(now time.Duration) route {
	if p.used == nil {
		return route{}
	}
	// After a rest nobody knows, until the first answer.
	return route{direct: true, to: p.used.place, doubt: now-p.used.answeredAt > doubt}
}

func (p *paths) every(one *path, now time.Duration) time.Duration {
	if one != p.used || !p.inUse(now) {
		return rest
	}
	if p.way(now).doubt {
		return 200 * time.Millisecond
	}
	return beat
}

func (p *paths) tick(now time.Duration) (all []todo) {
	inUse := p.inUse(now)
	if u := p.used; u != nil {
		quiet, most := now-max(u.answeredAt, p.busySince), gone
		if !inUse {
			quiet, most = now-u.answeredAt, 2*rest+gone
		}
		if quiet > most {
			p.lose(now)
		}
	}
	if p.nextRound > 0 && p.nextRound <= now && p.used == nil {
		p.nextRound = 0
		if inUse {
			p.round(now)
			all = append(all, todo{})
			p.later(now+p.nextWait, min(2*p.nextWait, againAtMost))
		}
	}
	for _, one := range p.all {
		ask := one.answered && now >= one.askedAt+p.every(one, now)
		for one.tries < len(tries) && now >= one.roundAt+tries[one.tries] {
			one.tries++
			ask = ask || !one.isOpen()
		}
		if !ask {
			continue
		}
		t := todo{ask: true, to: one.place, question: newQuestion(), long: !one.wide}
		if !one.sure {
			t.long = t.long && one.room >= long
			size := askSize
			if t.long {
				size = long
			}
			if one.room >= size {
				one.room -= size
			} else if !one.named || !p.budget.questions.take(now) {
				continue
			}
		}
		one.askedAt = max(now, 1)
		one.asked = append(one.asked, asked{t.question, now, t.long})
		if len(one.asked) > 8 {
			one.asked = one.asked[1:]
		}
		all = append(all, t)
	}
	if p.guesses == 0 && p.guessWaits == 0 || p.guessAt > now || p.used != nil {
		return all
	}
	p.guessAt = now + guessEvery
	outside := p.outside()
	if len(outside) == 0 {
		p.guesses, p.guessWaits = 0, 0
		return all
	}
	switch {
	case p.guessWaits == 0:
	case now > p.guessWaits:
		p.guessWaits = 0
	case p.budget.turns.take(now):
		p.guesses, p.guessWaits = guesses, 0
	default:
		p.guessAt = p.budget.nextTurn()
	}
	for range min(guessesAtOnce, p.guesses) {
		p.guesses--
		// What it finds asks us back, and that question names the place. So nothing is kept here.
		port := uint16(1024 + rand.IntN(1<<16-1024))
		all = append(all, todo{ask: true, guess: true, to: place{at: netip.AddrPortFrom(outside[0].Addr(), port)}, question: newQuestion()})
	}
	return all
}

// wakes is when tick has something to do again.
func (p *paths) wakes(now time.Duration) time.Duration {
	at := now + rest
	inUse := p.inUse(now)
	for _, one := range p.all {
		if one.answered {
			at = min(at, one.askedAt+p.every(one, now))
		}
		if one.tries < len(tries) && !one.isOpen() {
			at = min(at, one.roundAt+tries[one.tries])
		}
	}
	if p.nextRound > 0 && p.used == nil && inUse {
		at = min(at, p.nextRound)
	}
	if (p.guesses > 0 || p.guessWaits > 0) && p.used == nil {
		at = min(at, p.guessAt)
	}
	if p.used != nil && inUse {
		at = min(at, max(p.used.answeredAt, p.busySince)+gone+1)
	}
	return max(at, now+time.Millisecond)
}
